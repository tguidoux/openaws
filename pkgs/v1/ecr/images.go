package ecr

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// Media types of the supported manifests.
const (
	MediaTypeDockerSchema2Manifest = "application/vnd.docker.distribution.manifest.v2+json"
	MediaTypeDockerList           = "application/vnd.docker.distribution.manifest.list.v2+json"
	MediaTypeOCIManifest          = "application/vnd.oci.image.manifest.v1+json"
	MediaTypeOCIIndex             = "application/vnd.oci.image.index.v1+json"
	MediaTypeDockerConfig         = "application/vnd.docker.container.image.v1+json"
	MediaTypeOCIConfig            = "application/vnd.oci.image.config.v1+json"
)

// manifest is the parsed wire form of a pushed manifest (schema2, manifest
// list, OCI manifest or OCI index).
type manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Config        descriptor        `json:"config"`
	Layers        []descriptor      `json:"layers"`
	Manifests     []descriptor      `json:"manifests"`
	Annotations   map[string]string `json:"annotations"`
}

// descriptor is an OCI content descriptor.
type descriptor struct {
	MediaType string `json:"mediaType"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest"`
}

// PutImageInput is the PutImage request.
type PutImageInput struct {
	RepositoryName string
	ImageManifest  string
	ImageTag       string
	ImageDigest    string
	MediaType      string
	// PullThrough marks the image as fetched by the pull-through cache.
	PullThrough string
}

// PutImage stores a manifest (and its tag) in a repository.
func (e *Engine) PutImage(ctx context.Context, in PutImageInput) (*Image, error) {
	var m manifest
	if err := json.Unmarshal([]byte(in.ImageManifest), &m); err != nil {
		return nil, badRequest("The image manifest is not valid JSON: %v", err)
	}
	mediaType := in.MediaType
	if mediaType == "" {
		mediaType = m.MediaType
	}
	if !isManifestMediaType(mediaType) {
		return nil, badRequest("The media type %q is not a supported manifest type", mediaType)
	}
	digest := blob.Digest([]byte(in.ImageManifest))
	if in.ImageDigest != "" && in.ImageDigest != digest {
		return nil, badRequest("Provided image digest %q does not match the calculated digest %s", in.ImageDigest, digest)
	}
	if in.ImageTag != "" && !validTag(in.ImageTag) {
		return nil, badRequest("The image tag %q is not valid", in.ImageTag)
	}
	size := manifestSize(&m)

	var img *Image
	err := e.store.Update(func(tx kv.Tx) error {
		repo, err := getRepositoryTx(tx, in.RepositoryName, e.opts.AccountID)
		if err != nil {
			return err
		}
		// Tag immutability: an existing tag cannot be moved.
		if in.ImageTag != "" && repo.ImageTagMutability == TagImmutable {
			if existing, err := tx.Get(bucketTags, tagKey(in.RepositoryName, in.ImageTag)); err == nil {
				if string(existing) != digest {
					return conflict(CodeImageTagExists, "The image tag %q already exists in the repository with name %q and registry with id %s. Cannot create another image tag with the same name", in.ImageTag, in.RepositoryName, e.opts.AccountID)
				}
			}
		}
		now := e.now()
		img = &Image{
			RepositoryName: in.RepositoryName,
			RegistryID:     e.opts.AccountID,
			ImageDigest:    digest,
			ImageManifest:  in.ImageManifest,
			MediaType:      mediaType,
			ImageSizeBytes: size,
			ImagePushedAt:  now,
			PullThrough:    in.PullThrough,
		}
		if err := kv.PutJSON(tx, bucketImages, imageKey(in.RepositoryName, digest), img); err != nil {
			return err
		}
		if in.ImageTag != "" {
			if err := tx.Put(bucketTags, tagKey(in.RepositoryName, in.ImageTag), []byte(digest)); err != nil {
				return err
			}
			img.ImageTag = in.ImageTag
		}
		// Scan-on-push: record a completed scan with empty findings.
		if repo.ScanOnPush {
			scan := &Scan{
				RepositoryName: in.RepositoryName, ImageDigest: digest, ImageTag: in.ImageTag,
				Status: ScanComplete, StartedAt: now, CompletedAt: now, Findings: []Finding{},
			}
			if err := kv.PutJSON(tx, bucketScans, scanKey(in.RepositoryName, digest), scan); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return img, nil
}

// isManifestMediaType reports whether mediaType is a supported manifest type.
func isManifestMediaType(mediaType string) bool {
	switch mediaType {
	case MediaTypeDockerSchema2Manifest, MediaTypeDockerList, MediaTypeOCIManifest, MediaTypeOCIIndex:
		return true
	}
	return false
}

// validTag checks the Docker tag rules ([a-zA-Z0-9_][a-zA-Z0-9._-]{0,127}).
func validTag(tag string) bool {
	if tag == "" || len(tag) > 128 {
		return false
	}
	for i, c := range tag {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_', c == '.', c == '-':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// manifestSize computes the total size of an image (config + layers, or the
// sum of the child manifests for lists/indexes).
func manifestSize(m *manifest) int64 {
	var total int64
	total += m.Config.Size
	for _, l := range m.Layers {
		total += l.Size
	}
	for _, mm := range m.Manifests {
		total += mm.Size
	}
	return total
}

// GetImage returns one image by digest and/or tag.
func (e *Engine) GetImage(ctx context.Context, repo, tag, digest string) (*Image, error) {
	var img *Image
	err := e.store.View(func(r kv.Reader) error {
		var err error
		img, err = getImage(r, e.opts.AccountID, repo, tag, digest)
		return err
	})
	return img, err
}

func getImage(r kv.Reader, accountID, repo, tag, digest string) (*Image, error) {
	if _, err := getRepository(r, repo); err != nil {
		return nil, err
	}
	if digest == "" && tag != "" {
		data, err := r.Get(bucketTags, tagKey(repo, tag))
		if err == kv.ErrNotFound {
			return nil, notFound(CodeImageNotFound, "The image with image tag %q does not exist within the repository with name %q in the registry with id %s", tag, repo, accountID)
		}
		if err != nil {
			return nil, err
		}
		digest = string(data)
	}
	if digest == "" {
		return nil, badRequest("An image digest or tag is required")
	}
	var img Image
	if err := kv.GetJSON(r, bucketImages, imageKey(repo, digest), &img); err != nil {
		if err == kv.ErrNotFound {
			return nil, notFound(CodeImageNotFound, "The image with image digest %s does not exist within the repository with name %q in the registry with id %s", digest, repo, accountID)
		}
		return nil, err
	}
	if tag != "" {
		img.ImageTag = tag
	}
	return &img, nil
}

// ListImages lists the image digests and tags of a repository.
func (e *Engine) ListImages(ctx context.Context, repo string, maxResults int, nextToken string, filterTag, filterDigest string) ([]Image, string, error) {
	// Only the identity of every image is kept for sorting and paging; the
	// manifest of the images in the page is loaded afterwards.
	type ref struct {
		digest, tag string
	}
	var refs []ref
	err := e.store.View(func(r kv.Reader) error {
		if _, err := getRepository(r, repo); err != nil {
			return err
		}
		// Tag view: one entry per tag.
		if filterTag != "" || filterDigest == "" {
			entries, err := r.List(bucketTags, repo+"/")
			if err != nil {
				return err
			}
			for _, entry := range entries {
				_, tag, _ := strings.Cut(entry.Key, "/")
				if filterTag != "" && tag != filterTag {
					continue
				}
				digest := string(entry.Value)
				if filterDigest != "" && digest != filterDigest {
					continue
				}
				refs = append(refs, ref{digest: digest, tag: tag})
			}
		}
		if filterTag == "" {
			// Digest view: the keys of the image bucket are the digests, so
			// no image is decoded to list them.
			return r.Scan(bucketImages, repo+"/", func(en kv.Entry, _ func(string)) error {
				digest := strings.TrimPrefix(en.Key, repo+"/")
				if filterDigest != "" && digest != filterDigest {
					return nil
				}
				refs = append(refs, ref{digest: digest})
				return nil
			})
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].digest != refs[j].digest {
			return refs[i].digest < refs[j].digest
		}
		return refs[i].tag < refs[j].tag
	})
	page, err := paginate(len(refs), maxResults, nextToken)
	if err != nil {
		return nil, "", err
	}
	images := make([]Image, 0, page.end-page.start)
	err = e.store.View(func(r kv.Reader) error {
		for _, ref := range refs[page.start:page.end] {
			var img Image
			if err := kv.GetJSON(r, bucketImages, imageKey(repo, ref.digest), &img); err != nil {
				return err
			}
			img.ImageTag = ref.tag
			images = append(images, img)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return images, page.nextToken, nil
}

// DescribeImages returns the full image detail (manifest, size, tags) of
// each image of a repository.
func (e *Engine) DescribeImages(ctx context.Context, repo string, maxResults int, nextToken string, images []ImageIdentifier) ([]Image, string, error) {
	var out []Image
	err := e.store.View(func(r kv.Reader) error {
		if _, err := getRepository(r, repo); err != nil {
			return err
		}
		if len(images) > 0 {
			for _, id := range images {
				img, err := getImage(r, e.opts.AccountID, repo, id.ImageTag, id.ImageDigest)
				if err != nil {
					return err
				}
				img.ImageTags = e.imageTags(r, repo, img.ImageDigest)
				out = append(out, *img)
			}
			return nil
		}
		imgs, err := kv.ListJSON[Image](r, bucketImages, repo+"/")
		if err != nil {
			return err
		}
		for i := range imgs {
			imgs[i].ImageTags = e.imageTags(r, repo, imgs[i].ImageDigest)
			out = append(out, imgs[i])
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ImagePushedAt.After(out[j].ImagePushedAt) })
	page, err := paginate(len(out), maxResults, nextToken)
	if err != nil {
		return nil, "", err
	}
	return out[page.start:page.end], page.nextToken, nil
}

// imageTags returns the tags pointing at a digest.
func (e *Engine) imageTags(r kv.Reader, repo, digest string) []string {
	entries, err := r.List(bucketTags, repo+"/")
	if err != nil {
		return nil
	}
	var tags []string
	for _, entry := range entries {
		if string(entry.Value) == digest {
			_, tag, _ := strings.Cut(entry.Key, "/")
			tags = append(tags, tag)
		}
	}
	sort.Strings(tags)
	return tags
}

// ImageIdentifier identifies an image by digest and/or tag.
type ImageIdentifier struct {
	ImageDigest string `json:"imageDigest"`
	ImageTag    string `json:"imageTag"`
}

// BatchGetImage returns the manifests of the requested images.
func (e *Engine) BatchGetImage(ctx context.Context, repo string, ids []ImageIdentifier, mediaTypes []string) ([]Image, []Failure, error) {
	var images []Image
	var failures []Failure
	err := e.store.View(func(r kv.Reader) error {
		if _, err := getRepository(r, repo); err != nil {
			return err
		}
		for _, id := range ids {
			img, err := getImage(r, e.opts.AccountID, repo, id.ImageTag, id.ImageDigest)
			if err != nil {
				if IsNotFound(err) {
					failures = append(failures, Failure{
						ImageID: id, ErrorCode: CodeImageNotFound, FailureReason: err.Error(),
					})
					continue
				}
				return err
			}
			images = append(images, *img)
		}
		return nil
	})
	return images, failures, err
}

// Failure is one failed item of a batch operation.
type Failure struct {
	ImageID       ImageIdentifier `json:"imageId"`
	ErrorCode     string          `json:"errorCode"`
	FailureReason string          `json:"failureReason"`
}

// BatchDeleteImage deletes images by digest/tag and returns the deleted
// identifiers plus the failures.
func (e *Engine) BatchDeleteImage(ctx context.Context, repo string, ids []ImageIdentifier) ([]ImageIdentifier, []Failure, error) {
	var deleted []ImageIdentifier
	var failures []Failure
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := getRepositoryTx(tx, repo, e.opts.AccountID); err != nil {
			return err
		}
		for _, id := range ids {
			img, err := getImage(tx, e.opts.AccountID, repo, id.ImageTag, id.ImageDigest)
			if err != nil {
				if IsNotFound(err) {
					failures = append(failures, Failure{ImageID: id, ErrorCode: CodeImageNotFound, FailureReason: err.Error()})
					continue
				}
				return err
			}
			// Remove the tag entry when the request named a tag.
			if id.ImageTag != "" {
				if err := tx.Delete(bucketTags, tagKey(repo, id.ImageTag)); err != nil {
					return err
				}
			}
			// A digest-only delete removes every tag pointing at the image.
			if id.ImageTag == "" {
				entries, err := tx.List(bucketTags, repo+"/")
				if err != nil {
					return err
				}
				for _, entry := range entries {
					if string(entry.Value) == img.ImageDigest {
						if err := tx.Delete(bucketTags, entry.Key); err != nil {
							return err
						}
					}
				}
			}
			// Remove the image when no tag still points at it.
			if len(e.imageTags(tx, repo, img.ImageDigest)) == 0 {
				if err := tx.Delete(bucketImages, imageKey(repo, img.ImageDigest)); err != nil {
					return err
				}
				_ = tx.Delete(bucketScans, scanKey(repo, img.ImageDigest))
			}
			deleted = append(deleted, ImageIdentifier{ImageDigest: img.ImageDigest, ImageTag: id.ImageTag})
		}
		return nil
	})
	return deleted, failures, err
}

// BatchCheckLayerAvailability reports which layers are already in the blob
// store.
func (e *Engine) BatchCheckLayerAvailability(ctx context.Context, repo string, digests []string) ([]Layer, error) {
	if _, err := e.GetRepository(ctx, repo); err != nil {
		return nil, err
	}
	layers := make([]Layer, 0, len(digests))
	for _, digest := range digests {
		if err := validateDigest(digest); err != nil {
			return nil, err
		}
		size, err := e.blobs.Size(digest)
		switch {
		case err == nil:
			layers = append(layers, Layer{LayerDigest: digest, LayerSize: size, LayerAvailability: "AVAILABLE"})
		case err == blob.ErrNotFound:
			layers = append(layers, Layer{LayerDigest: digest, LayerAvailability: "UNAVAILABLE"})
		default:
			return nil, err
		}
	}
	return layers, nil
}

// Layer is one layer of a BatchCheckLayerAvailability response.
type Layer struct {
	LayerDigest      string `json:"layerDigest"`
	LayerSize        int64  `json:"layerSize"`
	LayerAvailability string `json:"layerAvailability"`
}

// GetDownloadURLForLayer returns the URL the client downloads a layer from
// (the /v2/ endpoint of this server).
func (e *Engine) GetDownloadURLForLayer(ctx context.Context, repo, digest string) (string, error) {
	if _, err := e.GetRepository(ctx, repo); err != nil {
		return "", err
	}
	if err := validateDigest(digest); err != nil {
		return "", err
	}
	if ok, err := e.blobs.Has(digest); err != nil {
		return "", err
	} else if !ok {
		return "", notFound(CodeLayerNotFound, "Layer %s does not exist in the repository with name %q", digest, repo)
	}
	return fmt.Sprintf("%s/v2/%s/blobs/%s", e.opts.NodeAddress, repo, digest), nil
}

// TouchPulled records a pull of an image (LastPulledAt).
func (e *Engine) TouchPulled(ctx context.Context, repo, digest string) {
	_ = e.store.Update(func(tx kv.Tx) error {
		var img Image
		if err := kv.GetJSON(tx, bucketImages, imageKey(repo, digest), &img); err != nil {
			return nil
		}
		img.LastPulledAt = e.now()
		return kv.PutJSON(tx, bucketImages, imageKey(repo, digest), img)
	})
}

// ---------------------------------------------------------------------------
// Image scanning (stored state, no real scanner)
// ---------------------------------------------------------------------------

// StartImageScan records a scan of an image as COMPLETE with empty findings.
func (e *Engine) StartImageScan(ctx context.Context, repo string, id ImageIdentifier) (*Scan, error) {
	var scan *Scan
	err := e.store.Update(func(tx kv.Tx) error {
		img, err := getImage(tx, e.opts.AccountID, repo, id.ImageTag, id.ImageDigest)
		if err != nil {
			return err
		}
		now := e.now()
		scan = &Scan{
			RepositoryName: repo, ImageDigest: img.ImageDigest, ImageTag: id.ImageTag,
			Status: ScanComplete, StartedAt: now, CompletedAt: now, Findings: []Finding{},
		}
		return kv.PutJSON(tx, bucketScans, scanKey(repo, img.ImageDigest), scan)
	})
	return scan, err
}

// DescribeImageScanFindings returns the stored scan state of an image.
func (e *Engine) DescribeImageScanFindings(ctx context.Context, repo string, id ImageIdentifier) (*Scan, error) {
	var scan *Scan
	err := e.store.View(func(r kv.Reader) error {
		img, err := getImage(r, e.opts.AccountID, repo, id.ImageTag, id.ImageDigest)
		if err != nil {
			return err
		}
		var s Scan
		if err := kv.GetJSON(r, bucketScans, scanKey(repo, img.ImageDigest), &s); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeScanNotFound, "The image with image digest %s in the repository with name %q has not been scanned or the scan does not exist", img.ImageDigest, repo)
			}
			return err
		}
		scan = &s
		return nil
	})
	return scan, err
}

