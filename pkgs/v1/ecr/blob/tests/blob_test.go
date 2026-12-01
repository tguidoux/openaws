package tests

import (
	"os"
	"path/filepath"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
)

// runConformance verifies the Store contract for newBlob.
func runConformance(t *testing.T, newBlob func(t *testing.T) blob.Store) {
	t.Helper()

	t.Run("PutGetHasSize", func(t *testing.T) {
		s := newBlob(t)
		data := []byte("layer content")
		digest, size, err := s.Put("", bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, blob.Digest(data), digest)
		assert.Equal(t, int64(len(data)), size)

		ok, err := s.Has(digest)
		require.NoError(t, err)
		assert.True(t, ok)

		got, err := s.Get(digest)
		require.NoError(t, err)
		defer got.Close()
		content, err := io.ReadAll(got)
		require.NoError(t, err)
		assert.Equal(t, data, content)

		sz, err := s.Size(digest)
		require.NoError(t, err)
		assert.Equal(t, int64(len(data)), sz)
	})

	t.Run("PutVerifiesExpectedDigest", func(t *testing.T) {
		s := newBlob(t)
		_, _, err := s.Put("sha256:"+strings.Repeat("0", 64), bytes.NewReader([]byte("nope")))
		require.Error(t, err)
		ok, err := s.Has("sha256:" + strings.Repeat("0", 64))
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("PutIsIdempotent", func(t *testing.T) {
		s := newBlob(t)
		data := []byte("same content")
		d1, _, err := s.Put("", bytes.NewReader(data))
		require.NoError(t, err)
		d2, _, err := s.Put(d1, bytes.NewReader(data))
		require.NoError(t, err)
		assert.Equal(t, d1, d2)
	})

	t.Run("GetMissing", func(t *testing.T) {
		s := newBlob(t)
		_, err := s.Get("sha256:" + strings.Repeat("a", 64))
		assert.ErrorIs(t, err, blob.ErrNotFound)
		_, err = s.Size("sha256:" + strings.Repeat("a", 64))
		assert.ErrorIs(t, err, blob.ErrNotFound)
	})

	t.Run("DeleteAndList", func(t *testing.T) {
		s := newBlob(t)
		d1, _, err := s.Put("", bytes.NewReader([]byte("one")))
		require.NoError(t, err)
		d2, _, err := s.Put("", bytes.NewReader([]byte("two")))
		require.NoError(t, err)

		list, err := s.List()
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{d1, d2}, list)

		require.NoError(t, s.Delete(d1))
		ok, err := s.Has(d1)
		require.NoError(t, err)
		assert.False(t, ok)
		require.NoError(t, s.Delete(d1)) // deleting a missing blob is not an error

		list, err = s.List()
		require.NoError(t, err)
		assert.Equal(t, []string{d2}, list)
	})
}

func TestMemoryConformance(t *testing.T) {
	runConformance(t, func(t *testing.T) blob.Store { return blob.NewMemory() })
}

func TestFilesystemConformance(t *testing.T) {
	runConformance(t, func(t *testing.T) blob.Store {
		s, err := blob.NewFilesystem(t.TempDir())
		require.NoError(t, err)
		return s
	})
}

func TestValidDigest(t *testing.T) {
	assert.True(t, blob.ValidDigest("sha256:"+strings.Repeat("ab", 32)))
	assert.False(t, blob.ValidDigest("sha256:short"))
	assert.False(t, blob.ValidDigest("md5:"+strings.Repeat("ab", 32)))
	assert.False(t, blob.ValidDigest("sha256:"+strings.Repeat("xy", 32)))
	assert.False(t, blob.ValidDigest("sha256:"+strings.Repeat("AB", 32)))
	assert.False(t, blob.ValidDigest("sha256:../../../etc/passwd"))
	assert.False(t, blob.ValidDigest(""))
}

var traversalDigests = []string{
	"sha256:../../../outside",
	"sha256:../outside",
	"sha256:..",
	"sha256:a",
	"../../outside",
	"sha256:" + strings.Repeat("a", 60) + "/../",
}

func TestStoresRejectInvalidDigests(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "a", "b", "c", "blobs")
	outside := filepath.Join(parent, "outside")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))

	fs, err := blob.NewFilesystem(root)
	require.NoError(t, err)
	stores := map[string]blob.Store{"memory": blob.NewMemory(), "filesystem": fs}
	for name, s := range stores {
		for _, digest := range traversalDigests {
			t.Run(name+"/"+digest, func(t *testing.T) {
				_, err := s.Get(digest)
				assert.ErrorIs(t, err, blob.ErrInvalidDigest)
				_, err = s.Has(digest)
				assert.ErrorIs(t, err, blob.ErrInvalidDigest)
				_, err = s.Size(digest)
				assert.ErrorIs(t, err, blob.ErrInvalidDigest)
				assert.ErrorIs(t, s.Delete(digest), blob.ErrInvalidDigest)
				_, _, err = s.Put(digest, strings.NewReader("x"))
				assert.ErrorIs(t, err, blob.ErrInvalidDigest)
			})
		}
	}
	data, err := os.ReadFile(outside)
	require.NoError(t, err, "a file outside the blob root must never be removed")
	assert.Equal(t, "secret", string(data))
}
