package ui

import (
	"net/http"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/sessions"
)

func (h *handler) sessionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /sessions", h.handleSessions)
	mux.HandleFunc("POST /sessions/terminate", h.handleTerminateSession)
}

type sessionsData struct {
	State    string
	Sessions []*sessions.Session
	Region   string
	Endpoint string
	// List is the sort and page of the session list.
	List sharedui.ListState
}

func (h *handler) handleSessions(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state != "History" {
		state = "Active"
	}
	// Every session of the state is listed (the engine pages by token),
	// then sorted and paged for the page.
	var all []*sessions.Session
	for tok := ""; ; {
		out, err := h.Sessions.Describe(r.Context(), &sessions.DescribeSessionsInput{State: state, MaxResults: 200, NextToken: tok})
		if err != nil {
			p := h.newPage(r, "Session Manager", "sessions", &sessionsData{State: state})
			p.Error = errorMessage(err)
			h.render(w, "sessions.html", p)
			return
		}
		all = append(all, out.Sessions...)
		if out.NextToken == "" {
			break
		}
		tok = out.NextToken
	}
	d := &sessionsData{State: state, Region: h.Region, Endpoint: h.EndpointURL}
	d.List = sharedui.NewList(r, "-started", []string{"id", "target", "status", "document", "owner", "started", "ended"}, len(all)).
		Columns("id", "Session ID", "target", "Target", "status", "Status", "document", "Document", "owner", "Owner", "started", "Started", "ended", "Ended")
	sharedui.SortBy(all, d.List.Sort, func(s *sessions.Session) sharedui.SortKey {
		switch d.List.Sort.Key {
		case "target":
			return sharedui.SortKey{Text: s.Target, Tie: s.SessionID}
		case "status":
			return sharedui.SortKey{Text: s.Status, Tie: s.SessionID}
		case "document":
			return sharedui.SortKey{Text: s.DocumentName, Tie: s.SessionID}
		case "owner":
			return sharedui.SortKey{Text: s.Owner, Tie: s.SessionID}
		case "started":
			return sharedui.SortKey{Time: timeOf(s.StartDate), Tie: s.SessionID}
		case "ended":
			return sharedui.SortKey{Time: timeOf(s.EndDate), Tie: s.SessionID}
		}
		return sharedui.SortKey{Text: s.SessionID}
	})
	d.Sessions = sharedui.PageSlice(all, d.List.List)
	p := h.newPage(r, "Session Manager", "sessions", d)
	if state == "Active" {
		p.Refresh = 5
	}
	h.render(w, "sessions.html", p)
}

func (h *handler) handleTerminateSession(w http.ResponseWriter, r *http.Request) {
	id := r.FormValue("id")
	if _, err := h.Sessions.Terminate(r.Context(), &sessions.TerminateSessionInput{SessionID: id}); err != nil {
		redirect(w, r, "/sessions", "error", errorMessage(err))
		return
	}
	redirect(w, r, "/sessions", "success", "Terminated "+id)
}
