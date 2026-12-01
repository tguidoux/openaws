package ecr

import (
	"time"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// InitiateLayerUpload starts a blob upload session and returns its ID.
func (e *Engine) InitiateLayerUpload(ctx context.Context, repo string) (string, error) {
	if _, err := e.GetRepository(ctx, repo); err != nil {
		return "", err
	}
	upload := &Upload{ID: id.NewHexID(), Repository: repo, CreatedAt: e.now(), UpdatedAt: e.now()}
	err := e.store.Update(func(tx kv.Tx) error {
		return kv.PutJSON(tx, bucketUploads, upload.ID, upload)
	})
	if err != nil {
		return "", err
	}
	return upload.ID, nil
}

// UploadLayerPartInput is the UploadLayerPart request.
type UploadLayerPartInput struct {
	Repository string
	UploadID   string
	PartNumber int
	Data       io.Reader
}

// UploadLayerPart appends one chunk to an upload session. Chunks are stored
// on the local filesystem (the server's temp dir) and assembled on
// completion; nothing is buffered in memory.
func (e *Engine) UploadLayerPart(ctx context.Context, in UploadLayerPartInput) (*Part, error) {
	if in.PartNumber < 1 || in.PartNumber > 1000 {
		return nil, badRequest("The part number must be between 1 and 1000")
	}
	e.uploadMu.Lock()
	defer e.uploadMu.Unlock()
	var upload *Upload
	err := e.store.Update(func(tx kv.Tx) error {
		var u Upload
		if err := kv.GetJSON(tx, bucketUploads, in.UploadID, &u); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeUploadNotFound, "The upload with id %s does not exist", in.UploadID)
			}
			return err
		}
		upload = &u
		return nil
	})
	if err != nil {
		return nil, err
	}
	if upload.Repository != in.Repository {
		return nil, badRequest("The upload with id %s does not belong to the repository with name %q", in.UploadID, in.Repository)
	}
	// Stream the part to disk.
	path := e.partPath(in.UploadID, in.PartNumber)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	n, err := io.Copy(file, in.Data)
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	if e.opts.MaxUploadSizeBytes > 0 && n > e.opts.MaxUploadSizeBytes {
		_ = os.Remove(path)
		return nil, badRequest("The uploaded layer part exceeds the maximum allowed size")
	}
	// Record the part.
	var start, end int64
	err = e.store.Update(func(tx kv.Tx) error {
		var u Upload
		if err := kv.GetJSON(tx, bucketUploads, in.UploadID, &u); err != nil {
			return err
		}
		start, end = u.nextRange(in.PartNumber, n)
		u.Parts = upsertPart(u.Parts, Part{RangeStart: start, RangeEnd: end, LastModified: e.now()})
		u.UpdatedAt = e.now()
		upload = &u
		return kv.PutJSON(tx, bucketUploads, in.UploadID, &u)
	})
	if err != nil {
		return nil, err
	}
	return &Part{RangeStart: start, RangeEnd: end, LastModified: upload.UpdatedAt}, nil
}

// nextRange computes the byte range of a new part given the parts already
// uploaded.
func (u *Upload) nextRange(partNumber int, size int64) (int64, int64) {
	var end int64
	for _, p := range u.Parts {
		if p.RangeEnd > end {
			end = p.RangeEnd
		}
	}
	return end, end + size - 1
}

func upsertPart(parts []Part, p Part) []Part {
	for i, existing := range parts {
		if existing.RangeStart == p.RangeStart {
			parts[i] = p
			return parts
		}
	}
	return append(parts, p)
}

// partPath is the on-disk location of an upload part.
func (e *Engine) partPath(uploadID string, partNumber int) string {
	return filepath.Join(os.TempDir(), "openecr-uploads", uploadID, fmt.Sprintf("%05d", partNumber))
}

// CompleteLayerUploadInput is the CompleteLayerUpload request.
type CompleteLayerUploadInput struct {
	Repository string
	UploadID   string
	LayerDigests []string
}

// CompleteLayerUpload assembles the uploaded parts into the blob store,
// verifies the digest and removes the session.
func (e *Engine) CompleteLayerUpload(ctx context.Context, in CompleteLayerUploadInput) (string, error) {
	e.uploadMu.Lock()
	defer e.uploadMu.Unlock()
	var upload *Upload
	err := e.store.View(func(r kv.Reader) error {
		var u Upload
		if err := kv.GetJSON(r, bucketUploads, in.UploadID, &u); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeUploadNotFound, "The upload with id %s does not exist", in.UploadID)
			}
			return err
		}
		upload = &u
		return nil
	})
	if err != nil {
		return "", err
	}
	if upload.Repository != in.Repository {
		return "", badRequest("The upload with id %s does not belong to the repository with name %q", in.UploadID, in.Repository)
	}
	if len(upload.Parts) == 0 {
		return "", conflict(CodeEmptyUpload, "The upload with id %s is empty: no layer parts were uploaded", in.UploadID)
	}
	expected := ""
	if len(in.LayerDigests) > 0 {
		expected = in.LayerDigests[0]
		if err := validateDigest(expected); err != nil {
			return "", err
		}
	}
	// Assemble the parts in order into the blob store.
	reader := e.newPartReader(upload)
	digest, _, err := e.blobs.Put(expected, reader)
	_ = reader.close()
	if err != nil {
		return "", err
	}
	err = e.store.Update(func(tx kv.Tx) error {
		return tx.Delete(bucketUploads, in.UploadID)
	})
	if err != nil {
		return "", err
	}
	e.removeParts(upload.ID)
	return digest, nil
}

// partReader streams the upload parts in order.
type partReader struct {
	engine  *Engine
	upload  *Upload
	index   int
	current *os.File
}

func (e *Engine) newPartReader(upload *Upload) *partReader {
	parts := upload.Parts
	// Order by range start.
	for i := 1; i < len(parts); i++ {
		for j := i; j > 0 && parts[j].RangeStart < parts[j-1].RangeStart; j-- {
			parts[j], parts[j-1] = parts[j-1], parts[j]
		}
	}
	return &partReader{engine: e, upload: &Upload{ID: upload.ID, Parts: parts}}
}

func (p *partReader) Read(buf []byte) (int, error) {
	for {
		if p.current == nil {
			if p.index >= len(p.upload.Parts) {
				return 0, io.EOF
			}
			file, err := os.Open(p.engine.partPath(p.upload.ID, p.index+1))
			if err != nil {
				return 0, err
			}
			p.current = file
		}
		n, err := p.current.Read(buf)
		if n > 0 {
			return n, nil
		}
		if err == io.EOF {
			p.current.Close()
			p.current = nil
			p.index++
			continue
		}
		if err != nil {
			return 0, err
		}
	}
}

func (p *partReader) close() error {
	if p.current != nil {
		return p.current.Close()
	}
	return nil
}

// removeParts deletes the on-disk parts of an upload.
func (e *Engine) removeParts(uploadID string) {
	_ = os.RemoveAll(filepath.Dir(e.partPath(uploadID, 1)))
}

// DeleteUpload removes an upload session and its parts.
func (e *Engine) DeleteUpload(ctx context.Context, repo, uploadID string) error {
	err := e.store.Update(func(tx kv.Tx) error {
		var u Upload
		if err := kv.GetJSON(tx, bucketUploads, uploadID, &u); err != nil {
			if err == kv.ErrNotFound {
				return notFound(CodeUploadNotFound, "The upload with id %s does not exist", uploadID)
			}
			return err
		}
		if u.Repository != repo {
			return badRequest("The upload with id %s does not belong to the repository with name %q", uploadID, repo)
		}
		return tx.Delete(bucketUploads, uploadID)
	})
	if err != nil {
		return err
	}
	e.removeParts(uploadID)
	return nil
}

// ExpireUploads removes upload sessions older than ttl (and their parts).
func (e *Engine) ExpireUploads(ctx context.Context, ttl timeDuration) (int, error) {
	var expired []Upload
	err := e.store.Update(func(tx kv.Tx) error {
		uploads, err := kv.ListJSON[Upload](tx, bucketUploads, "")
		if err != nil {
			return err
		}
		cutoff := e.now().Add(-ttl)
		for _, u := range uploads {
			if u.UpdatedAt.Before(cutoff) {
				if err := tx.Delete(bucketUploads, u.ID); err != nil {
					return err
				}
				expired = append(expired, u)
			}
		}
		return nil
	})
	for _, u := range expired {
		e.removeParts(u.ID)
	}
	return len(expired), err
}

// timeDuration is a named alias to keep the import list tidy.
type timeDuration = time.Duration

// MountBlob makes an existing blob available for a repository (cross-repo
// mount): blobs are shared globally, so this is a no-op that verifies the
// blob exists.
func (e *Engine) MountBlob(ctx context.Context, digest string) error {
	if err := validateDigest(digest); err != nil {
		return err
	}
	ok, err := e.blobs.Has(digest)
	if err != nil {
		return err
	}
	if !ok {
		return notFound(CodeBlobNotFound, "The blob with digest %s does not exist", digest)
	}
	return nil
}

// PutBlob streams a monolithic blob upload (POST /v2/<name>/blobs/uploads/
// with the digest query parameter, or the Docker "single POST" flow).
func (e *Engine) PutBlob(ctx context.Context, digest string, r io.Reader) error {
	if err := validateDigest(digest); err != nil {
		return err
	}
	_, _, err := e.blobs.Put(digest, r)
	return err
}

// GetBlob returns the content of a blob.
func (e *Engine) GetBlob(ctx context.Context, digest string) (io.ReadCloser, error) {
	if err := validateDigest(digest); err != nil {
		return nil, err
	}
	rc, err := e.blobs.Get(digest)
	if err == blob.ErrNotFound {
		return nil, notFound(CodeBlobNotFound, "The blob with digest %s does not exist", digest)
	}
	return rc, err
}

// HasBlob reports whether a blob exists.
func (e *Engine) HasBlob(ctx context.Context, digest string) (bool, error) {
	if err := validateDigest(digest); err != nil {
		return false, err
	}
	return e.blobs.Has(digest)
}


// validateDigest rejects digests that are not "sha256:<64 lowercase hex>"
// before they reach the blob store.
func validateDigest(digest string) error {
	if !blob.ValidDigest(digest) {
		return badRequest("Invalid digest %q: expected sha256:<64 lowercase hex characters>", digest)
	}
	return nil
}
