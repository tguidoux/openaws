// Package ui is the OpenS3 web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages,
// plus a bucket and object browser. Pages talk to the domain engine directly
// (no wire protocol).
package ui

import (
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/s3/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenS3",
	NavLinks:    []sharedui.NavLink{{Key: "buckets", Href: "/", Text: "Buckets"}},
}

// templates holds every page; "partials.html" is included by the service
// pages (it is not a page itself).
var templates = parseTemplates()

func parseTemplates() map[string]*template.Template {
	partial := mustRead("templates/partials.html")
	pages := map[string]string{
		"credentials.html": sharedui.CredentialsTemplate(),
		"metrics.html":     sharedui.MetricsTemplate(),
		"terraform.html":   sharedui.TerraformTemplate(),
	}
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if e.Name() != "partials.html" {
			pages[e.Name()] = mustRead("templates/"+e.Name()) + partial
		}
	}
	return sharedui.ParsePages(pages, funcs)
}

func mustRead(name string) string {
	data, err := templateFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var funcs = template.FuncMap{
	"bytes": formatBytes,
	"fmtTime": func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"basename": func(key, prefix string) string { return strings.TrimPrefix(key, prefix) },
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// Server is the OpenS3 web dashboard.
type Server = sharedui.Server

// NewServer creates the UI server on the given port.
func NewServer(port int, engine *s3.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /buckets", h.createBucket)
	mux.HandleFunc("POST /buckets/bulk", h.bulkBuckets)
	mux.HandleFunc("GET /buckets/{bucket}", h.bucketPage)
	mux.HandleFunc("POST /buckets/{bucket}/delete", h.deleteBucket)
	mux.HandleFunc("POST /buckets/{bucket}/versioning", h.putVersioning)
	mux.HandleFunc("POST /buckets/{bucket}/policy", h.putPolicy)
	mux.HandleFunc("POST /buckets/{bucket}/upload", h.upload)
	mux.HandleFunc("GET /buckets/{bucket}/object", h.objectPage)
	mux.HandleFunc("GET /buckets/{bucket}/download", h.download)
	mux.HandleFunc("POST /buckets/{bucket}/object/delete", h.deleteObject)
	mux.HandleFunc("POST /buckets/{bucket}/objects/bulk", h.bulkObjects)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opens3_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "s3", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
		Notes: []string{
			"Provider v6 manages bucket tags with S3 Control, which the AWS SDK sends to <account-id>.<s3control endpoint host>: that name must resolve to this server (*.localhost does on most systems; otherwise use a wildcard DNS record).",
		},
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", tp.Page, tp)
	})
	return sharedui.NewServer(port, mux, nil)
}

// redirect sends the browser to path with a success or error flash message.
// errorText is the message shown for err: the S3 error's own message, or
// the text of any other error (the messages the UI writes itself, such as
// "select at least one row").
func errorText(err error) string {
	var e *s3.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}

func redirect(w http.ResponseWriter, r *http.Request, path, success string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", errorText(err))
	} else if success != "" {
		q.Set("success", success)
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + q.Encode()
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func bucketPath(bucket, prefix string) string {
	p := "/buckets/" + url.PathEscape(bucket)
	if prefix != "" {
		p += "?prefix=" + url.QueryEscape(prefix)
	}
	return p
}
