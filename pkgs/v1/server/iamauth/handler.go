package iamauth

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// Handler serves the OpenIAM internal API to the other services.
type Handler struct {
	token    string
	resolver Resolver
	log      logger.LoggerInterface
}

// NewHandler creates the internal API handler. With an empty token the API
// is disabled (404), so OpenIAM never serves signing keys unauthenticated.
func NewHandler(token string, resolver Resolver, log logger.LoggerInterface) *Handler {
	return &Handler{token: token, resolver: resolver, log: log}
}

// Wrap routes internal API requests to h and everything else to next.
func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, InternalPathPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// ServeHTTP implements http.Handler for requests under InternalPathPrefix.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.token == "" {
		http.NotFound(w, r)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(h.token)) != 1 {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Code: "Unauthorized", Message: "missing or invalid openaws token"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, ErrorResponse{Code: "MethodNotAllowed", Message: "use POST"})
		return
	}
	body := http.MaxBytesReader(w, r.Body, 64<<10)
	switch strings.TrimPrefix(r.URL.Path, InternalPathPrefix) {
	case "signing-key":
		var req SigningKeyRequest
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Code: "ValidationError", Message: "invalid JSON body"})
			return
		}
		key, id, err := h.resolver.SigningKey(req.AccessKeyID, req.SessionToken, req.Date, req.Region, req.Service)
		h.respond(w, hex.EncodeToString(key), id, err)
	case "authenticate":
		var req SecretRequest
		if err := json.NewDecoder(body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Code: "ValidationError", Message: "invalid JSON body"})
			return
		}
		id, err := h.resolver.AuthenticateSecret(req.AccessKeyID, req.SecretAccessKey, req.SessionToken)
		h.respond(w, "", id, err)
	default:
		writeJSON(w, http.StatusNotFound, ErrorResponse{Code: "NotFound", Message: "unknown OpenIAM internal endpoint"})
	}
}

func (h *Handler) respond(w http.ResponseWriter, key string, id *iampolicy.Identity, err error) {
	if err != nil {
		var ce CodedError
		if errors.As(err, &ce) && ce.HTTPStatus() < 500 {
			writeJSON(w, ce.HTTPStatus(), ErrorResponse{Code: ce.AWSCode(), Message: ce.AWSMessage()})
			return
		}
		h.log.Errorf("OpenIAM internal API failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Code: "ServiceFailure", Message: "internal error"})
		return
	}
	writeJSON(w, http.StatusOK, AuthResponse{SigningKey: key, Identity: id})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
