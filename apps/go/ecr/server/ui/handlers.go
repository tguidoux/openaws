package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type handler struct {
	engine         *ecr.Engine
	log            logger.LoggerInterface
	endpoint       string
	region         string
	metricsEnabled bool
}

// view is the data passed to every service template: the shared page plus
// page-specific data. Embedded shared page types are used by the shared
// credentials and metrics templates.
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

func page(r *http.Request, title, nav string) *sharedui.Page {
	return &sharedui.Page{Title: title, Nav: nav, Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success")}
}

func uiCtx(r *http.Request) context.Context { return r.Context() }

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	fe := ecr.AsError(err)
	status := http.StatusInternalServerError
	if fe.Status != 0 {
		status = fe.Status
	}
	w.WriteHeader(status)
	h.render(w, "error.html", page(r, sharedui.ErrorTitle(status), "repos"), sharedui.ErrorPage{
		Message: fe.Message, NotFound: status == http.StatusNotFound, BackHref: "/", BackText: "Repositories",
	})
}

func (h *handler) cliEnv() string {
	return fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page",
		h.endpoint, h.region)
}

// ---------------------------------------------------------------------------
// Repositories
// ---------------------------------------------------------------------------

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	repos, _, err := h.engine.ListRepositories(r.Context(), 1000, "", nil, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, "Repositories", "repos")
	p.CLIEnvVars = h.cliEnv()
	list := sharedui.NewList(r, "name", []string{"name", "images", "created"}, len(repos)).
		Columns("name", "Name", "images", "Images", "created", "Created")
	sharedui.SortBy(repos, list.Sort, func(rp ecr.Repository) sharedui.SortKey {
		switch list.Sort.Key {
		case "images":
			return sharedui.SortKey{Number: float64(rp.ImageCount), Text: rp.RepositoryName}
		case "created":
			return sharedui.SortKey{Time: rp.CreatedAt.Unix(), Text: rp.RepositoryName}
		}
		return sharedui.SortKey{Text: rp.RepositoryName}
	})
	h.render(w, "index.html", p, map[string]any{"Repos": sharedui.PageSlice(repos, list.List), "List": list, "Endpoint": h.endpoint})
}

func (h *handler) createRepo(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	_, err := h.engine.CreateRepository(uiCtx(r), ecr.CreateRepositoryInput{
		RepositoryName:     name,
		ImageTagMutability: r.FormValue("imageTagMutability"),
		ScanOnPush:         r.FormValue("scanOnPush") == "on",
	})
	if err != nil {
		redirect(w, r, "/", "", err)
		return
	}
	redirect(w, r, repoPath(name), "Repository created", nil)
}

func (h *handler) repoPage(w http.ResponseWriter, r *http.Request, name string) {
	repo, err := h.engine.GetRepository(r.Context(), name)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	images, _, err := h.engine.DescribeImages(r.Context(), name, 1000, "", nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, name, "repos")
	h.render(w, "repo.html", p, map[string]any{
		"Repo": repo, "Images": images, "Endpoint": h.endpoint, "URI": h.engine.RepositoryURI(name),
	})
}

func (h *handler) deleteRepo(w http.ResponseWriter, r *http.Request, name string) {
	force := r.FormValue("force") == "on"
	if err := h.engine.DeleteRepository(r.Context(), name, force); err != nil {
		redirect(w, r, repoPath(name), "", err)
		return
	}
	redirect(w, r, "/", "Repository deleted", nil)
}

// bulkRepos deletes the repositories selected on the index page. A
// repository that still holds images is kept and reported (deleting it
// needs the force flag on its own page).
func (h *handler) bulkRepos(w http.ResponseWriter, r *http.Request) {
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
		if err := h.engine.DeleteRepository(r.Context(), name, false); err != nil {
			failed = append(failed, name+": "+ecr.AsError(err).Message)
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d repositories deleted", done)
	if done == 1 {
		msg = "1 repository deleted"
	}
	if len(failed) > 0 {
		redirect(w, r, "/", "", fmt.Errorf("%s. %d not deleted: %s", msg, len(failed), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, "/", msg, nil)
}

func (h *handler) deleteImages(w http.ResponseWriter, r *http.Request, name string) {
	var ids []ecr.ImageIdentifier
	for _, digest := range r.Form["ids"] {
		ids = append(ids, ecr.ImageIdentifier{ImageDigest: digest})
	}
	if len(ids) == 0 {
		redirect(w, r, repoPath(name), "", fmt.Errorf("select at least one image"))
		return
	}
	_, _, err := h.engine.BatchDeleteImage(r.Context(), name, ids)
	redirect(w, r, repoPath(name), "Images deleted", err)
}

func (h *handler) putMutability(w http.ResponseWriter, r *http.Request, name string) {
	_, err := h.engine.PutImageTagMutability(r.Context(), name, r.FormValue("imageTagMutability"))
	redirect(w, r, repoPath(name), "Tag mutability updated", err)
}

func (h *handler) putScanOnPush(w http.ResponseWriter, r *http.Request, name string) {
	_, err := h.engine.PutImageScanningConfiguration(r.Context(), name, r.FormValue("scanOnPush") == "on")
	redirect(w, r, repoPath(name), "Scan on push updated", err)
}

// ---------------------------------------------------------------------------
// Image detail
// ---------------------------------------------------------------------------

func (h *handler) imagePage(w http.ResponseWriter, r *http.Request, name, digest string) {
	img, err := h.engine.GetImage(r.Context(), name, "", digest)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	img.ImageTags = h.tags(r.Context(), name, digest)
	detail := parseManifest(img.ImageManifest)
	p := page(r, "Image "+shortDigest(digest), "repos")
	h.render(w, "image.html", p, map[string]any{
		"Repo": name, "Image": img, "Detail": detail,
	})
}

// manifestDetail is the parsed manifest shown on the image page.
type manifestDetail struct {
	MediaType string
	Config    map[string]any
	Layers    []ecrLayer
	Children  []ecrLayer
	Manifest  string
}

type ecrLayer struct {
	Digest string
	Size   int64
}

// parseManifest extracts the UI view of a manifest.
func parseManifest(body string) *manifestDetail {
	detail := &manifestDetail{Manifest: body, Config: map[string]any{}}
	var m struct {
		MediaType string `json:"mediaType"`
		Config    struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
		Manifests []struct {
			Digest    string `json:"digest"`
			Size      int64  `json:"size"`
			MediaType string `json:"mediaType"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		return detail
	}
	detail.MediaType = m.MediaType
	if m.Config.Digest != "" {
		detail.Config = map[string]any{"digest": m.Config.Digest, "size": m.Config.Size}
	}
	for _, l := range m.Layers {
		detail.Layers = append(detail.Layers, ecrLayer{Digest: l.Digest, Size: l.Size})
	}
	for _, c := range m.Manifests {
		detail.Children = append(detail.Children, ecrLayer{Digest: c.Digest, Size: c.Size})
	}
	return detail
}

func (h *handler) tags(ctx context.Context, repo, digest string) []string {
	images, _, err := h.engine.ListImages(ctx, repo, 1000, "", "", "")
	if err != nil {
		return nil
	}
	var tags []string
	for _, img := range images {
		if img.ImageTag != "" && img.ImageDigest == digest {
			tags = append(tags, img.ImageTag)
		}
	}
	sort.Strings(tags)
	return tags
}

func shortDigest(d string) string {
	if len(d) > 19 {
		return d[:19] + "…"
	}
	return d
}

// ---------------------------------------------------------------------------
// Repository policy + lifecycle
// ---------------------------------------------------------------------------

func (h *handler) policyPage(w http.ResponseWriter, r *http.Request, name string) {
	if _, err := h.engine.GetRepository(r.Context(), name); err != nil {
		h.fail(w, r, err)
		return
	}
	policy, err := h.engine.GetRepositoryPolicy(r.Context(), name)
	if err != nil && !ecr.IsNotFound(err) {
		h.fail(w, r, err)
		return
	}
	p := page(r, name+" policy", "repos")
	h.render(w, "policy.html", p, map[string]any{"Repo": name, "Policy": policy, "Arn": h.engine.RepositoryArn(name)})
}

func (h *handler) savePolicy(w http.ResponseWriter, r *http.Request, name string) {
	err := h.engine.SetRepositoryPolicy(r.Context(), name, r.FormValue("policy"), false)
	redirect(w, r, repoPath(name)+"/policy", "Policy saved", err)
}

func (h *handler) deletePolicy(w http.ResponseWriter, r *http.Request, name string) {
	err := h.engine.DeleteRepositoryPolicy(r.Context(), name)
	redirect(w, r, repoPath(name)+"/policy", "Policy deleted", err)
}

func (h *handler) lifecyclePage(w http.ResponseWriter, r *http.Request, name string) {
	if _, err := h.engine.GetRepository(r.Context(), name); err != nil {
		h.fail(w, r, err)
		return
	}
	policy, err := h.engine.GetLifecyclePolicy(r.Context(), name)
	if err != nil && !ecr.IsNotFound(err) {
		h.fail(w, r, err)
		return
	}
	p := page(r, name+" lifecycle", "repos")
	h.render(w, "lifecycle.html", p, map[string]any{"Repo": name, "Policy": policy})
}

func (h *handler) saveLifecycle(w http.ResponseWriter, r *http.Request, name string) {
	err := h.engine.PutLifecyclePolicy(r.Context(), name, r.FormValue("policy"))
	redirect(w, r, repoPath(name)+"/lifecycle", "Lifecycle policy saved", err)
}

func (h *handler) deleteLifecycle(w http.ResponseWriter, r *http.Request, name string) {
	err := h.engine.DeleteLifecyclePolicy(r.Context(), name)
	redirect(w, r, repoPath(name)+"/lifecycle", "Lifecycle policy deleted", err)
}

func (h *handler) previewLifecycle(w http.ResponseWriter, r *http.Request, name string) {
	previewID, err := h.engine.StartLifecyclePolicyPreview(r.Context(), name, r.FormValue("policy"))
	if err != nil {
		redirect(w, r, repoPath(name)+"/lifecycle", "", err)
		return
	}
	preview, err := h.engine.GetLifecyclePolicyPreview(r.Context(), name, previewID, 1000, "")
	if err != nil {
		redirect(w, r, repoPath(name)+"/lifecycle", "", err)
		return
	}
	policy, _ := h.engine.GetLifecyclePolicy(r.Context(), name)
	p := page(r, name+" lifecycle", "repos")
	h.render(w, "lifecycle.html", p, map[string]any{
		"Repo": name, "Policy": policy, "Preview": preview,
	})
}

// ---------------------------------------------------------------------------
// Pull-through cache rules
// ---------------------------------------------------------------------------

func (h *handler) pullThroughPage(w http.ResponseWriter, r *http.Request) {
	rules, err := h.engine.DescribePullThroughCacheRules(r.Context(), nil)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	p := page(r, "Pull-through cache", "pullthrough")
	h.render(w, "pullthrough.html", p, map[string]any{"Rules": rules})
}

func (h *handler) createPullThrough(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.CreatePullThroughCacheRule(r.Context(),
		strings.TrimSpace(r.FormValue("prefix")), r.FormValue("upstream"), r.FormValue("credentialArn"), "")
	redirect(w, r, "/pullthrough", "Rule created", err)
}

func (h *handler) deletePullThrough(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeletePullThroughCacheRule(r.Context(), r.PathValue("prefix"))
	redirect(w, r, "/pullthrough", "Rule deleted", err)
}

// bulkPullThrough deletes the selected pull-through cache rules.
func (h *handler) bulkPullThrough(w http.ResponseWriter, r *http.Request) {
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, "/pullthrough", "", err)
		return
	}
	if sel.Action != "delete" {
		redirect(w, r, "/pullthrough", "", fmt.Errorf("unknown action %q", sel.Action))
		return
	}
	done, failed := 0, []string{}
	for _, prefix := range sel.IDs {
		if err := h.engine.DeletePullThroughCacheRule(r.Context(), prefix); err != nil {
			failed = append(failed, prefix+": "+ecr.AsError(err).Message)
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d rules deleted", done)
	if done == 1 {
		msg = "1 rule deleted"
	}
	if len(failed) > 0 {
		redirect(w, r, "/pullthrough", "", fmt.Errorf("%s. %d not deleted: %s", msg, len(failed), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, "/pullthrough", msg, nil)
}

// ---------------------------------------------------------------------------
// Registry settings
// ---------------------------------------------------------------------------

func (h *handler) registryPage(w http.ResponseWriter, r *http.Request) {
	settings, err := h.engine.DescribeRegistry(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	scanType, rules, _ := h.engine.GetRegistryScanningConfiguration(r.Context())
	p := page(r, "Registry", "registry")
	h.render(w, "registry.html", p, map[string]any{
		"Settings": settings, "ScanType": scanType, "ScanRules": rules,
	})
}

func (h *handler) saveRegistryPolicy(w http.ResponseWriter, r *http.Request) {
	err := h.engine.PutRegistryPolicy(r.Context(), r.FormValue("policy"))
	redirect(w, r, "/registry", "Registry policy saved", err)
}

func (h *handler) saveScanning(w http.ResponseWriter, r *http.Request) {
	err := h.engine.PutRegistryScanningConfiguration(r.Context(), r.FormValue("scanType"), nil)
	redirect(w, r, "/registry", "Scanning configuration saved", err)
}
