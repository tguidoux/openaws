package cloudwatch

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// dashboardShareBucket holds read-only share links of dashboards (an openaws
// extension), keyed by the SHA-256 of their token.
const dashboardShareBucket = "cw_dashboard_shares"

// MaxSharesPerDashboard bounds the share links of one dashboard.
const MaxSharesPerDashboard = 50

// DashboardShare is a read-only, revocable link to a dashboard. Only the
// SHA-256 of its token is stored.
type DashboardShare struct {
	// ID identifies the link (a prefix of the token hash, not secret).
	ID        string    `json:"id"`
	Account   string    `json:"account"`
	Dashboard string    `json:"dashboard"`
	CreatedBy string    `json:"createdBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// ExpiresAt is when the link stops working (zero: never).
	ExpiresAt time.Time `json:"expiresAt,omitempty"`
	// Start and End, when set, fix the time range of the shared view
	// (dashboard times: "-PT3H" or ISO 8601).
	Start string `json:"start,omitempty"`
	End   string `json:"end,omitempty"`
	// Accesses counts the views of the link; LastAccess is the latest.
	Accesses   int64     `json:"accesses"`
	LastAccess time.Time `json:"lastAccess,omitempty"`
}

// ErrShareNotFound is returned for unknown, revoked or expired share tokens.
var ErrShareNotFound = errors.New("share link not found, revoked or expired")

func hashShareToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateDashboardShare creates a read-only share link and returns it with
// its token (shown once; only its hash is stored).
func (e *Engine) CreateDashboardShare(account, dashboard, createdBy string, expiresAt time.Time, start, end string) (*DashboardShare, string, error) {
	if _, err := e.GetDashboard(account, dashboard); err != nil {
		return nil, "", err
	}
	if !expiresAt.IsZero() && !expiresAt.After(e.now()) {
		return nil, "", apiErr(CodeInvalidParameterValue, "The expiry of a share link must be in the future.")
	}
	existing, err := e.DashboardShares(account, dashboard)
	if err != nil {
		return nil, "", err
	}
	if len(existing) >= MaxSharesPerDashboard {
		return nil, "", apiErr(CodeLimitExceeded, "A dashboard can have at most %d share links.", MaxSharesPerDashboard)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := hashShareToken(token)
	s := &DashboardShare{ID: hash[:16], Account: account, Dashboard: dashboard, CreatedBy: createdBy,
		CreatedAt: e.now().UTC(), ExpiresAt: expiresAt.UTC(), Start: start, End: end}
	err = e.store.Update(func(tx kv.Tx) error { return kv.PutJSON(tx, dashboardShareBucket, hash, s) })
	if err != nil {
		return nil, "", err
	}
	return s, token, nil
}

// DashboardShares lists the share links of a dashboard, newest first.
func (e *Engine) DashboardShares(account, dashboard string) ([]DashboardShare, error) {
	var out []DashboardShare
	err := e.store.View(func(r kv.Reader) error {
		return kv.ScanJSON[DashboardShare](r, dashboardShareBucket, "", func(_ string, s *DashboardShare) error {
			if s.Account == account && s.Dashboard == dashboard {
				out = append(out, *s)
			}
			return nil
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, err
}

// RevokeDashboardShare deletes a share link by ID.
func (e *Engine) RevokeDashboardShare(account, dashboard, id string) error {
	return e.store.Update(func(tx kv.Tx) error {
		found := false
		err := tx.Scan(dashboardShareBucket, id, func(en kv.Entry, _ func(string)) error {
			var s DashboardShare
			if err := json.Unmarshal(en.Value, &s); err != nil {
				return fmt.Errorf("decoding %s/%s: %w", dashboardShareBucket, en.Key, err)
			}
			if s.Account == account && s.Dashboard == dashboard && s.ID == id {
				found = true
				return tx.Delete(dashboardShareBucket, en.Key)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if !found {
			return apiErr(CodeResourceNotFound, "Share link %s does not exist.", id)
		}
		return nil
	})
}

// ResolveDashboardShare returns the share link of a token and records the
// access (ErrShareNotFound for unknown, revoked or expired tokens).
func (e *Engine) ResolveDashboardShare(token string) (*DashboardShare, error) {
	if token == "" {
		return nil, ErrShareNotFound
	}
	hash := hashShareToken(token)
	var s DashboardShare
	err := e.store.Update(func(tx kv.Tx) error {
		if err := kv.GetJSON(tx, dashboardShareBucket, hash, &s); err != nil {
			return err
		}
		if !s.ExpiresAt.IsZero() && !e.now().Before(s.ExpiresAt) {
			return ErrShareNotFound
		}
		s.Accesses++
		s.LastAccess = e.now().UTC()
		return kv.PutJSON(tx, dashboardShareBucket, hash, s)
	})
	if errors.Is(err, kv.ErrNotFound) || errors.Is(err, ErrShareNotFound) {
		return nil, ErrShareNotFound
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// deleteDashboardShares deletes the share links of a dashboard (in tx), so
// a dashboard created again with the same name is not shared by old links.
func deleteDashboardShares(tx kv.Tx, account, dashboard string) error {
	entries, err := tx.List(dashboardShareBucket, "")
	if err != nil {
		return err
	}
	for _, en := range entries {
		var s DashboardShare
		if err := kv.GetJSON(tx, dashboardShareBucket, en.Key, &s); err != nil {
			return err
		}
		if s.Account == account && s.Dashboard == dashboard {
			if err := tx.Delete(dashboardShareBucket, en.Key); err != nil {
				return err
			}
		}
	}
	return nil
}
