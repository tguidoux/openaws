package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

// RegistryAuthenticator resolves the caller of a /v2/ request from the
// claims of its ECR authorization token. The server plugs in the local
// credential store or OpenIAM (see apps/go/ecr/server/registry_auth.go);
// without one, a valid token is enough (authentication disabled).
type RegistryAuthenticator interface {
	// Authenticate checks that the access key the token was issued for is
	// still valid and returns the principal to authorize requests for. An
	// error wrapping ErrRegistryUnavailable is a server-side failure (503);
	// any other error rejects the token (401).
	Authenticate(r *http.Request, claims *ecr.AuthorizationClaims) (RegistryPrincipal, error)
}

// RegistryPrincipal authorizes the registry requests of one caller.
type RegistryPrincipal interface {
	// Authorize allows an ECR action ("BatchGetImage", without the "ecr:"
	// prefix) on a repository, or registry-wide when repository is "".
	Authorize(r *http.Request, action, repository string) error
}

// ErrRegistryUnavailable marks authentication failures that are not the
// caller's fault (OpenIAM unreachable, storage errors).
var ErrRegistryUnavailable = errors.New("the registry could not authenticate the request")

// allowAll is the principal of tokens when no authenticator is configured
// or the caller is authorized without OpenIAM.
type allowAll struct{}

func (allowAll) Authorize(*http.Request, string, string) error { return nil }

// AllowAllPrincipal returns a principal that allows every registry action
// (authentication without OpenIAM).
func AllowAllPrincipal() RegistryPrincipal { return allowAll{} }

// registryCaller authenticates a /v2/ request. It writes the error and
// returns ok=false when the request is not authenticated.
func (h *Handler) registryCaller(w http.ResponseWriter, r *http.Request) (*ecr.AuthorizationClaims, RegistryPrincipal, bool) {
	claims, ok := h.registryAuth(r)
	if !ok {
		writeUnauthorized(w)
		return nil, nil, false
	}
	if h.opts.RegistryAuth == nil {
		return claims, allowAll{}, true
	}
	principal, err := h.opts.RegistryAuth.Authenticate(r, claims)
	if err != nil {
		if errors.Is(err, ErrRegistryUnavailable) {
			h.log.Errorf("registry authentication of access key %q failed: %v", claims.AccessKeyID, err)
			writeRegistryError(w, http.StatusServiceUnavailable, "UNKNOWN", "the request could not be authenticated, try again later")
			return nil, nil, false
		}
		h.log.Warningf("registry token of access key %q rejected: %v", claims.AccessKeyID, err)
		writeUnauthorized(w)
		return nil, nil, false
	}
	return claims, principal, true
}

// registryCheck is one action a registry request needs on a repository.
type registryCheck struct {
	action, repository string
}

// registryChecks returns the ECR actions a /v2/<name>/<resource> request
// needs. They match the actions the AWS ECR registry requires for the same
// docker/OCI calls, so ECR IAM and repository policies work unchanged.
func registryChecks(r *http.Request, name, resource string) []registryCheck {
	on := func(actions ...string) []registryCheck {
		out := make([]registryCheck, 0, len(actions))
		for _, a := range actions {
			out = append(out, registryCheck{action: a, repository: name})
		}
		return out
	}
	switch {
	case resource == "tags/list":
		return on("ListImages")
	case resource == "blobs/uploads" || resource == "blobs/uploads/":
		q := r.URL.Query()
		if q.Get("mount") != "" && q.Get("from") != "" {
			return append(on("InitiateLayerUpload"),
				registryCheck{action: "BatchGetImage", repository: q.Get("from")},
				registryCheck{action: "GetDownloadUrlForLayer", repository: q.Get("from")})
		}
		if q.Get("digest") != "" {
			return on("InitiateLayerUpload", "UploadLayerPart", "CompleteLayerUpload")
		}
		return on("InitiateLayerUpload")
	case strings.HasPrefix(resource, "blobs/uploads/"):
		switch {
		case r.Method == http.MethodDelete:
			return on("InitiateLayerUpload")
		case r.Method == http.MethodPut && r.URL.Query().Get("digest") != "":
			if r.ContentLength != 0 {
				return on("UploadLayerPart", "CompleteLayerUpload")
			}
			return on("CompleteLayerUpload")
		default:
			return on("UploadLayerPart")
		}
	case strings.HasPrefix(resource, "blobs/"):
		switch r.Method {
		case http.MethodHead:
			return on("BatchCheckLayerAvailability")
		case http.MethodDelete:
			return on("BatchDeleteImage")
		default:
			return on("GetDownloadUrlForLayer")
		}
	case strings.HasPrefix(resource, "manifests/"):
		switch r.Method {
		case http.MethodPut:
			return on("PutImage")
		case http.MethodDelete:
			return on("BatchDeleteImage")
		default:
			return on("BatchGetImage")
		}
	}
	return nil
}

// authorizeRegistry runs the checks of a request. It writes an OCI DENIED
// error and returns false when one of them is denied.
func (h *Handler) authorizeRegistry(w http.ResponseWriter, r *http.Request, principal RegistryPrincipal, checks []registryCheck) bool {
	for _, c := range checks {
		if err := principal.Authorize(r, c.action, c.repository); err != nil {
			writeRegistryError(w, http.StatusForbidden, "DENIED", deniedMessage(err))
			return false
		}
	}
	return true
}

// deniedMessage returns the message of an authorization error ("AccessDenied:
// <message>" errors keep only the message).
func deniedMessage(err error) string {
	msg := err.Error()
	if _, rest, ok := strings.Cut(msg, ": "); ok && strings.HasPrefix(msg, "AccessDenied") {
		return rest
	}
	return msg
}

func writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="ecr"`)
	writeRegistryError(w, http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
}
