package handlers

import (
	"encoding/json"
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
)

// credentialKey stores the authenticated credential in the request context.
type credentialKey struct{}

// WithCredential records the authenticated credential of a request (set by
// the SigV4 middleware and the registry token handler).
func WithCredential(ctx context.Context, cred *credentials.Credential) context.Context {
	return context.WithValue(ctx, credentialKey{}, cred)
}

// credentialFromContext returns the authenticated credential, or nil.
func credentialFromContext(ctx context.Context) *credentials.Credential {
	cred, _ := ctx.Value(credentialKey{}).(*credentials.Credential)
	return cred
}

// registryAuth authenticates a /v2/ request with the ECR authorization
// token: HTTP Basic "AWS:<token>" (what `docker login` sends with the
// password from `aws ecr get-login-password`). It returns the access key
// the token was issued for.
func (h *Handler) registryAuth(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return "", false
	}
	if token := bearerToken(header); token != "" {
		// Bearer flow (/v2/token).
		accessKey, err := h.engine.VerifyAuthorizationToken(token)
		return accessKey, err == nil
	}
	username, password, ok := r.BasicAuth()
	if !ok {
		return "", false
	}
	// Docker sends the username as the token too (aws ecr get-login
	// instructs `docker login -u AWS -p <token>`); accept both.
	token := password
	if !strings.HasPrefix(username, "AWS") && token == "" {
		token = username
	}
	accessKey, err := h.engine.VerifyAuthorizationToken(token)
	if err != nil {
		return "", false
	}
	return accessKey, true
}

// bearerToken extracts the token of a Bearer Authorization header.
func bearerToken(header string) string {
	if v, ok := strings.CutPrefix(header, "Bearer "); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// handleRegistryToken serves GET /v2/token: the Bearer flow of the OCI
// Distribution auth spec. The token is the ECR authorization token.
func (h *Handler) handleRegistryToken(w http.ResponseWriter, r *http.Request) {
	// Authenticate with the ECR token as the basic password (docker sends
	// the token it got from GetAuthorizationToken).
	accessKey, ok := h.registryAuth(r)
	if !ok {
		writeRegistryError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
		return
	}
	token, err := h.engine.NewAuthorizationToken(accessKey)
	if err != nil {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", "failed to issue token")
		return
	}
	writeJSONBody(w, map[string]any{
		"token":       token.Token,
		"expires_in":   token.ExpiresAt.Unix(),
		"issued_at":   token.ExpiresAt,
	})
}

// writeRegistryError writes an OCI Distribution error response.
func writeRegistryError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeJSONBody(w, map[string]any{"errors": []map[string]string{{"code": code, "message": message}}})
}

func writeJSONBody(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = jsonEncode(w, v)
}

// basicAuthDecode decodes a Basic Authorization header (tests).
func basicAuthDecode(header string) (string, string, bool) {
	v, ok := strings.CutPrefix(header, "Basic ")
	if !ok {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return "", "", false
	}
	user, pass, _ := strings.Cut(string(raw), ":")
	return user, pass, true
}

// jsonEncode writes v as JSON.
func jsonEncode(w http.ResponseWriter, v any) error {
	return json.NewEncoder(w).Encode(v)
}
