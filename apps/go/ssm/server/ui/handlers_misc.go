package ui

import (
	"net/http"
	"strconv"
	"strings"
)

// --- KMS keys ---

func (h *handler) keyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /keys", h.handleKeys)
	mux.HandleFunc("POST /keys", h.handleCreateKey)
}

func (h *handler) handleKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.KMS.ListKeys()
	p := h.newPage(r, "KMS keys", "keys", keys)
	if err != nil {
		p.Error = errorMessage(err)
	}
	h.render(w, "keys.html", p)
}

func (h *handler) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	alias := strings.TrimSpace(r.FormValue("alias"))
	if alias != "" && !strings.HasPrefix(alias, "alias/") {
		alias = "alias/" + alias
	}
	k, err := h.KMS.CreateKey(r.FormValue("description"), alias)
	if err != nil {
		redirect(w, r, "/keys", "error", errorMessage(err))
		return
	}
	redirect(w, r, "/keys", "success", "Created key "+k.KeyID)
}

// itoa and parseInt64 are small helpers used by the parameter pages.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func parseInt64(s string) (int64, error) { return strconv.ParseInt(strings.TrimSpace(s), 10, 64) }
