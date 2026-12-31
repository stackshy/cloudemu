package databricks

import (
	"context"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

var _ driver.DBFS = (*Mock)(nil)

// reasonNoSuchObject is the code Databricks gives a stream handle it does not
// know, with status 400.
const reasonNoSuchObject = "RESOURCE_DOES_NOT_EXIST"

// dbfsEntry is a file, or a directory without data.
type dbfsEntry struct {
	IsDir bool
	Data  memstore.Body
}

// dbfsStream is an open upload.
type dbfsStream struct {
	Path string
	Data memstore.Body
}

type dbfsEntrySnapshot struct {
	IsDir bool              `json:"isDir,omitempty"`
	Data  *snapshot.BodyRef `json:"data,omitempty"`
}

type dbfsStreamSnapshot struct {
	Path string            `json:"path"`
	Data *snapshot.BodyRef `json:"data"`
}

// openDBFS returns the workspace of a call on a path.
func (m *Mock) openDBFS(workspaceID, p string) (ws workspaceKey, done func(), err error) {
	if p == "" {
		return "", nil, errPathRequired()
	}

	return m.openWorkspace(workspaceID)
}

// MakeDBFSDirs creates a directory with its missing parents.
func (m *Mock) MakeDBFSDirs(_ context.Context, workspaceID, p string) error {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return err
	}
	defer done()

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	return m.makeDBFSDirs(ws, p)
}

// PutDBFSFile writes a file and creates its missing parents.
func (m *Mock) PutDBFSFile(_ context.Context, workspaceID, p string, data []byte, overwrite bool) error {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return err
	}
	defer done()

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	return m.writeDBFSFile(ws, p, memstore.NewBody(data), overwrite)
}

// OpenDBFSStream starts an upload in blocks.
func (m *Mock) OpenDBFSStream(_ context.Context, workspaceID, p string, overwrite bool) (int64, error) {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return 0, err
	}
	defer done()

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	if err := m.canWriteDBFSFile(ws, p, overwrite); err != nil {
		return 0, err
	}

	handle := m.dbfsHandleSeq.Add(1)
	m.dbfsStreams.Set(ws.key(streamKey(handle)), dbfsStream{Path: p})

	return handle, nil
}

// AppendDBFSStream adds a block to an open upload.
func (m *Mock) AppendDBFSStream(_ context.Context, workspaceID string, handle int64, data []byte) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	if !m.dbfsStreams.Update(ws.key(streamKey(handle)), func(s dbfsStream) dbfsStream {
		s.Data = s.Data.Append(data)

		return s
	}) {
		return errNoSuchStream()
	}

	return nil
}

// CloseDBFSStream ends an upload and writes its file. Opening the stream
// checked overwrite, so a file made since then is replaced.
func (m *Mock) CloseDBFSStream(_ context.Context, workspaceID string, handle int64) error {
	ws, done, err := m.openWorkspace(workspaceID)
	if err != nil {
		return err
	}
	defer done()

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	var stream dbfsStream

	if !m.dbfsStreams.UpdateOrDelete(ws.key(streamKey(handle)), func(s dbfsStream) (dbfsStream, bool) {
		stream = s

		return s, false
	}) {
		return errNoSuchStream()
	}

	return m.writeDBFSFile(ws, stream.Path, stream.Data, true)
}

// DeleteDBFS deletes a file, and a directory with what is in it when recursive.
func (m *Mock) DeleteDBFS(_ context.Context, workspaceID, p string, recursive bool) error {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return err
	}
	defer done()

	m.filesMu.Lock()
	defer m.filesMu.Unlock()

	if _, ok := m.dbfsEntry(ws, p); !ok {
		return errNoSuchPath(p)
	}

	under := []string{}

	rangeUnder(m.dbfs, ws, p, func(child string, _ dbfsEntry) { under = append(under, child) })

	if len(under) > 0 && !recursive {
		return errors.Newf(errors.InvalidArgument, "directory not empty: %s", p)
	}

	for _, child := range under {
		m.dbfs.Delete(ws.key(child))
	}

	m.dbfs.Delete(ws.key(p))

	return nil
}

// GetDBFSStatus describes a file or a directory.
func (m *Mock) GetDBFSStatus(_ context.Context, workspaceID, p string) (*driver.DBFSEntry, error) {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return nil, err
	}
	defer done()

	e, ok := m.dbfsEntry(ws, p)
	if !ok {
		return nil, errNoSuchPath(p)
	}

	return e.describe(p), nil
}

// ListDBFS lists what is directly in a directory, in path order, or the one
// file at p.
func (m *Mock) ListDBFS(_ context.Context, workspaceID, p string) ([]driver.DBFSEntry, error) {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return nil, err
	}
	defer done()

	m.filesMu.RLock()
	defer m.filesMu.RUnlock()

	e, ok := m.dbfsEntry(ws, p)

	switch {
	case !ok:
		return nil, errNoSuchPath(p)
	case !e.IsDir:
		return []driver.DBFSEntry{*e.describe(p)}, nil
	}

	out := []driver.DBFSEntry{}

	rangeUnder(m.dbfs, ws, p, func(child string, c dbfsEntry) {
		if parentDir(child) == p {
			out = append(out, *c.describe(child))
		}
	})

	return out, nil
}

// ReadDBFSFile returns up to length bytes from offset, or the rest of the file
// for a length of 0.
func (m *Mock) ReadDBFSFile(_ context.Context, workspaceID, p string, offset, length int64) ([]byte, error) {
	ws, done, err := m.openDBFS(workspaceID, p)
	if err != nil {
		return nil, err
	}
	defer done()

	e, ok := m.dbfsEntry(ws, p)

	switch {
	case !ok:
		return nil, errors.Newf(errors.NotFound, "no such file: %s", p)
	case e.IsDir:
		return nil, errors.Newf(errors.InvalidArgument, "cannot read a directory: %s", p)
	case offset < 0 || length < 0:
		return nil, errors.New(errors.InvalidArgument, "offset and length must not be negative")
	case offset >= e.Data.Len():
		return nil, nil
	}

	data := e.Data.Bytes()[offset:]
	if length > 0 && length < int64(len(data)) {
		data = data[:length]
	}

	return data, nil
}

func (e dbfsEntry) describe(p string) *driver.DBFSEntry {
	return &driver.DBFSEntry{Path: p, IsDir: e.IsDir, Size: e.Data.Len()}
}

func (m *Mock) dbfsEntry(ws workspaceKey, p string) (dbfsEntry, bool) {
	if p == rootDir {
		return dbfsEntry{IsDir: true}, true
	}

	return m.dbfs.Get(ws.key(p))
}

// canWriteDBFSFile checks that a file may be written at p.
func (m *Mock) canWriteDBFSFile(ws workspaceKey, p string, overwrite bool) error {
	e, ok := m.dbfsEntry(ws, p)

	switch {
	case ok && e.IsDir:
		return errors.Newf(errors.InvalidArgument, "path is a directory: %s", p)
	case ok && !overwrite:
		return errors.Newf(errors.AlreadyExists, "file already exists: %s", p)
	}

	return nil
}

// writeDBFSFile writes a file with its missing parents. The caller holds
// filesMu.
func (m *Mock) writeDBFSFile(ws workspaceKey, p string, data memstore.Body, overwrite bool) error {
	if err := m.canWriteDBFSFile(ws, p, overwrite); err != nil {
		return err
	}

	if err := m.makeDBFSDirs(ws, parentDir(p)); err != nil {
		return err
	}

	m.dbfs.Set(ws.key(p), dbfsEntry{Data: data})

	return nil
}

// makeDBFSDirs creates a directory with its missing parents, or nothing when a
// file is in the way. The caller holds filesMu.
func (m *Mock) makeDBFSDirs(ws workspaceKey, dir string) error {
	var missing []string

	for p := dir; p != rootDir && p != "."; p = parentDir(p) {
		e, ok := m.dbfs.Get(ws.key(p))
		if !ok {
			missing = append(missing, p)

			continue
		}

		if !e.IsDir {
			return errors.Newf(errors.InvalidArgument, "path already exists as a file: %s", p)
		}
	}

	for _, p := range missing {
		m.dbfs.Set(ws.key(p), dbfsEntry{IsDir: true})
	}

	return nil
}

func streamKey(handle int64) string { return strconv.FormatInt(handle, 10) }

func errNoSuchStream() error {
	return errors.NewReason(errors.InvalidArgument, reasonNoSuchObject, "unknown stream handle")
}

func errNoSuchPath(p string) error {
	return errors.Newf(errors.NotFound, "no such file or directory: %s", p)
}

func (m *Mock) snapshotDBFS(
	bodies *snapshot.Bodies,
) (files map[string]dbfsEntrySnapshot, streams map[string]dbfsStreamSnapshot) {
	files = saved(m.dbfs, func(e dbfsEntry) dbfsEntrySnapshot {
		if e.IsDir {
			return dbfsEntrySnapshot{IsDir: true}
		}

		return dbfsEntrySnapshot{Data: bodies.Ref(e.Data)}
	})

	streams = saved(m.dbfsStreams, func(s dbfsStream) dbfsStreamSnapshot {
		return dbfsStreamSnapshot{Path: s.Path, Data: bodies.Ref(s.Data)}
	})

	return files, streams
}

func (m *Mock) restoreDBFS(files map[string]dbfsEntrySnapshot, streams map[string]dbfsStreamSnapshot, seg snapshot.Segment) error {
	err := loadBodies(m.dbfs, files, seg,
		func(s dbfsEntrySnapshot) *snapshot.BodyRef { return s.Data },
		func(s dbfsEntrySnapshot, b memstore.Body) dbfsEntry { return dbfsEntry{IsDir: s.IsDir, Data: b} })
	if err != nil {
		return err
	}

	return loadBodies(m.dbfsStreams, streams, seg,
		func(s dbfsStreamSnapshot) *snapshot.BodyRef { return s.Data },
		func(s dbfsStreamSnapshot, b memstore.Body) dbfsStream { return dbfsStream{Path: s.Path, Data: b} })
}
