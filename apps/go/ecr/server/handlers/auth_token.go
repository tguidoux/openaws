package handlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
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

// sessionTokenKey stores the SigV4 session token (X-Amz-Security-Token) of
// a request in its context.
type sessionTokenKey struct{}

// withSessionToken records the session token of temporary credentials.
func withSessionToken(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionTokenKey{}, token)
}

// sessionTokenFromContext returns the session token of the request, or "".
func sessionTokenFromContext(ctx context.Context) string {
	token, _ := ctx.Value(sessionTokenKey{}).(string)
	return token
}

// registryAuth authenticates a /v2/ request with the ECR authorization
// token: HTTP Basic "AWS:<token>" (what `docker login` sends with the
// password from `aws ecr get-login-password`) or a Bearer token from
// /v2/token. It returns the token claims (the caller's access key).
//
// When a KeyAuthenticator is configured, HTTP Basic "<AccessKeyId>:<secret>"
// is also accepted: a static `docker login` (or k3s registries.yaml, or a
// Kubernetes pull secret) that does not expire every 12 hours. The key is
// authenticated by the KeyAuthenticator (OpenIAM) and the request is then
// authorized exactly like a token for the same key. Temporary credentials
// add their session token in the X-Amz-Security-Token header (clients that
// cannot set headers use GetAuthorizationToken, whose token carries it).
func (h *Handler) registryAuth(r *http.Request) (*ecr.AuthorizationClaims, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return nil, false
	}
	token := bearerToken(header)
	if token == "" {
		username, password, ok := r.BasicAuth()
		if !ok {
			return nil, false
		}
		if claims, ok := h.accessKeyAuth(r, username, password); ok {
			return claims, true
		}
		// Docker sends the username as the token too (aws ecr get-login
		// instructs `docker login -u AWS -p <token>`); accept both.
		token = password
		if !strings.HasPrefix(username, "AWS") && token == "" {
			token = username
		}
	}
	claims, err := h.engine.ParseAuthorizationToken(token)
	if err != nil {
		return nil, false
	}
	return claims, true
}

// accessKeyAuth authenticates HTTP Basic "<AccessKeyId>:<secret>" with the
// configured KeyAuthenticator. The username "AWS" is the token flow.
func (h *Handler) accessKeyAuth(r *http.Request, accessKeyID, secret string) (*ecr.AuthorizationClaims, bool) {
	if h.opts.KeyAuth == nil || accessKeyID == "" || secret == "" || strings.HasPrefix(accessKeyID, "AWS") {
		return nil, false
	}
	sessionToken := strings.TrimSpace(r.Header.Get("X-Amz-Security-Token"))
	if err := h.opts.KeyAuth.AuthenticateKey(r.Context(), accessKeyID, secret, sessionToken); err != nil {
		h.log.Warningf("registry basic auth of access key %q rejected: %v", accessKeyID, err)
		return nil, false
	}
	return &ecr.AuthorizationClaims{AccessKeyID: accessKeyID, SessionToken: sessionToken}, true
}

// bearerToken extracts the token of a Bearer Authorization header.
func bearerToken(header string) string {
	if v, ok := strings.CutPrefix(header, "Bearer "); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// handleRegistryToken serves GET /v2/token: the Bearer flow of the OCI
// Distribution auth spec. The Bearer token is a new ECR authorization token
// for the same caller that never outlives the presented one.
func (h *Handler) handleRegistryToken(w http.ResponseWriter, r *http.Request) {
	claims, _, ok := h.registryCaller(w, r)
	if !ok {
		return
	}
	token, err := h.engine.IssueAuthorizationToken(ecr.AuthorizationTokenInput{
		AccessKeyID: claims.AccessKeyID, SessionToken: claims.SessionToken, NotAfter: claims.ExpiresAt,
	})
	if err != nil {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", "failed to issue token")
		return
	}
	now := time.Now().UTC()
	writeJSONBody(w, map[string]any{
		"token":      token.Token,
		"expires_in": int64(token.ExpiresAt.Sub(now).Seconds()),
		"issued_at":  now.Format(time.RFC3339),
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
