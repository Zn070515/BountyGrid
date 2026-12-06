package capability

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Zn070515/BountyGrid/internal/domain"
)

// Grant validation errors. They are distinct so a caller can report a precise
// denial reason; every one of them is a Deny (there is no approvable state).
var (
	ErrGrantExpired           = errors.New("capability: execution grant has expired")
	ErrLeaseExpired           = errors.New("capability: execution grant lease has expired")
	ErrProgramNotRunning      = errors.New("capability: program is not running")
	ErrProgramStatusStale     = errors.New("capability: program status is stale")
	ErrPolicyStale            = errors.New("capability: program policy is stale")
	ErrScopeStale             = errors.New("capability: program scope is stale")
	ErrScopeRevisionMismatch  = errors.New("capability: grant scope revision does not match the program")
	ErrPolicyRevisionMismatch = errors.New("capability: grant policy revision does not match the program")
	ErrGrantRevoked            = errors.New("capability: execution grant authorization epoch is stale")
	ErrAccountCapabilityStale  = errors.New("capability: account capability is stale")
	ErrAccountNotEligible      = errors.New("capability: account is not eligible for this program")
)

// ProgramStore is the authoritative program source a validator re-reads. The
// PostgreSQL Repo satisfies it.
type ProgramStore interface {
	GetProgram(ctx context.Context, id domain.ProgramID) (domain.Program, error)
}

// AccountStore re-reads the grant's account state. It is optional so existing
// offline tests keep working; a production validator must set it.
type AccountStore interface {
	GetAccount(ctx context.Context, id domain.AccountID) (domain.Account, error)
}

// RevocationRegistry holds the per-program authorization epoch. A grant is
// valid only while its AuthorizationEpoch equals the current epoch; Bump
// invalidates every outstanding grant for the program immediately.
//
// The methods take a context and return an error so a durable implementation
// can fail closed: an unreadable epoch is never treated as epoch 0.
type RevocationRegistry interface {
	Epoch(ctx context.Context, program domain.ProgramID) (uint64, error)
	Bump(ctx context.Context, program domain.ProgramID) (uint64, error)
}

// RevocationStore is the durable epoch source consumed by
// PostgresRevocationRegistry. The PostgreSQL Repo implements it.
type RevocationStore interface {
	Epoch(ctx context.Context, program domain.ProgramID) (uint64, error)
	BumpRevocationEpoch(ctx context.Context, program domain.ProgramID) (uint64, error)
}

// PostgresRevocationRegistry adapts a durable revocation store (the
// revocation_epochs table) to RevocationRegistry. Inject it as:
//
//	registry := capability.PostgresRevocationRegistry{Store: repo}
//	h.SetRevocationRegistry(registry)
//	validator := capability.ProgramValidator{Programs: repo, Revocations: registry}
//
// A nil store fails closed rather than reporting epoch 0.
type PostgresRevocationRegistry struct {
	Store RevocationStore
}

// Durable reports that epochs live in PostgreSQL and survive a restart.
func (r PostgresRevocationRegistry) Durable() bool { return r.Store != nil }

func (r PostgresRevocationRegistry) Epoch(ctx context.Context, program domain.ProgramID) (uint64, error) {
	if r.Store == nil {
		return 0, errors.New("capability: revocation registry has no store")
	}
	return r.Store.Epoch(ctx, program)
}

func (r PostgresRevocationRegistry) Bump(ctx context.Context, program domain.ProgramID) (uint64, error) {
	if r.Store == nil {
		return 0, errors.New("capability: revocation registry has no store")
	}
	return r.Store.BumpRevocationEpoch(ctx, program)
}

// MemoryRevocationRegistry is the process-local registry. It does not survive
// a restart and is not shared with another process; use
// PostgresRevocationRegistry when revocation must be an operational control.
type MemoryRevocationRegistry struct {
	mu     sync.Mutex
	epochs map[domain.ProgramID]uint64
}

func NewMemoryRevocationRegistry() *MemoryRevocationRegistry {
	return &MemoryRevocationRegistry{epochs: make(map[domain.ProgramID]uint64)}
}

// Durable reports that epochs are process-local.
func (r *MemoryRevocationRegistry) Durable() bool { return false }

// Epoch returns the current authorization epoch. An unseen program is at
// epoch 0.
func (r *MemoryRevocationRegistry) Epoch(ctx context.Context, program domain.ProgramID) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if r == nil {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.epochs[program], nil
}

// Bump invalidates every outstanding grant for the program and returns the new
// epoch.
func (r *MemoryRevocationRegistry) Bump(ctx context.Context, program domain.ProgramID) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.epochs[program]++
	return r.epochs[program], nil
}

// GrantValidator re-checks an execution grant against authoritative state
// before a request is served. The proxy calls it after the local grant check
// and before any upstream I/O.
type GrantValidator interface {
	ValidateGrant(ctx context.Context, grant ExecutionGrant) error
}

// ProgramValidator validates a grant against the stored Program and the
// revocation registry:
//
//   - the decision expiry and the short grant lease are both in the future;
//   - the program is RUNNING and its status/scope snapshots are fresh;
//   - the grant's scope/policy revisions match the current program;
//   - the current revocation epoch matches the epoch captured at grant build.
//
// Any failure is a hard Deny: a grant cannot be "renewed" by the proxy.
type ProgramValidator struct {
	Programs    ProgramStore
	Accounts    AccountStore
	Revocations RevocationRegistry
	// Now is injectable for tests; nil uses time.Now.
	Now func() time.Time
}

func (v ProgramValidator) ValidateGrant(ctx context.Context, g ExecutionGrant) error {
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	if g.ExpiresAt.IsZero() || !g.ExpiresAt.After(now) {
		return ErrGrantExpired
	}
	if g.LeaseUntil.IsZero() || !g.LeaseUntil.After(now) {
		return ErrLeaseExpired
	}
	if v.Programs == nil {
		return errors.New("capability: no program store configured")
	}
	p, err := v.Programs.GetProgram(ctx, g.ProgramID)
	if err != nil {
		return fmt.Errorf("capability: load program %s: %w", g.ProgramID, err)
	}
	if p.Status.Status != domain.StatusRunning {
		return fmt.Errorf("%w: status is %s", ErrProgramNotRunning, p.Status.Status)
	}
	if !p.StatusFreshAt(now) {
		return ErrProgramStatusStale
	}
	// Policy freshness is separate from status/scope: a recent status sync must
	// not make an older automation/constraints snapshot executable.
	if !p.PolicyFreshAt(now) {
		return ErrPolicyStale
	}
	if !p.Scope.FreshAt(now) {
		return ErrScopeStale
	}
	if g.ScopeRevision != p.Scope.Revision() {
		return ErrScopeRevisionMismatch
	}
	if g.PolicyRevision != p.PolicyRevision() {
		return ErrPolicyRevisionMismatch
	}
	// A grant is issued after the first account check, but a long-running tool
	// revalidates per request. Account eligibility can change in between, so it
	// is part of the same fail-closed recheck as the program snapshot.
	if v.Accounts != nil && g.AccountID != "" {
		account, err := v.Accounts.GetAccount(ctx, g.AccountID)
		if err != nil {
			return fmt.Errorf("capability: load account %s: %w", g.AccountID, err)
		}
		if !account.CapabilityFreshAt(now) {
			return fmt.Errorf("%w: account %s", ErrAccountCapabilityStale, g.AccountID)
		}
		if account.Platform != "" && p.Platform != "" && account.Platform != p.Platform {
			return fmt.Errorf("%w: account %s is on %s, program is on %s",
				ErrAccountNotEligible, g.AccountID, account.Platform, p.Platform)
		}
		if !account.Capability.CanViewPrograms || !account.Capability.CanViewScope {
			return fmt.Errorf("%w: account %s", ErrAccountNotEligible, g.AccountID)
		}
	}
	// A nil registry means "no revocation source configured": the current epoch
	// is then 0, so a grant stamped with a non-zero epoch still fails closed. A
	// configured registry that cannot be read also fails closed; it is never
	// treated as epoch 0.
	var epoch uint64
	if v.Revocations != nil {
		var err error
		epoch, err = v.Revocations.Epoch(ctx, g.ProgramID)
		if err != nil {
			return fmt.Errorf("capability: read revocation epoch for %s: %w", g.ProgramID, err)
		}
	}
	if epoch != g.AuthorizationEpoch {
		return ErrGrantRevoked
	}
	return nil
}
