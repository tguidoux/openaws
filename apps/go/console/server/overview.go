package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

// overviewTimeout bounds each service's overview call: a slow service never
// holds the console home back; it is reported as unavailable instead.
const overviewTimeout = 2 * time.Second

// homeOverview is the console home's overview: what needs attention across
// services, a few counts per service, and the latest changes. Everything is
// read from each service's GET /openaws/admin/v1/overview; a service that
// cannot answer is listed in Unavailable and shown nowhere else.
type homeOverview struct {
	Attention []overviewItem
	// AttentionTotal counts every attention item, including those beyond the
	// per-service limit.
	AttentionTotal int
	Services       []serviceOverview
	Recent         []sharedui.HistoryEntry
	// Unavailable lists the services whose overview could not be read, with
	// the reason ("no overview", "admin API disabled", "unreachable").
	Unavailable []unavailableService
	// HasRecent reports whether at least one service keeps a change history.
	HasRecent bool
}

// overviewItem is an attention item with the service it belongs to.
type overviewItem struct {
	admin.OverviewItem
	Service string
	Title   string
	Href    string
	// More is the number of further items of the same service not shown.
	More int
}

type serviceOverview struct {
	Name  string
	Title string
	Href  string
	Stats []admin.OverviewStat
}

type unavailableService struct {
	Title  string
	Reason string
}

// toneRank orders attention items: danger first, then warning, then the rest.
var toneRank = map[string]int{"danger": 0, "warning": 1, "info": 2}

func (a *app) overview(ctx context.Context) homeOverview {
	views := a.views()
	results := make([]*admin.Overview, len(views))
	errs := make([]error, len(views))
	var wg sync.WaitGroup
	for i, s := range views {
		if !s.AdminAPI {
			errs[i] = errAdminDisabled
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, overviewTimeout)
			defer cancel()
			results[i], errs[i] = a.admin(s.apiURL).Overview(cctx)
		}()
	}
	wg.Wait()

	var out homeOverview
	for i, s := range views {
		if errs[i] != nil {
			out.Unavailable = append(out.Unavailable, unavailableService{Title: s.Title, Reason: overviewError(errs[i])})
			continue
		}
		o := results[i]
		base := ""
		if s.HasUI {
			base = strings.TrimSuffix(servicePrefix+s.Name+"/", "/")
		}
		link := func(href string) string {
			if base == "" || href == "" || !strings.HasPrefix(href, "/") {
				return ""
			}
			return base + href
		}
		so := serviceOverview{Name: s.Name, Title: s.Title}
		if base != "" {
			so.Href = base + "/"
		}
		for _, st := range o.Stats {
			st.Href = link(st.Href)
			so.Stats = append(so.Stats, st)
		}
		out.Services = append(out.Services, so)

		total := max(o.AttentionTotal, len(o.Attention))
		out.AttentionTotal += total
		for j, it := range o.Attention {
			item := overviewItem{OverviewItem: it, Service: s.Name, Title: s.Title, Href: link(it.Href)}
			if j == len(o.Attention)-1 {
				item.More = total - len(o.Attention)
			}
			out.Attention = append(out.Attention, item)
		}
		if o.Recent != nil {
			out.HasRecent = true
		}
		for _, it := range o.Recent {
			out.Recent = append(out.Recent, sharedui.HistoryEntry{
				Time: it.Time, Title: it.Title, Detail: it.Detail, Href: link(it.Href), Tone: it.Tone, Source: s.Title,
			})
		}
	}
	sort.SliceStable(out.Attention, func(i, j int) bool {
		return rank(out.Attention[i].Tone) < rank(out.Attention[j].Tone)
	})
	sort.SliceStable(out.Recent, func(i, j int) bool { return out.Recent[i].Time.After(out.Recent[j].Time) })
	if len(out.Recent) > recentLimit {
		out.Recent = out.Recent[:recentLimit]
	}
	return out
}

// recentLimit is the number of latest changes shown on the console home.
const recentLimit = 8

func rank(tone string) int {
	if r, ok := toneRank[tone]; ok {
		return r
	}
	return len(toneRank)
}

var errAdminDisabled = errors.New("admin API disabled")

// overviewError is the short reason shown for a service without overview.
func overviewError(err error) string {
	var se *admin.StatusError
	switch {
	case errors.Is(err, errAdminDisabled):
		return "admin API disabled on this service"
	case errors.As(err, &se) && se.Status == http.StatusNotFound:
		return "this version publishes no overview"
	case errors.Is(err, context.DeadlineExceeded):
		return "did not answer in time"
	case errors.As(err, &se):
		return se.Message
	}
	return "unreachable"
}
