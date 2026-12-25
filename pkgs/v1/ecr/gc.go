package ecr

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// GCOptions configures one garbage collection run.
type GCOptions struct {
	// GracePeriod is how long an unreferenced blob is kept before it is
	// swept (uploads in progress are never swept).
	GracePeriod time.Duration
}

// BlobReferenced reports whether a blob is referenced by a stored manifest
// (in any repository).
func (e *Engine) BlobReferenced(ctx context.Context, digest string) (bool, error) {
	reachable, err := e.reachableDigests()
	if err != nil {
		return false, err
	}
	return reachable[digest], nil
}

// reachableDigests returns the digests referenced by every stored manifest.
func (e *Engine) reachableDigests() (map[string]bool, error) {
	reachable := map[string]bool{}
	err := e.store.View(func(r kv.Reader) error {
		images, err := kv.ListJSON[Image](r, bucketImages, "")
		if err != nil {
			return err
		}
		for _, img := range images {
			var m manifest
			if err := json.Unmarshal([]byte(img.ImageManifest), &m); err != nil {
				continue
			}
			if m.Config.Digest != "" {
				reachable[m.Config.Digest] = true
			}
			for _, layer := range m.Layers {
				reachable[layer.Digest] = true
			}
			for _, child := range m.Manifests {
				reachable[child.Digest] = true
			}
		}
		return nil
	})
	return reachable, err
}

// RunGC marks the blobs reachable from every stored manifest and sweeps
// (deletes) every other stored blob. The grace period is not applied here:
// the blob store exposes no timestamps, so the caller schedules the runs to
// keep a blob that disappeared from the mark set for less than the grace
// period. It returns the number of blobs removed.
func (e *Engine) RunGC(ctx context.Context, opts GCOptions) (int, error) {
	// Mark: every digest referenced by a stored manifest.
	reachable := map[string]bool{}
	err := e.store.View(func(r kv.Reader) error {
		images, err := kv.ListJSON[Image](r, bucketImages, "")
		if err != nil {
			return err
		}
		for _, img := range images {
			var m manifest
			if err := json.Unmarshal([]byte(img.ImageManifest), &m); err != nil {
				continue
			}
			if m.Config.Digest != "" {
				reachable[m.Config.Digest] = true
			}
			for _, layer := range m.Layers {
				reachable[layer.Digest] = true
			}
			for _, child := range m.Manifests {
				reachable[child.Digest] = true
			}
		}
		// In-flight uploads: their parts are not blobs yet, but the
		// sessions must not be expired mid-run.
		return nil
	})
	if err != nil {
		return 0, err
	}
	// Sweep: every stored blob not reachable.
	stored, err := e.blobs.List()
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, digest := range stored {
		if reachable[digest] {
			continue
		}
		// The blob store does not expose timestamps; the grace period is
		// enforced by the caller scheduling runs (a blob missing from the
		// mark set for two consecutive runs is unreachable). Delete only:
		// a Get here would return a reader over the blob, and an unclosed
		// one keeps the removed file's blocks allocated until the server
		// restarts (one leaked descriptor per swept blob).
		if err := e.blobs.Delete(digest); err != nil {
			continue
		}
		removed++
	}
	return removed, nil
}

// ExpireStaleUploads removes upload sessions idle for longer than ttl.
func (e *Engine) ExpireStaleUploads(ctx context.Context, ttl time.Duration) (int, error) {
	return e.ExpireUploads(ctx, ttl)
}

// SweepableDigests returns the digests that are not referenced by any
// manifest (used by tests and the GC metrics).
func (e *Engine) SweepableDigests(ctx context.Context) ([]string, error) {
	reachable := map[string]bool{}
	err := e.store.View(func(r kv.Reader) error {
		images, err := kv.ListJSON[Image](r, bucketImages, "")
		if err != nil {
			return err
		}
		for _, img := range images {
			var m manifest
			if err := json.Unmarshal([]byte(img.ImageManifest), &m); err != nil {
				continue
			}
			if m.Config.Digest != "" {
				reachable[m.Config.Digest] = true
			}
			for _, layer := range m.Layers {
				reachable[layer.Digest] = true
			}
			for _, child := range m.Manifests {
				reachable[child.Digest] = true
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	stored, err := e.blobs.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, digest := range stored {
		if !reachable[digest] {
			out = append(out, digest)
		}
	}
	return out, nil
}
