// Package admin provides the management API every openaws service exposes on
// its API port under /openaws/admin/v1/. It lets operators, the openaws CLI and
// the optional console manage access keys without any web UI.
//
// The API is disabled unless an admin token is configured. Every request must
// carry "Authorization: Bearer <token>". It is mounted in front of the SigV4
// middleware, so it never requires AWS signatures.
//
//	GET    /openaws/admin/v1/info                 service identity
//	GET    /openaws/admin/v1/credentials          list credentials (no secrets)
//	POST   /openaws/admin/v1/credentials          create or import a credential
//	DELETE /openaws/admin/v1/credentials/{id}     delete a credential
//	GET    /openaws/admin/v1/overview             at-a-glance state for the console home
package admin

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// PathPrefix is the URL prefix of the admin API.
const PathPrefix = "/openaws/admin/v1/"

// maxBodySize bounds admin request bodies.
const maxBodySize = 64 << 10

// Config enables the admin API. Services set it from the shared `openaws.token`
// config value (env override OPENAWS__TOKEN), see pkgs/v1/server/console.
type Config struct {
	// Token is the bearer token required by the admin API. Empty disables it.
	Token string `yaml:"token"`
}

// Enabled reports whether the admin API is enabled.
func (c Config) Enabled() bool { return c.Token != "" }

// Info describes the service in GET /info.
type Info struct {
	Service   string `json:"service"`
	Title     string `json:"title"`
	Region    string `json:"region"`
	AccountID string `json:"accountId"`
	// AuthEnabled reports whether the service API requires SigV4.
	AuthEnabled bool `json:"authEnabled"`
}

// Credential is the JSON shape of a credential. SecretAccessKey is only set
// in the response to a create/import request.
type Credential struct {
	ID              string    `json:"id"`
	Label           string    `json:"label"`
	AccessKeyID     string    `json:"accessKeyId"`
	SecretAccessKey string    `json:"secretAccessKey,omitempty"`
	Region          string    `json:"region"`
	AccountID       string    `json:"accountId"`
	CreatedAt       time.Time `json:"createdAt"`
}

// CreateRequest is the body of POST /credentials. When AccessKeyID and
// SecretAccessKey are both set the credential is imported as is (so the same
// key can be shared by several services); otherwise new keys are generated.
// Importing an access key that already exists returns 409 Conflict.
type CreateRequest struct {
	Label           string `json:"label"`
	AccessKeyID     string `json:"accessKeyId,omitempty"`
	SecretAccessKey string `json:"secretAccessKey,omitempty"`
	Region          string `json:"region,omitempty"`
	AccountID       string `json:"accountId,omitempty"`
}

// errorBody is the JSON error shape.
type errorBody struct {
	Error string `json:"error"`
}

// Handler serves the admin API.
type Handler struct {
	cfg      Config
	info     Info
	store    credentials.CredentialStore
	log      logger.LoggerInterface
	overview OverviewFunc
}

// WithOverview sets the function behind GET /overview. Without it the
// endpoint returns 404 and the console shows no summary for the service.
func (h *Handler) WithOverview(fn OverviewFunc) *Handler {
	h.overview = fn
	return h
}

// New creates the admin API handler. store may be nil when the service has no
// credential store (credential endpoints then return 501).
func New(cfg Config, info Info, store credentials.CredentialStore, log logger.LoggerInterface) *Handler {
	return &Handler{cfg: cfg, info: info, store: store, log: log}
}

// Wrap routes admin requests to the admin API and everything else to next.
// When the admin API is disabled, admin paths return 404.
func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, PathPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		if !h.cfg.Enabled() {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ServeHTTP implements http.Handler for requests under PathPrefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="openaws-admin"`)
		writeError(w, http.StatusUnauthorized, "missing or invalid admin token")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, PathPrefix)
	switch {
	case rest == "info" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, h.info)
	case rest == "credentials" && r.Method == http.MethodGet:
		h.list(w)
	case rest == "credentials" && r.Method == http.MethodPost:
		h.create(w, r)
	case strings.HasPrefix(rest, "credentials/") && r.Method == http.MethodDelete:
		h.delete(w, strings.TrimPrefix(rest, "credentials/"))
	case rest == "overview" && r.Method == http.MethodGet:
		h.serveOverview(w, r)
	default:
		writeError(w, http.StatusNotFound, "unknown admin endpoint")
	}
}

func (h *Handler) authorized(r *http.Request) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(h.cfg.Token)) == 1
}

func (h *Handler) list(w http.ResponseWriter) {
	if h.store == nil {
		writeError(w, http.StatusNotImplemented, "this service has no credential store")
		return
	}
	creds, err := h.store.List()
	if err != nil {
		h.log.Errorf("admin: listing credentials: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list credentials")
		return
	}
	out := make([]Credential, 0, len(creds))
	for _, c := range creds {
		out = append(out, toJSON(c, false))
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if h.store == nil {
		writeError(w, http.StatusNotImplemented, "this service has no credential store")
		return
	}
	var req CreateRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodySize))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	if (req.AccessKeyID == "") != (req.SecretAccessKey == "") {
		writeError(w, http.StatusBadRequest, "accessKeyId and secretAccessKey must be set together")
		return
	}
	if req.Label == "" {
		req.Label = "admin-api"
	}
	if req.Region == "" {
		req.Region = h.info.Region
	}
	if req.AccountID == "" {
		req.AccountID = h.info.AccountID
	}

	var (
		cred *credentials.Credential
		err  error
	)
	if req.AccessKeyID != "" {
		if existing, getErr := h.store.GetByAccessKeyID(req.AccessKeyID); getErr == nil && existing != nil {
			writeError(w, http.StatusConflict, "a credential with this access key ID already exists")
			return
		}
		cred, err = h.store.Import(req.Label, req.AccessKeyID, req.SecretAccessKey, req.Region, req.AccountID)
	} else {
		cred, err = h.store.Create(req.Label, req.Region, req.AccountID)
	}
	if err != nil {
		h.log.Errorf("admin: creating credential: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to create credential")
		return
	}
	h.log.Infof("admin: created credential %q (label=%s, accessKeyId=%s)", cred.ID, cred.Label, cred.AccessKeyID)
	writeJSON(w, http.StatusCreated, toJSON(cred, true))
}

func (h *Handler) delete(w http.ResponseWriter, id string) {
	if h.store == nil {
		writeError(w, http.StatusNotImplemented, "this service has no credential store")
		return
	}
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusBadRequest, "invalid credential id")
		return
	}
	if _, err := h.store.Get(id); err != nil {
		writeError(w, http.StatusNotFound, "credential not found")
		return
	}
	if err := h.store.Delete(id); err != nil {
		h.log.Errorf("admin: deleting credential %q: %v", id, err)
		writeError(w, http.StatusInternalServerError, "failed to delete credential")
		return
	}
	h.log.Infof("admin: deleted credential %q", id)
	w.WriteHeader(http.StatusNoContent)
}

func toJSON(c *credentials.Credential, withSecret bool) Credential {
	out := Credential{
		ID: c.ID, Label: c.Label, AccessKeyID: c.AccessKeyID,
		Region: c.Region, AccountID: c.AccountID, CreatedAt: c.CreatedAt,
	}
	if withSecret {
		out.SecretAccessKey = c.SecretAccessKey
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorBody{Error: msg})
}

// ErrStatus is matched (errors.Is) by Client errors for non-2xx responses.
var ErrStatus = errors.New("admin API error")
