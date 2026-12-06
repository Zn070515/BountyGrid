package reliability

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

// ErrSessionInUse means another worker already owns execution of this session.
// The caller must not execute any step; it should wait for the owner to finish
// or resume only after the owner has released the lease (or died).
var ErrSessionInUse = errors.New("reliability: session is already being executed")

// ErrSessionLeaseRequired means a configured SessionStore cannot grant
// exclusive execution ownership. Revision CAS prevents lost updates, but it
// does not stop two workers from executing different steps of the same session
// concurrently; only a lease does.
var ErrSessionLeaseRequired = errors.New("reliability: session store cannot grant execution ownership")

// SessionLease is exclusive ownership of one session for the whole Run. The
// kernel releases the underlying advisory lock if the process dies, so a
// crashed owner does not require age-based breaking.
type SessionLease interface {
	Release()
}

// SessionLeaseStore is a SessionStore that can grant exclusive execution
// ownership. Loop.Run claims a lease before inspecting or mutating the session
// and holds it until the run returns.
type SessionLeaseStore interface {
	SessionStore
	Claim(ctx context.Context, id string) (SessionLease, error)
}

const sessionRunLockSuffix = ".run.lock"

// Claim takes the execution lease for one session. It fails fast with
// ErrSessionInUse instead of waiting: a second worker that blocks would only
// start executing after the first worker finished, on a stale snapshot.
func (s *FileSessionStore) Claim(ctx context.Context, id string) (SessionLease, error) {
	if err := contextErr(ctx); err != nil {
		return nil, err
	}
	if s == nil || strings.TrimSpace(s.Dir) == "" {
		return nil, fmt.Errorf("reliability: session store is not configured")
	}
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path+sessionRunLockSuffix, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("reliability: open session run lock: %w", err)
	}
	locked, err := tryLockFile(f)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("reliability: acquire session run lock: %w", err)
	}
	if !locked {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", ErrSessionInUse, id)
	}
	return &fileSessionLease{file: f}, nil
}

type fileSessionLease struct {
	file *os.File
	once sync.Once
}

// Release unlocks and closes the lease. It is idempotent so a defer plus an
// explicit release cannot double-unlock.
func (l *fileSessionLease) Release() {
	if l == nil || l.file == nil {
		return
	}
	l.once.Do(func() {
		_ = unlockFile(l.file)
		_ = l.file.Close()
	})
}
