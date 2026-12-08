package ui

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

// maxUploadBytes bounds browser uploads (use the API for larger objects).
const maxUploadBytes = 1 << 30

type handler struct {
	engine         *s3.Engine
	log            logger.LoggerInterface
	endpoint       string
	region         string
	metricsEnabled bool
}

// view is the data passed to every service template: the shared page plus
// page-specific data.
type view struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
	V any
}

func (h *handler) render(w http.ResponseWriter, name string, p *sharedui.Page, data any) {
	p.Base = base
	p.MetricsEnabled = h.metricsEnabled
	v := &view{Page: p, V: data}
	switch d := data.(type) {
	case *sharedui.CredentialsPage:
		v.CredentialsPage = d
	case *sharedui.MetricPage:
		v.MetricPage = d
	case *sharedui.TerraformPage:
		v.TerraformPage = d
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates[name].ExecuteTemplate(w, "layout", v); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

func page(r *http.Request, title string) *sharedui.Page {
	return &sharedui.Page{Title: title, Nav: "buckets", Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success")}
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	se := s3.AsError(err)
	w.WriteHeader(se.Status)
	h.render(w, "error.html", page(r, "Error"), se.Message)
}

func (h *handler) cliEnv() string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page\naws s3 ls",
		h.endpoint, h.region)
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	buckets, err := h.engine.ListBuckets(r.Context(), "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, "Buckets")
	p.CLIEnvVars = h.cliEnv()
	h.render(w, "index.html", p, map[string]any{"Buckets": buckets, "Endpoint": h.endpoint})
}

func (h *handler) createBucket(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	if _, err := h.engine.CreateBucket(r.Context(), name, ""); err != nil {
		redirect(w, r, "/", "", err)
		return
	}
	if r.FormValue("versioning") == "on" {
		_ = h.engine.PutBucketVersioning(r.Context(), name, s3.VersioningEnabled)
	}
	redirect(w, r, bucketPath(name, ""), "Bucket created", nil)
}

// crumb is one breadcrumb of the object browser.
type crumb struct {
	Name   string
	Prefix string
}

func crumbs(prefix string) []crumb {
	var out []crumb
	acc := ""
	for _, part := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if part == "" {
			continue
		}
		acc += part + "/"
		out = append(out, crumb{Name: part, Prefix: acc})
	}
	return out
}

func (h *handler) bucketPage(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	b, err := h.engine.GetBucket(r.Context(), bucket)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	prefix := r.URL.Query().Get("prefix")
	list, err := h.engine.ListObjects(r.Context(), &s3.ListObjectsInput{
		Bucket: bucket, Prefix: prefix, Delimiter: "/", StartAfter: r.URL.Query().Get("after"),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	bp := page(r, bucket)
	bp.Crumbs = []sharedui.NavLink{{Href: "/", Text: "Buckets"}}
	if prefix != "" {
		bp.Crumbs = append(bp.Crumbs, sharedui.NavLink{Href: bucketPath(bucket, ""), Text: bucket})
		cs := crumbs(prefix)
		for _, c := range cs[:len(cs)-1] {
			bp.Crumbs = append(bp.Crumbs, sharedui.NavLink{Href: bucketPath(bucket, c.Prefix), Text: c.Name})
		}
		bp.Title = cs[len(cs)-1].Name
	}
	h.render(w, "bucket.html", bp, map[string]any{
		"Bucket": b, "Prefix": prefix, "Crumbs": crumbs(prefix), "List": list, "Endpoint": h.endpoint,
	})
}

func (h *handler) deleteBucket(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	if err := h.engine.DeleteBucket(r.Context(), bucket); err != nil {
		redirect(w, r, bucketPath(bucket, ""), "", err)
		return
	}
	redirect(w, r, "/", "Bucket deleted", nil)
}

// bulkBuckets deletes the buckets selected on the index page. Every selected
// bucket is attempted; a bucket that still holds objects is reported and the
// others are deleted.
func (h *handler) bulkBuckets(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, "/", "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, "/", "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	done, failed := 0, []string{}
	for _, name := range sel.IDs {
		if err := h.engine.DeleteBucket(r.Context(), name); err != nil {
			failed = append(failed, name+": "+s3.AsError(err).Message)
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d buckets deleted", done)
	if done == 1 {
		msg = "1 bucket deleted"
	}
	if len(failed) > 0 {
		redirect(w, r, "/", "", fmt.Errorf("%s. %d not deleted: %s", msg, len(failed), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, "/", msg, nil)
}

func (h *handler) putVersioning(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	err := h.engine.PutBucketVersioning(r.Context(), bucket, r.FormValue("status"))
	redirect(w, r, bucketPath(bucket, ""), "Versioning updated", err)
}

func (h *handler) putPolicy(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	policy := strings.TrimSpace(r.FormValue("policy"))
	var err error
	if policy == "" {
		err = h.engine.DeleteBucketPolicy(r.Context(), bucket)
	} else {
		err = h.engine.PutBucketPolicy(r.Context(), bucket, policy)
	}
	redirect(w, r, bucketPath(bucket, ""), "Bucket policy saved", err)
}

func (h *handler) upload(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	prefix := r.URL.Query().Get("prefix")
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	reader, err := r.MultipartReader()
	if err != nil {
		redirect(w, r, bucketPath(bucket, prefix), "", &s3.Error{Code: "InvalidRequest", Message: "expected a multipart form", Status: 400})
		return
	}
	count := 0
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			redirect(w, r, bucketPath(bucket, prefix), "", &s3.Error{Code: "InvalidRequest", Message: err.Error(), Status: 400})
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		name := path.Base(part.FileName())
		ct := part.Header.Get("Content-Type")
		if ct == "" || ct == "application/octet-stream" {
			if t := mime.TypeByExtension(path.Ext(name)); t != "" {
				ct = t
			}
		}
		if _, err := h.engine.PutObject(r.Context(), &s3.PutObjectInput{
			Bucket: bucket, Key: prefix + name, Body: part, Meta: s3.ObjectMeta{ContentType: ct},
		}); err != nil {
			redirect(w, r, bucketPath(bucket, prefix), "", err)
			return
		}
		count++
	}
	redirect(w, r, bucketPath(bucket, prefix), fmt.Sprintf("Uploaded %d object(s)", count), nil)
}

func (h *handler) objectPage(w http.ResponseWriter, r *http.Request) {
	bucket, key := r.PathValue("bucket"), r.URL.Query().Get("key")
	obj, err := h.engine.HeadObject(r.Context(), bucket, key, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	versions, err := h.engine.ListObjectVersions(r.Context(), &s3.ListVersionsInput{Bucket: bucket, Prefix: key})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var mine []s3.Object
	for _, v := range versions.Versions {
		if v.Key == key {
			mine = append(mine, v)
		}
	}
	parent := ""
	if i := strings.LastIndex(key, "/"); i >= 0 {
		parent = key[:i+1]
	}
	op := page(r, strings.TrimPrefix(key, parent))
	op.Crumbs = []sharedui.NavLink{{Href: "/", Text: "Buckets"}, {Href: bucketPath(bucket, ""), Text: bucket}}
	for _, c := range crumbs(parent) {
		op.Crumbs = append(op.Crumbs, sharedui.NavLink{Href: bucketPath(bucket, c.Prefix), Text: c.Name})
	}
	h.render(w, "object.html", op, map[string]any{
		"Bucket": bucket, "Object": obj, "Versions": mine, "Parent": parent, "Crumbs": crumbs(parent),
		"URI": "s3://" + bucket + "/" + key,
	})
}

func (h *handler) download(w http.ResponseWriter, r *http.Request) {
	bucket, key := r.PathValue("bucket"), r.URL.Query().Get("key")
	obj, err := h.engine.HeadObject(r.Context(), bucket, key, r.URL.Query().Get("versionId"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	body, err := h.engine.OpenObject(obj)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	defer body.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(key)}))
	w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, body)
}

func (h *handler) deleteObject(w http.ResponseWriter, r *http.Request) {
	bucket, key := r.PathValue("bucket"), r.FormValue("key")
	parent := ""
	if i := strings.LastIndex(key, "/"); i >= 0 {
		parent = key[:i+1]
	}
	_, err := h.engine.DeleteObject(r.Context(), bucket, key, r.FormValue("versionId"), "")
	redirect(w, r, bucketPath(bucket, parent), "Object deleted", err)
}
