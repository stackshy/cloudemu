package dbfs

import (
	"encoding/json"
	"fmt"
	"maps"
)

// persistedFS is the exported form of the handler's state: files, directories
// and open write streams with the handle counter, so a handle is never reused.
type persistedFS struct {
	Files   map[string][]byte `json:"files"`
	Dirs    map[string]bool   `json:"dirs"`
	Blocks  map[int64][]byte  `json:"blocks"`
	BPaths  map[int64]string  `json:"blockPaths"`
	NextHnd int64             `json:"nextHandle"`
}

// ExportState captures the file system for a snapshot. Without assets every
// file and open stream keeps its path with no bytes, so it comes back empty.
func (h *Handler) ExportState(includeAssets bool) (json.RawMessage, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	files, blocks := h.files, h.blocks
	if !includeAssets {
		files, blocks = withoutBytes(files), withoutBytes(blocks)
	}

	raw, err := json.Marshal(persistedFS{Files: files, Dirs: h.dirs, Blocks: blocks, BPaths: h.bpaths, NextHnd: h.nextHnd})
	if err != nil {
		return nil, fmt.Errorf("databricks dbfs: export: %w", err)
	}

	return raw, nil
}

// ImportState replaces the file system with the exported one.
func (h *Handler) ImportState(raw json.RawMessage) error {
	var in persistedFS
	if err := json.Unmarshal(raw, &in); err != nil {
		return fmt.Errorf("databricks dbfs: import: %w", err)
	}

	fresh := New()

	h.mu.Lock()
	defer h.mu.Unlock()

	h.files, h.dirs, h.blocks, h.bpaths = fresh.files, fresh.dirs, fresh.blocks, fresh.bpaths
	h.nextHnd = in.NextHnd

	maps.Copy(h.files, in.Files)
	maps.Copy(h.dirs, in.Dirs)
	maps.Copy(h.blocks, in.Blocks)
	maps.Copy(h.bpaths, in.BPaths)

	return nil
}

// withoutBytes returns m with every value emptied.
func withoutBytes[K comparable](m map[K][]byte) map[K][]byte {
	out := make(map[K][]byte, len(m))
	for k := range m {
		out[k] = []byte{}
	}

	return out
}
