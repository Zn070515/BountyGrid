package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// EngagementID identifies one operator-signed active-testing authorization.
type EngagementID string

// EngagementAuthorization is the operator's bounded authorization for active
// testing. It covers only the listed assets, actions and methods, for a bounded
// number of requests and a fixed expiry. It never authorizes submission,
// payment, signup, NDA, exams or bank changes.
type EngagementAuthorization struct {
	ID             EngagementID `json:"id"`
	Operator       string       `json:"operator"`
	AccountID      AccountID    `json:"account_id"`
	ProgramID      ProgramID    `json:"program_id"`
	AssetIDs       []AssetID    `json:"asset_ids"`
	AllowedActions []Action     `json:"allowed_actions"`
	AllowedMethods []string     `json:"allowed_methods"`
	MaxRequests    int          `json:"max_requests"`
	MaxRPS         float64      `json:"max_rps"`
	MaxBodyBytes   int64        `json:"max_body_bytes"`
	ExpiresAt      time.Time    `json:"expires_at"`
	Notes          string       `json:"notes,omitempty"`
}

var (
	ErrEngagementInvalid = errors.New("engagement: invalid authorization")
	ErrEngagementExpired = errors.New("engagement: expired")
	ErrEngagementScope   = errors.New("engagement: action is outside the authorization")
)

// engagementActions is the closed set an engagement may authorize. Human-only
// actions and destructive/scanning actions are never part of it.
func engagementActionAllowed(a Action) bool {
	switch a {
	case ActionViewProgram, ActionViewRules, ActionReadScope,
		ActionPassiveAnalysis, ActionActiveHTTP:
		return true
	default:
		return false
	}
}

func (e EngagementAuthorization) Validate() error {
	if strings.TrimSpace(string(e.ID)) == "" {
		return fmt.Errorf("%w: id is empty", ErrEngagementInvalid)
	}
	if strings.TrimSpace(e.Operator) == "" {
		return fmt.Errorf("%w: operator is empty", ErrEngagementInvalid)
	}
	if strings.TrimSpace(string(e.AccountID)) == "" || strings.TrimSpace(string(e.ProgramID)) == "" {
		return fmt.Errorf("%w: account_id and program_id are required", ErrEngagementInvalid)
	}
	if len(e.AssetIDs) == 0 {
		return fmt.Errorf("%w: asset_ids is empty (an empty list authorizes nothing)", ErrEngagementInvalid)
	}
	seen := make(map[AssetID]struct{}, len(e.AssetIDs))
	for _, id := range e.AssetIDs {
		if strings.TrimSpace(string(id)) == "" {
			return fmt.Errorf("%w: empty asset id", ErrEngagementInvalid)
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("%w: duplicate asset id %s", ErrEngagementInvalid, id)
		}
		seen[id] = struct{}{}
	}
	if len(e.AllowedActions) == 0 {
		return fmt.Errorf("%w: allowed_actions is empty", ErrEngagementInvalid)
	}
	for _, action := range e.AllowedActions {
		if !action.Valid() || !engagementActionAllowed(action) {
			return fmt.Errorf("%w: action %q cannot be engagement-authorized", ErrEngagementInvalid, action)
		}
	}
	if len(e.AllowedMethods) == 0 {
		return fmt.Errorf("%w: allowed_methods is empty", ErrEngagementInvalid)
	}
	for _, method := range e.AllowedMethods {
		switch strings.ToUpper(strings.TrimSpace(method)) {
		case "GET", "POST":
		default:
			return fmt.Errorf("%w: method %q is not allowed", ErrEngagementInvalid, method)
		}
	}
	if e.MaxRequests <= 0 || e.MaxRequests > 1000 {
		return fmt.Errorf("%w: max_requests must be between 1 and 1000", ErrEngagementInvalid)
	}
	if e.MaxRPS <= 0 || e.MaxRPS > 1 {
		return fmt.Errorf("%w: max_rps must be in (0, 1]", ErrEngagementInvalid)
	}
	if e.MaxBodyBytes <= 0 {
		e.MaxBodyBytes = 64 << 10
	}
	if e.MaxBodyBytes > 64<<10 {
		return fmt.Errorf("%w: max_body_bytes exceeds 64 KiB", ErrEngagementInvalid)
	}
	if e.ExpiresAt.IsZero() {
		return fmt.Errorf("%w: expires_at is zero", ErrEngagementInvalid)
	}
	return nil
}

// Allows checks one proposed request against the authorization. The caller must
// still run the Action Gateway and the pre-execution scope/asset checks.
func (e EngagementAuthorization) Allows(action Action, method string, assetID *AssetID, now time.Time) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if !now.Before(e.ExpiresAt) {
		return ErrEngagementExpired
	}
	foundAction := false
	for _, a := range e.AllowedActions {
		if a == action {
			foundAction = true
			break
		}
	}
	if !foundAction || !engagementActionAllowed(action) {
		return fmt.Errorf("%w: action %s", ErrEngagementScope, action)
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	if action == ActionActiveHTTP {
		if method == "" {
			return fmt.Errorf("%w: method is required for ACTIVE_HTTP", ErrEngagementScope)
		}
		foundMethod := false
		for _, m := range e.AllowedMethods {
			if strings.ToUpper(strings.TrimSpace(m)) == method {
				foundMethod = true
				break
			}
		}
		if !foundMethod {
			return fmt.Errorf("%w: method %s", ErrEngagementScope, method)
		}
		if assetID == nil {
			return fmt.Errorf("%w: asset is required", ErrEngagementScope)
		}
	}
	if assetID != nil {
		found := false
		for _, id := range e.AssetIDs {
			if id == *assetID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: asset %s", ErrEngagementScope, *assetID)
		}
	}
	return nil
}

// Hash returns the content hash the audit trail binds to. Editing the file
// changes the hash and invalidates prior uses.
func (e EngagementAuthorization) Hash() (string, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
