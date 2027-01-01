package databricks

import (
	"bytes"
	"cmp"
	"context"
	"path"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.WorkspaceFiles = (*Mock)(nil)

const (
	defaultLanguage = "PYTHON"
	// workspaceRootID is the object id of "/" in every workspace. The ids of
	// the objects follow it.
	workspaceRootID = 1

	notebookHeader = "Databricks notebook source"
)

// workspaceEntry is an object of the workspace tree.
type workspaceEntry struct {
	Object  driver.WorkspaceObject
	Content memstore.Body
}

type workspaceEntrySnapshot struct {
	Object  driver.WorkspaceObject `json:"object"`
	Content *snapshot.BodyRef      `json:"content,omitempty"`
}

// ImportWorkspaceObject writes a notebook or a file.
func (m *Mock) ImportWorkspaceObject(_ context.Context, workspaceID string, in *driver.WorkspaceImport) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if in.Path == "" {
		return errPathRequired()
	}

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	if old, err := m.workspaceObject(ws, in.Path); err == nil {
		switch {
		case old.Object.Type == driver.WorkspaceDirectory:
			return errors.New(errors.InvalidArgument, "path is a directory")
		case !in.Overwrite:
			return errors.Newf(errors.AlreadyExists, "object already exists: %s", in.Path)
		}
	}

	obj := driver.WorkspaceObject{Path: in.Path, ID: m.nextWorkspaceObjectID()}
	obj.Type, obj.Language = importedAs(in)

	m.workspaceFiles.Set(ws.key(in.Path), workspaceEntry{Object: obj, Content: memstore.NewBody(in.Content)})

	return nil
}

// importedAs returns the type and language an import makes. The AUTO format
// makes a notebook of source code that starts with the notebook header, in the
// language of its extension, and a file of anything else.
func importedAs(in *driver.WorkspaceImport) (typ, language string) {
	if in.Format != driver.WorkspaceFormatAuto {
		return driver.WorkspaceNotebook, cmp.Or(in.Language, defaultLanguage)
	}

	comment, language := "# ", ""

	switch strings.ToLower(path.Ext(in.Path)) {
	case ".py":
		language = "PYTHON"
	case ".r":
		language = "R"
	case ".scala":
		comment, language = "// ", "SCALA"
	case ".sql":
		comment, language = "-- ", "SQL"
	default:
		return driver.WorkspaceFile, ""
	}

	if !bytes.HasPrefix(in.Content, []byte(comment+notebookHeader)) {
		return driver.WorkspaceFile, ""
	}

	return driver.WorkspaceNotebook, language
}

// ExportWorkspaceObject returns the content of a notebook or a file.
func (m *Mock) ExportWorkspaceObject(_ context.Context, workspaceID, p string) ([]byte, error) {
	e, err := m.readWorkspaceObject(workspaceID, p)
	if err != nil {
		return nil, err
	}

	if e.Object.Type == driver.WorkspaceDirectory {
		return nil, errors.New(errors.InvalidArgument, "cannot export a directory in this format")
	}

	return e.Content.Bytes(), nil
}

// GetWorkspaceObject describes an object.
func (m *Mock) GetWorkspaceObject(_ context.Context, workspaceID, p string) (*driver.WorkspaceObject, error) {
	e, err := m.readWorkspaceObject(workspaceID, p)
	if err != nil {
		return nil, err
	}

	return &e.Object, nil
}

// ListWorkspaceObjects lists what is directly in a directory, in path order.
func (m *Mock) ListWorkspaceObjects(_ context.Context, workspaceID, p string) ([]driver.WorkspaceObject, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	defer done()

	m.filesMu.RLock()
	defer m.filesMu.RUnlock()

	if _, err := m.workspaceObject(ws, p); err != nil {
		return nil, err
	}

	out := []driver.WorkspaceObject{}

	rangeUnder(m.workspaceFiles, ws, p, func(child string, e workspaceEntry) {
		if parentDir(child) == p {
			out = append(out, e.Object)
		}
	})

	return out, nil
}

// MakeWorkspaceDirs creates a directory with its missing parents.
func (m *Mock) MakeWorkspaceDirs(_ context.Context, workspaceID, p string) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if p == "" {
		return errPathRequired()
	}

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	if old, err := m.workspaceObject(ws, p); err == nil {
		if old.Object.Type != driver.WorkspaceDirectory {
			return errors.Newf(errors.AlreadyExists, "a non-directory object exists at: %s", p)
		}

		return nil
	}

	for ; p != rootDir && p != "."; p = parentDir(p) {
		if !m.workspaceFiles.Has(ws.key(p)) {
			dir := driver.WorkspaceObject{Path: p, Type: driver.WorkspaceDirectory, ID: m.nextWorkspaceObjectID()}
			m.workspaceFiles.Set(ws.key(p), workspaceEntry{Object: dir})
		}
	}

	return nil
}

// DeleteWorkspaceObject deletes an object, and a directory with what is in it
// when recursive.
func (m *Mock) DeleteWorkspaceObject(_ context.Context, workspaceID, p string, recursive bool) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if p == rootDir {
		return errors.New(errors.InvalidArgument, "the root directory cannot be deleted")
	}

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	old, err := m.workspaceObject(ws, p)
	if err != nil {
		return err
	}

	if old.Object.Type == driver.WorkspaceDirectory {
		under := []string{}

		rangeUnder(m.workspaceFiles, ws, p, func(child string, _ workspaceEntry) { under = append(under, child) })

		if len(under) > 0 && !recursive {
			return errors.NewReasonf(errors.FailedPrecondition, driver.ReasonDirectoryNotEmpty, "directory is not empty: %s", p)
		}

		for _, child := range under {
			m.workspaceFiles.Delete(ws.key(child))
		}
	}

	m.workspaceFiles.Delete(ws.key(p))

	return nil
}

func (m *Mock) readWorkspaceObject(workspaceID, p string) (workspaceEntry, error) {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return workspaceEntry{}, err
	}
	defer done()

	return m.workspaceObject(ws, p)
}

// workspaceObject returns the object at p.
func (m *Mock) workspaceObject(ws workspaceKey, p string) (workspaceEntry, error) {
	switch p {
	case "":
		return workspaceEntry{}, errPathRequired()
	case rootDir:
		return workspaceEntry{Object: driver.WorkspaceObject{Path: p, Type: driver.WorkspaceDirectory, ID: workspaceRootID}}, nil
	}

	e, ok := m.workspaceFiles.Get(ws.key(p))
	if !ok {
		return workspaceEntry{}, errors.Newf(errors.NotFound, "object does not exist: %s", p)
	}

	return e, nil
}

func (m *Mock) nextWorkspaceObjectID() int64 { return workspaceRootID + m.workspaceFileSeq.Add(1) }

func errPathRequired() error { return errors.New(errors.InvalidArgument, "path is required") }

func (m *Mock) snapshotWorkspaceFiles(bodies *snapshot.Bodies) map[string]workspaceEntrySnapshot {
	return saved(m.workspaceFiles, func(e workspaceEntry) workspaceEntrySnapshot {
		out := workspaceEntrySnapshot{Object: e.Object}
		if e.Object.Type != driver.WorkspaceDirectory {
			out.Content = bodies.Ref(e.Content)
		}

		return out
	})
}

func (m *Mock) restoreWorkspaceFiles(in map[string]workspaceEntrySnapshot, seg snapshot.Segment) error {
	return loadBodies(m.workspaceFiles, in, seg,
		func(s workspaceEntrySnapshot) *snapshot.BodyRef { return s.Content },
		func(s workspaceEntrySnapshot, b memstore.Body) workspaceEntry {
			return workspaceEntry{Object: s.Object, Content: b}
		})
}

// The workspace files and DBFS are trees kept flat, each object under its
// absolute path. Their root always exists and is not stored. Mock.filesMu makes
// a check of one path and a write of another one step.
const rootDir = "/"

// parentDir returns the directory p is in.
func parentDir(p string) string { return path.Dir(p) }

// rangeUnder calls fn for every object below dir at any depth, in path order.
func rangeUnder[V any](s *memstore.Store[V], ws workspaceKey, dir string, fn func(p string, v V)) {
	prefix := strings.TrimSuffix(ws.key(dir), "/") + "/"

	s.RangeFrom(prefix, 0, func(k string, v V) bool {
		if !strings.HasPrefix(k, prefix) {
			return false
		}

		fn(strings.TrimPrefix(k, ws.prefix()), v)

		return true
	})
}

// saved returns every value of s in its snapshot form.
func saved[V, S any](s *memstore.Store[V], fn func(V) S) map[string]S {
	out := make(map[string]S, s.Len())
	for k, v := range s.All() {
		out[k] = fn(v)
	}

	return out
}

// loadBodies replaces the values of s with the saved ones. ref names the body
// of a value and set builds the value with it.
func loadBodies[V, S any](
	s *memstore.Store[V], in map[string]S, seg snapshot.Segment, ref func(S) *snapshot.BodyRef, set func(S, memstore.Body) V,
) error {
	values := make(map[string]V, len(in))

	for k, v := range in {
		var body memstore.Body

		if r := ref(v); r != nil {
			var err error
			if body, _, err = seg.Body(*r); err != nil {
				return err
			}
		}

		values[k] = set(v, body)
	}

	s.Clear()

	for k, v := range values {
		s.Set(k, v)
	}

	return nil
}

// snapshotFiles puts both trees into snap.
func (m *Mock) snapshotFiles(snap *databricksSnapshot, bodies *snapshot.Bodies) {
	m.filesMu.RLock()
	defer m.filesMu.RUnlock()

	snap.WorkspaceFiles, snap.WorkspaceFileSeq = m.snapshotWorkspaceFiles(bodies), m.workspaceFileSeq.Load()
	snap.DBFS, snap.DBFSStreams = m.snapshotDBFS(bodies)
	snap.DBFSHandleSeq = m.dbfsHandleSeq.Load()
}

// restoreFiles replaces both trees with the ones in snap.
func (m *Mock) restoreFiles(snap *databricksSnapshot, seg snapshot.Segment) error {
	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	if err := m.restoreWorkspaceFiles(snap.WorkspaceFiles, seg); err != nil {
		return err
	}

	if err := m.restoreDBFS(snap.DBFS, snap.DBFSStreams, seg); err != nil {
		return err
	}

	m.workspaceFileSeq.Store(snap.WorkspaceFileSeq)
	m.dbfsHandleSeq.Store(snap.DBFSHandleSeq)

	return nil
}

// ExportFormat returns requested, or SOURCE when it is empty.
//
//cloudemu:nointercept reads no state, so there is nothing to record or fail
func (*Mock) ExportFormat(requested string) string {
	return cmp.Or(requested, "SOURCE")
}
