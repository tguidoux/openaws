// Package tickets is the domain engine of OpenTickets, a Linear-style issue
// tracker with an AWS-style API. Every aggregate (workspaces, members, teams,
// workflow states, labels, issues, relations, comments, activity, projects,
// milestones, cycles, webhooks and tags) is stored as JSON in the shared
// kv.Store, so every backend supported by pkgs/v1/common/kv works. All
// mutations of one request happen in a single kv transaction together with
// the activity entries and the webhook outbox records they produce.
package tickets

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// Options configures an Engine.
type Options struct {
	// Account is the partition/region/account used to build ARNs.
	Account types.Account
	// OnEvent, when set, is called after a transaction that queued webhook
	// deliveries commits (used to wake the dispatcher).
	OnEvent func()
}

// Engine implements every OpenTickets action on top of a kv.Store.
type Engine struct {
	store   kv.Store
	account types.Account
	onEvent func()
}

// New creates an Engine backed by store.
func New(store kv.Store, opts Options) *Engine {
	if opts.Account.Region == "" {
		opts.Account.Region = "us-east-1"
	}
	if opts.Account.AccountID == "" {
		opts.Account.AccountID = "123456789012"
	}
	return &Engine{store: store, account: opts.Account, onEvent: opts.OnEvent}
}

// Account returns the account identity used in ARNs.
func (e *Engine) Account() types.Account { return e.account }

// SetOnEvent sets the hook called after deliveries are queued.
func (e *Engine) SetOnEvent(fn func()) { e.onEvent = fn }

// update runs fn in a write transaction and wakes the dispatcher when the
// transaction queued webhook deliveries.
func (e *Engine) update(fn func(w *txn) error) error {
	var queued bool
	err := e.store.Update(func(tx kv.Tx) error {
		w := &txn{Tx: tx, e: e}
		if err := fn(w); err != nil {
			return err
		}
		queued = w.queued
		return nil
	})
	if err == nil && queued && e.onEvent != nil {
		e.onEvent()
	}
	return err
}

// view runs fn in a read-only transaction.
func (e *Engine) view(fn func(r kv.Reader) error) error {
	return e.store.View(fn)
}

// txn is a write transaction with engine context.
type txn struct {
	kv.Tx
	e      *Engine
	queued bool
}

// newID returns a resource ID with the given prefix, e.g. "iss-3f2a...".
func newID(prefix string) string {
	return prefix + "-" + id.NewHexID()[:20]
}

// actor resolves the member performing the request in workspace wsID: the
// member selected by the web UI, or the member linked to the SigV4 access
// key. It returns nil when the caller is not linked to a member (the
// account itself, or auth disabled), which acts with full access.
func actor(ctx context.Context, r kv.Reader, wsID string) (*Member, error) {
	c, ok := types.CallerFrom(ctx)
	if !ok {
		return nil, nil
	}
	if c.MemberID != "" {
		m, err := getMember(r, c.MemberID)
		if err == nil && m.WorkspaceId == wsID && m.Active {
			return m, nil
		}
	}
	if c.AccessKeyID == "" {
		return nil, nil
	}
	memberID, err := uniqGet(r, uniqPrincipal, wsID, c.AccessKeyID)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := getMember(r, memberID)
	if err != nil {
		return nil, nil
	}
	if !m.Active {
		return nil, types.NewError(types.ErrAccessDenied, 403, "Member %s is deactivated", m.MemberId)
	}
	return m, nil
}

// actorID returns the ID of the acting member, or "".
func actorID(ctx context.Context, r kv.Reader, wsID string) (string, error) {
	m, err := actor(ctx, r, wsID)
	if err != nil || m == nil {
		return "", err
	}
	return m.MemberId, nil
}

// requireAdmin denies workspace administration (members, webhooks, the
// workspace itself) to members that are not admins.
func requireAdmin(ctx context.Context, r kv.Reader, wsID string) error {
	m, err := actor(ctx, r, wsID)
	if err != nil {
		return err
	}
	if m != nil && m.Role != RoleAdmin {
		return types.NewError(types.ErrAccessDenied, 403, "Member %s (%s) is not allowed to administer workspace %s", m.MemberId, m.Role, wsID)
	}
	return nil
}

// requireWriter denies configuration changes (teams, states, labels,
// projects, cycles) to guests.
func requireWriter(ctx context.Context, r kv.Reader, wsID string) error {
	m, err := actor(ctx, r, wsID)
	if err != nil {
		return err
	}
	if m != nil && m.Role == RoleGuest {
		return types.NewError(types.ErrAccessDenied, 403, "Guest member %s is not allowed to perform this action", m.MemberId)
	}
	return nil
}

// idempotent implements AWS ClientToken semantics for Create actions: the
// first request with a token creates the resource; retries with the same
// token and parameters return the same resource ID; the same token with
// different parameters is a ConflictException. It returns the existing
// resource ID ("" when the request must proceed) and a commit function that
// records the token after the resource is created.
func idempotent(w *txn, action, token string, input any) (string, func(resourceID string) error, error) {
	noop := func(string) error { return nil }
	if token == "" {
		return "", noop, nil
	}
	if len(token) > 64 {
		return "", nil, types.NewValidationError("ClientToken must be at most 64 characters")
	}
	data, err := json.Marshal(input)
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(data)
	fingerprint := hex.EncodeToString(sum[:])
	key := action + "\x00" + token
	var rec struct {
		Fingerprint string
		ResourceID  string
	}
	err = kv.GetJSON(w, bClientTokens, key, &rec)
	switch {
	case err == nil:
		if rec.Fingerprint != fingerprint {
			return "", nil, types.NewConflict("ClientToken %q was already used with different parameters", token)
		}
		return rec.ResourceID, nil, nil
	case !errors.Is(err, kv.ErrNotFound):
		return "", nil, err
	}
	return "", func(resourceID string) error {
		rec.Fingerprint, rec.ResourceID = fingerprint, resourceID
		return kv.PutJSON(w, bClientTokens, key, rec)
	}, nil
}
