package s3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// ListObjectsInput is a ListObjects / ListObjectsV2 request.
type ListObjectsInput struct {
	Bucket    string
	Prefix    string
	Delimiter string
	// StartAfter lists keys strictly after this key (V2 StartAfter, V1
	// Marker, V2 continuation token).
	StartAfter string
	MaxKeys    int
}

// ListObjectsOutput is a page of objects and common prefixes.
type ListObjectsOutput struct {
	Objects        []Object
	CommonPrefixes []string
	IsTruncated    bool
	// NextMarker is the last key or common prefix returned (continuation).
	NextMarker string
}

// ListObjects lists the current objects of a bucket in key order, grouping
// keys that contain Delimiter after Prefix into common prefixes.
func (e *Engine) ListObjects(ctx context.Context, in *ListObjectsInput) (*ListObjectsOutput, error) {
	maxKeys := normalizeMaxKeys(in.MaxKeys)
	out := &ListObjectsOutput{}
	err := e.store.View(func(r kv.Reader) error {
		var b Bucket
		if err := getBucket(r, in.Bucket, &b); err != nil {
			return err
		}
		if maxKeys == 0 {
			return nil
		}
		// The scan stops as soon as the page is full, and skips over the
		// contents of a folder once the folder is listed, so listing a page
		// of a large bucket reads only the keys it returns.
		lastPrefix := ""
		count := 0
		err := r.Scan(bucketObjects, in.Bucket+sep+in.Prefix, func(ent kv.Entry, skip func(string)) error {
			key := strings.TrimPrefix(ent.Key, in.Bucket+sep)
			if key <= in.StartAfter {
				return nil
			}
			if cp := commonPrefix(key, in.Prefix, in.Delimiter); cp != "" {
				if cp == lastPrefix || cp <= in.StartAfter && strings.HasPrefix(in.StartAfter, cp) {
					return nil
				}
				if count == maxKeys {
					out.IsTruncated = true
					return kv.ErrStopScan
				}
				lastPrefix = cp
				out.CommonPrefixes = append(out.CommonPrefixes, cp)
				out.NextMarker = cp
				count++
				// Every key of this folder sorts right after it: jump to
				// the first key outside the folder.
				skip(in.Bucket + sep + afterPrefix(cp))
				return nil
			}
			if count == maxKeys {
				out.IsTruncated = true
				return kv.ErrStopScan
			}
			var o Object
			if err := json.Unmarshal(ent.Value, &o); err != nil {
				return fmt.Errorf("decoding %s: %w", ent.Key, err)
			}
			out.Objects = append(out.Objects, o)
			out.NextMarker = key
			count++
			return nil
		})
		if errors.Is(err, kv.ErrStopScan) {
			err = nil
		}
		return err
	})
	return out, err
}

func normalizeMaxKeys(n int) int {
	if n < 0 {
		return 0
	}
	if n == 0 || n > 1000 {
		return 1000
	}
	return n
}

// afterPrefix returns the smallest key that sorts after every key under
// prefix: the prefix with its last byte incremented.
func afterPrefix(prefix string) string {
	b := []byte(prefix)
	i := len(b) - 1
	for i >= 0 && b[i] == 0xff {
		i--
	}
	if i < 0 {
		return prefix
	}
	b[i]++
	return string(b[:i+1])
}

// commonPrefix returns the common prefix of key ("" when key is not
// grouped).
func commonPrefix(key, prefix, delimiter string) string {
	if delimiter == "" {
		return ""
	}
	rest := strings.TrimPrefix(key, prefix)
	if i := strings.Index(rest, delimiter); i >= 0 {
		return prefix + rest[:i+len(delimiter)]
	}
	return ""
}

// ListVersionsInput is a ListObjectVersions request.
type ListVersionsInput struct {
	Bucket          string
	Prefix          string
	Delimiter       string
	KeyMarker       string
	VersionIDMarker string
	MaxKeys         int
}

// ListVersionsOutput is a page of object versions and delete markers.
type ListVersionsOutput struct {
	Versions            []Object
	CommonPrefixes      []string
	IsTruncated         bool
	NextKeyMarker       string
	NextVersionIDMarker string
}

// ListObjectVersions lists every version (newest first per key) and delete
// marker of a bucket.
func (e *Engine) ListObjectVersions(ctx context.Context, in *ListVersionsInput) (*ListVersionsOutput, error) {
	maxKeys := normalizeMaxKeys(in.MaxKeys)
	out := &ListVersionsOutput{}
	err := e.store.View(func(r kv.Reader) error {
		var b Bucket
		if err := getBucket(r, in.Bucket, &b); err != nil {
			return err
		}
		if maxKeys == 0 {
			return nil
		}
		// Versions of a key are contiguous and stored newest first. The scan
		// reads only the entries of the page: it skips the entries before
		// the markers and stops once the page is full.
		lastKey, lastPrefix := "", ""
		pastMarker := in.KeyMarker == ""
		count := 0
		full := false
		err := r.Scan(bucketVersions, in.Bucket+sep+in.Prefix, func(ent kv.Entry, skip func(string)) error {
			rest := strings.TrimPrefix(ent.Key, in.Bucket+sep)
			key, _, _ := strings.Cut(rest, sep)
			if cp := commonPrefix(key, in.Prefix, in.Delimiter); cp != "" {
				if cp == lastPrefix {
					return nil
				}
				lastPrefix = cp
				// A common prefix is listed once, after the marker.
				if !pastMarker {
					if cp < in.KeyMarker {
						return nil
					}
					pastMarker = true
				}
				if count == maxKeys {
					full = true
					return kv.ErrStopScan
				}
				out.CommonPrefixes = append(out.CommonPrefixes, cp)
				out.NextKeyMarker, out.NextVersionIDMarker = cp, ""
				count++
				return nil
			}
			var o Object
			if err := json.Unmarshal(ent.Value, &o); err != nil {
				return fmt.Errorf("decoding %s: %w", ent.Key, err)
			}
			o.IsLatest = key != lastKey
			// Skip the versions up to and including the marker.
			if !pastMarker {
				if key < in.KeyMarker {
					// Every version of this key sorts before the marker.
					skip(in.Bucket + sep + in.KeyMarker + sep)
					return nil
				}
				if key > in.KeyMarker || in.VersionIDMarker == "" {
					pastMarker = true
				} else if o.VersionID == in.VersionIDMarker {
					pastMarker = true
					lastKey = key
					return nil
				}
				if !pastMarker {
					lastKey = key
					return nil
				}
			}
			if count == maxKeys {
				full = true
				return kv.ErrStopScan
			}
			lastKey = key
			out.Versions = append(out.Versions, o)
			out.NextKeyMarker, out.NextVersionIDMarker = key, o.VersionID
			count++
			return nil
		})
		if errors.Is(err, kv.ErrStopScan) {
			err = nil
		}
		if err != nil {
			return err
		}
		out.IsTruncated = full
		if !full {
			out.NextKeyMarker, out.NextVersionIDMarker = "", ""
		}
		return nil
	})
	return out, err
}

// ListUploadsInput is a ListMultipartUploads request.
type ListUploadsInput struct {
	Bucket         string
	Prefix         string
	Delimiter      string
	KeyMarker      string
	UploadIDMarker string
	MaxUploads     int
}

// ListUploadsOutput is a page of in-progress multipart uploads.
type ListUploadsOutput struct {
	Uploads            []Upload
	CommonPrefixes     []string
	IsTruncated        bool
	NextKeyMarker      string
	NextUploadIDMarker string
}

// ListMultipartUploads lists in-progress uploads in key, then initiation
// order.
func (e *Engine) ListMultipartUploads(ctx context.Context, in *ListUploadsInput) (*ListUploadsOutput, error) {
	maxUploads := normalizeMaxKeys(in.MaxUploads)
	out := &ListUploadsOutput{}
	err := e.store.View(func(r kv.Reader) error {
		var b Bucket
		if err := getBucket(r, in.Bucket, &b); err != nil {
			return err
		}
		uploads, err := kv.ListJSON[Upload](r, bucketUploads, in.Bucket+sep+in.Prefix)
		if err != nil {
			return err
		}
		sort.SliceStable(uploads, func(i, j int) bool {
			if uploads[i].Key != uploads[j].Key {
				return uploads[i].Key < uploads[j].Key
			}
			return uploads[i].Initiated.Before(uploads[j].Initiated)
		})
		lastPrefix := ""
		count := 0
		for _, u := range uploads {
			if in.KeyMarker != "" {
				if u.Key < in.KeyMarker || (u.Key == in.KeyMarker && (in.UploadIDMarker == "" || u.UploadID <= in.UploadIDMarker)) {
					continue
				}
			}
			cp := commonPrefix(u.Key, in.Prefix, in.Delimiter)
			if cp != "" && cp == lastPrefix {
				continue
			}
			if count == maxUploads {
				out.IsTruncated = true
				return nil
			}
			if cp != "" {
				lastPrefix = cp
				out.CommonPrefixes = append(out.CommonPrefixes, cp)
				out.NextKeyMarker, out.NextUploadIDMarker = cp, ""
			} else {
				out.Uploads = append(out.Uploads, u)
				out.NextKeyMarker, out.NextUploadIDMarker = u.Key, u.UploadID
			}
			count++
		}
		return nil
	})
	return out, err
}

// ListPartsOutput is a page of uploaded parts.
type ListPartsOutput struct {
	Upload               *Upload
	Parts                []Part
	IsTruncated          bool
	NextPartNumberMarker int
}

// ListParts lists the parts of an upload after partNumberMarker.
func (e *Engine) ListParts(ctx context.Context, bucket, key, uploadID string, partNumberMarker, maxParts int) (*ListPartsOutput, error) {
	maxParts = normalizeMaxKeys(maxParts)
	out := &ListPartsOutput{}
	err := e.store.View(func(r kv.Reader) error {
		u, err := readUpload(r, bucket, key, uploadID)
		if err != nil {
			return err
		}
		out.Upload = u
		parts, err := kv.ListJSON[Part](r, bucketParts, uploadID+sep)
		if err != nil {
			return err
		}
		for _, p := range parts {
			if p.PartNumber <= partNumberMarker {
				continue
			}
			if len(out.Parts) == maxParts {
				out.IsTruncated = true
				break
			}
			out.Parts = append(out.Parts, p)
			out.NextPartNumberMarker = p.PartNumber
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
