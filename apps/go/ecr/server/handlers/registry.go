package handlers

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// handleRegistry serves the OCI Distribution API under /v2/<name>/...:
// manifests, blobs, uploads and tags. The repository name is the wildcard
// path value; the resource is the last path segments.
func (h *Handler) handleRegistry(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == RegistryPrefix {
		h.handleRegistryBase(w, r)
		return
	}
	_, principal, ok := h.registryCaller(w, r)
	if !ok {
		return
	}
	// Split /v2/<repo>/<resource...>: the resource starts at the last
	// manifests/, blobs/ or tags/list marker (repository names may contain
	// slashes).
	path := strings.TrimPrefix(r.URL.Path, RegistryPrefix)
	name, resource := path, ""
	for _, marker := range []string{"manifests/", "blobs/", "tags/list"} {
		if i := strings.LastIndex(path, marker); i > 0 {
			name, resource = path[:i-1], path[i:]
			break
		}
	}
	if checks := registryChecks(r, name, resource); !h.authorizeRegistry(w, r, principal, checks) {
		return
	}
	if !h.ensureRepositoryOnPush(w, r, principal, name, resource) {
		return
	}
	switch {
	case resource == "tags/list":
		h.handleTagsList(w, r, name)
	case resource == "blobs/uploads" || resource == "blobs/uploads/":
		h.handleUploadStart(w, r, name)
	case strings.HasPrefix(resource, "blobs/uploads/"):
		h.handleUpload(w, r, name, strings.TrimPrefix(resource, "blobs/uploads/"))
	case strings.HasPrefix(resource, "blobs/"):
		h.handleBlob(w, r, name, strings.TrimPrefix(resource, "blobs/"))
	case strings.HasPrefix(resource, "manifests/"):
		h.handleManifest(w, r, name, strings.TrimPrefix(resource, "manifests/"))
	case resource == "":
		writeRegistryError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
	default:
		writeRegistryError(w, http.StatusNotFound, "NAME_UNKNOWN", "unknown endpoint")
	}
}

// ensureRepositoryOnPush creates the repository of a push (upload start) when
// it is missing and CreateOnPush is on, after authorizing ecr:CreateRepository.
// Every blob upload of a push starts with POST /v2/<name>/blobs/uploads/, so
// that is the one place to do it. It returns false after writing an error.
func (h *Handler) ensureRepositoryOnPush(w http.ResponseWriter, r *http.Request, principal RegistryPrincipal, name, resource string) bool {
	if !h.opts.CreateOnPush || r.Method != http.MethodPost || (resource != "blobs/uploads" && resource != "blobs/uploads/") {
		return true
	}
	if _, err := h.engine.GetRepository(r.Context(), name); err == nil {
		return true
	} else if !ecr.IsNotFound(err) {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return false
	}
	if !h.authorizeRegistry(w, r, principal, []registryCheck{{action: "CreateRepository", repository: name}}) {
		return false
	}
	if _, err := h.engine.CreateRepository(r.Context(), ecr.CreateRepositoryInput{RepositoryName: name}); err != nil {
		// A concurrent push may have created it first.
		if _, getErr := h.engine.GetRepository(r.Context(), name); getErr != nil {
			writeRegistryError(w, http.StatusBadRequest, "NAME_INVALID", ecr.AsError(err).Message)
			return false
		}
	}
	h.log.Infof("created repository %q on push", name)
	return true
}

// handleCatalog serves GET /v2/_catalog.
// Only the repositories the caller may describe (ecr:DescribeRepositories)
// are listed.
func (h *Handler) handleCatalog(w http.ResponseWriter, r *http.Request) {
	_, principal, ok := h.registryCaller(w, r)
	if !ok {
		return
	}
	repos, _, err := h.engine.ListRepositories(r.Context(), 1000, "", nil, "")
	if err != nil {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	names := make([]string, 0, len(repos))
	for _, repo := range repos {
		if principal.Authorize(r, "DescribeRepositories", repo.RepositoryName) == nil {
			names = append(names, repo.RepositoryName)
		}
	}
	writeJSONBody(w, map[string]any{"repositories": names})
}

// handleTagsList serves GET /v2/<name>/tags/list.
func (h *Handler) handleTagsList(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	if _, err := h.engine.GetRepository(r.Context(), name); err != nil {
		writeRegistryError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
		return
	}
	images, _, err := h.engine.ListImages(r.Context(), name, 1000, "", "", "")
	if err != nil {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	tags := make([]string, 0, len(images))
	for _, img := range images {
		if img.ImageTag != "" {
			tags = append(tags, img.ImageTag)
		}
	}
	writeJSONBody(w, map[string]any{"name": name, "tags": tags})
}

// handleManifest serves GET/HEAD/PUT/DELETE /v2/<name>/manifests/<reference>.
func (h *Handler) handleManifest(w http.ResponseWriter, r *http.Request, name, reference string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		h.getManifest(w, r, name, reference)
	case http.MethodPut:
		h.putManifest(w, r, name, reference)
	case http.MethodDelete:
		h.deleteManifest(w, r, name, reference)
	default:
		writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *Handler) getManifest(w http.ResponseWriter, r *http.Request, name, reference string) {
	// Pull-through: a missing repository or manifest under a rule prefix is
	// fetched from the upstream registry.
	img, err := h.engine.GetImage(r.Context(), name, tagOrEmpty(reference), digestOrEmpty(reference))
	if err != nil {
		if ecr.IsNotFound(err) {
			if result := h.pullThrough(r, name, reference); result != nil {
				img = &ecr.Image{ImageManifest: string(result.Manifest), MediaType: result.MediaType, ImageDigest: result.Digest}
			}
		}
		if img == nil {
			writeRegistryError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
			return
		}
	}
	w.Header().Set("Content-Type", img.MediaType)
	w.Header().Set("Docker-Content-Digest", img.ImageDigest)
	w.Header().Set("Content-Length", strconv.Itoa(len(img.ImageManifest)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, img.ImageManifest)
	h.engine.TouchPulled(r.Context(), name, img.ImageDigest)
}

func (h *Handler) putManifest(w http.ResponseWriter, r *http.Request, name, reference string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodySize))
	if err != nil {
		writeRegistryError(w, http.StatusBadRequest, "MANIFEST_INVALID", "failed to read manifest")
		return
	}
	tag := ""
	if !strings.HasPrefix(reference, "sha256:") {
		tag = reference
	}
	img, err := h.engine.PutImage(r.Context(), ecr.PutImageInput{
		RepositoryName: name,
		ImageManifest:  string(body),
		ImageTag:       tag,
		ImageDigest:    digestOrEmpty(reference),
		MediaType:      r.Header.Get("Content-Type"),
	})
	if err != nil {
		writeRegistryError(w, http.StatusBadRequest, "MANIFEST_INVALID", ecr.AsError(err).Message)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("%s%s/manifests/%s", RegistryPrefix, name, img.ImageDigest))
	w.Header().Set("Docker-Content-Digest", img.ImageDigest)
	w.WriteHeader(http.StatusCreated)
}

func (h *Handler) deleteManifest(w http.ResponseWriter, r *http.Request, name, reference string) {
	_, _, err := h.engine.BatchDeleteImage(r.Context(), name, []ecr.ImageIdentifier{{ImageDigest: digestOrEmpty(reference), ImageTag: tagOrEmpty(reference)}})
	if err != nil {
		writeRegistryError(w, http.StatusNotFound, "MANIFEST_UNKNOWN", "manifest unknown")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// handleBlob serves GET/HEAD/DELETE /v2/<name>/blobs/<digest>.
func (h *Handler) handleBlob(w http.ResponseWriter, r *http.Request, name, digest string) {
	if !validDigestParam(w, digest) {
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		rc, err := h.engine.GetBlob(r.Context(), digest)
		if err != nil {
			writeRegistryError(w, http.StatusNotFound, "BLOB_UNKNOWN", "blob unknown to registry")
			return
		}
		defer rc.Close()
		size, err := h.engine.Blobs().Size(digest)
		if err != nil {
			writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Docker-Content-Digest", digest)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, rc)
	case http.MethodDelete:
		// Blobs are shared by every repository: one still referenced by an
		// image (in any repository) is never deleted from the registry API.
		referenced, err := h.engine.BlobReferenced(r.Context(), digest)
		if err != nil {
			writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		if referenced {
			writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "the blob is referenced by an image; delete the images instead")
			return
		}
		if err := h.engine.Blobs().Delete(digest); err != nil {
			writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
			return
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

// handleUploadStart serves POST /v2/<name>/blobs/uploads/ (monolithic
// uploads with the digest query parameter and cross-repo mounts).
func (h *Handler) handleUploadStart(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
		return
	}
	if _, err := h.engine.GetRepository(r.Context(), name); err != nil {
		writeRegistryError(w, http.StatusNotFound, "NAME_UNKNOWN", "repository name not known to registry")
		return
	}
	// Cross-repo mount: ?mount=<digest>&from=<repo> (authorized on both
	// repositories). A mount without a source repository falls through to a
	// normal upload session, as the OCI spec allows.
	if mount, from := r.URL.Query().Get("mount"), r.URL.Query().Get("from"); mount != "" && from != "" {
		if !validDigestParam(w, mount) {
			return
		}
		if err := h.engine.MountBlob(r.Context(), mount); err != nil {
			// Fall back to a normal upload session.
			uploadID, err := h.engine.InitiateLayerUpload(r.Context(), name)
			if err != nil {
				writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
				return
			}
			w.Header().Set("Location", uploadLocation(name, uploadID))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Docker-Content-Digest", mount)
		w.WriteHeader(http.StatusCreated)
		return
	}
	// Monolithic upload: ?digest=<digest> with the body.
	if digest := r.URL.Query().Get("digest"); digest != "" {
		if !validDigestParam(w, digest) {
			return
		}
		if err := h.engine.PutBlob(r.Context(), digest, r.Body); err != nil {
			writeRegistryError(w, http.StatusBadRequest, "DIGEST_INVALID", ecr.AsError(err).Message)
			return
		}
		w.Header().Set("Docker-Content-Digest", digest)
		w.WriteHeader(http.StatusCreated)
		return
	}
	// Chunked upload session.
	uploadID, err := h.engine.InitiateLayerUpload(r.Context(), name)
	if err != nil {
		writeRegistryError(w, http.StatusInternalServerError, "UNKNOWN", err.Error())
		return
	}
	w.Header().Set("Location", uploadLocation(name, uploadID))
	w.Header().Set("Range", "0-0")
	w.WriteHeader(http.StatusAccepted)
}

// handleUpload serves PATCH and PUT /v2/<name>/blobs/uploads/<id> (chunked
// uploads) and DELETE (cancel).
func (h *Handler) handleUpload(w http.ResponseWriter, r *http.Request, name, uploadID string) {
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		h.uploadChunk(w, r, name, uploadID)
	case http.MethodDelete:
		if err := h.engine.DeleteUpload(r.Context(), name, uploadID); err != nil {
			writeRegistryError(w, http.StatusNotFound, "BLOB_UPLOAD_UNKNOWN", "blob upload unknown to registry")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeRegistryError(w, http.StatusMethodNotAllowed, "UNSUPPORTED", "method not allowed")
	}
}

func (h *Handler) uploadChunk(w http.ResponseWriter, r *http.Request, name, uploadID string) {
	// PUT with a digest completes the upload (the body may carry the last
	// chunk); PATCH appends a chunk.
	digest := r.URL.Query().Get("digest")
	if digest != "" && !validDigestParam(w, digest) {
		return
	}
	if r.Method == http.MethodPatch || digest == "" {
		part, err := h.engine.UploadLayerPart(r.Context(), ecr.UploadLayerPartInput{
			Repository: name, UploadID: uploadID, PartNumber: 1, Data: r.Body,
		})
		if err != nil {
			writeRegistryError(w, http.StatusBadRequest, "BLOB_UPLOAD_INVALID", ecr.AsError(err).Message)
			return
		}
		w.Header().Set("Location", uploadLocation(name, uploadID))
		w.Header().Set("Range", fmt.Sprintf("%d-%d", part.RangeStart, part.RangeEnd))
		if digest == "" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	// Complete.
	finalDigest, err := h.engine.CompleteLayerUpload(r.Context(), ecr.CompleteLayerUploadInput{
		Repository: name, UploadID: uploadID, LayerDigests: []string{digest},
	})
	if err != nil {
		writeRegistryError(w, http.StatusBadRequest, "DIGEST_INVALID", ecr.AsError(err).Message)
		return
	}
	w.Header().Set("Location", fmt.Sprintf("%s%s/blobs/%s", RegistryPrefix, name, finalDigest))
	w.Header().Set("Docker-Content-Digest", finalDigest)
	w.WriteHeader(http.StatusCreated)
}

// pullThrough fetches a missing image from the upstream registry of the
// matching pull-through rule. It returns nil when there is no rule or no
// upstream configured for it.
func (h *Handler) pullThrough(r *http.Request, name, reference string) *ecr.PullThroughResult {
	rule, err := h.engine.PullThroughRuleFor(r.Context(), name)
	if err != nil || rule == nil {
		return nil
	}
	upstream := h.opts.Upstreams[rule.ECRRepositoryPrefix]
	if upstream == nil {
		return nil
	}
	// The reference travels as part of the request; the engine resolves it
	// from the repository path.
	result, err := h.engine.PullThrough(r.Context(), upstream, name+"@"+reference)
	if err != nil {
		return nil
	}
	return result
}

// validDigestParam writes DIGEST_INVALID and returns false when digest is not
// a well-formed "sha256:<hex>": digests address the blob store, so they must
// be validated before they reach it.
func validDigestParam(w http.ResponseWriter, digest string) bool {
	if blob.ValidDigest(digest) {
		return true
	}
	writeRegistryError(w, http.StatusBadRequest, "DIGEST_INVALID", "provided digest is invalid")
	return false
}

func uploadLocation(name, uploadID string) string {
	return fmt.Sprintf("%s%s/blobs/uploads/%s", RegistryPrefix, name, uploadID)
}

// tagOrEmpty returns reference when it is a tag (not a digest).
func tagOrEmpty(reference string) string {
	if strings.HasPrefix(reference, "sha256:") {
		return ""
	}
	return reference
}

// digestOrEmpty returns reference when it is a digest.
func digestOrEmpty(reference string) string {
	if strings.HasPrefix(reference, "sha256:") {
		return reference
	}
	return ""
}

