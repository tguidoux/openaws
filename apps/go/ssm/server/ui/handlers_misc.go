package ui

import (
	"net/http"
	"strconv"
	"strings"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/kms"
)

// --- KMS keys ---

func (h *handler) keyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /keys", h.handleKeys)
	mux.HandleFunc("POST /keys", h.handleCreateKey)
}

// keysData is the KMS keys page: the rows of the current page and the list
// state (sort and page) of the headers and the pager.
type keysData struct {
	Keys []*kms.KeyInfo
	List sharedui.ListState
}

func (h *handler) handleKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.KMS.ListKeys()
	d := &keysData{Keys: keys}
	if err != nil {
		p := h.newPage(r, "KMS keys", "keys", d)
		p.Error = errorMessage(err)
		h.render(w, "keys.html", p)
		return
	}
	d.List = sharedui.NewList(r, "alias", []string{"alias", "id", "description", "created"}, len(keys)).
		Columns("alias", "Aliases", "id", "Key ID", "description", "Description", "created", "Created")
	sharedui.SortBy(keys, d.List.Sort, func(k *kms.KeyInfo) sharedui.SortKey {
		switch d.List.Sort.Key {
		case "id":
			return sharedui.SortKey{Text: k.KeyID}
		case "description":
			return sharedui.SortKey{Text: k.Description, Tie: k.KeyID}
		case "created":
			return sharedui.SortKey{Time: k.CreatedAt.Unix(), Text: k.KeyID}
		}
		return sharedui.SortKey{Text: strings.Join(k.Aliases, ","), Tie: k.KeyID}
	})
	d.Keys = sharedui.PageSlice(keys, d.List.List)
	h.render(w, "keys.html", h.newPage(r, "KMS keys", "keys", d))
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
