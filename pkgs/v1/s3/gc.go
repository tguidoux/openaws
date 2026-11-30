package s3

import (
	"context"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// RunGC removes object bodies that no version or part references (left by
// crashes between the data write and the metadata commit). A body is only
// removed when it was already unreferenced in the previous run, so bodies
// of in-flight writes are never swept. It returns the number removed.
func (e *Engine) RunGC(ctx context.Context) (int, error) {
	stored, err := e.data.List()
	if err != nil {
		return 0, err
	}
	referenced := map[string]bool{}
	err = e.store.View(func(r kv.Reader) error {
		versions, err := kv.ListJSON[Object](r, bucketVersions, "")
		if err != nil {
			return err
		}
		for _, v := range versions {
			referenced[v.DataID] = true
		}
		parts, err := kv.ListJSON[Part](r, bucketParts, "")
		for _, p := range parts {
			referenced[p.DataID] = true
		}
		return err
	})
	if err != nil {
		return 0, err
	}
	e.gcMu.Lock()
	defer e.gcMu.Unlock()
	next := map[string]bool{}
	removed := 0
	for _, id := range stored {
		if referenced[id] {
			continue
		}
		if e.gcCandidates[id] {
			if err := e.data.Delete(id); err == nil {
				removed++
			}
			continue
		}
		next[id] = true
	}
	e.gcCandidates = next
	return removed, nil
}
