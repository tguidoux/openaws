package ui

import (
	"net/http"
	"strings"
)

// routeRepo dispatches the /repos/<name>[/<action>...] routes. Repository
// names contain slashes, so the actions are matched from the end of the
// path instead of ServeMux patterns.
func (h *handler) routeRepo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	// The wildcard captures <name>[/<action>...]; split the action off by
	// matching the known action suffixes from the end.
	action, rest := "", name
	for _, suffix := range []string{
		"/images/delete", "/lifecycle/preview", "/lifecycle/delete", "/policy/delete",
		"/mutability", "/scan", "/policy", "/lifecycle", "/delete",
	} {
		if strings.HasSuffix(rest, suffix) {
			action, rest = strings.TrimPrefix(suffix, "/"), strings.TrimSuffix(rest, suffix)
			break
		}
	}
	// Digest paths: <name>/images/<digest>.
	digest := ""
	if i := strings.LastIndex(rest, "/images/"); i >= 0 {
		digest = rest[i+len("/images/"):]
		rest = rest[:i]
		action = "image"
	}
	name = rest

	switch action {
	case "":
		switch r.Method {
		case http.MethodGet:
			h.repoPage(w, r, name)
		case http.MethodPost:
			h.deleteRepo(w, r, name)
		default:
			http.NotFound(w, r)
		}
	case "delete":
		h.deleteRepo(w, r, name)
	case "images/delete":
		h.deleteImages(w, r, name)
	case "mutability":
		h.putMutability(w, r, name)
	case "scan":
		h.putScanOnPush(w, r, name)
	case "image":
		h.imagePage(w, r, name, digest)
	case "policy":
		switch r.Method {
		case http.MethodGet:
			h.policyPage(w, r, name)
		case http.MethodPost:
			h.savePolicy(w, r, name)
		default:
			http.NotFound(w, r)
		}
	case "policy/delete":
		h.deletePolicy(w, r, name)
	case "lifecycle":
		switch r.Method {
		case http.MethodGet:
			h.lifecyclePage(w, r, name)
		case http.MethodPost:
			h.saveLifecycle(w, r, name)
		default:
			http.NotFound(w, r)
		}
	case "lifecycle/delete":
		h.deleteLifecycle(w, r, name)
	case "lifecycle/preview":
		h.previewLifecycle(w, r, name)
	default:
		http.NotFound(w, r)
	}
}
