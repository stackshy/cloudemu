package databricks

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func dbfsObjects() workspaceObjects {
	return workspaceObjects{
		lines: 2,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			return m.PutDBFSFile(ctx, ws, fmt.Sprintf("/d/f%d", n), []byte{byte('a' + n)}, false)
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			if _, err := m.ListDBFS(ctx, ws, "/"); err != nil {
				return nil, err
			}

			entries, _ := m.ListDBFS(ctx, ws, "/d")
			out := each(entries)

			for _, e := range entries {
				data, _ := m.ReadDBFSFile(ctx, ws, e.Path, 0, 0)
				out = append(out, string(data))
			}

			return out, nil
		},
	}
}

func TestDBFSPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, dbfsObjects()) }

func TestDBFSConcurrent(t *testing.T) { checkConcurrentObjects(t, dbfsObjects()) }

// TestDBFSStreamSurvivesRestore restores a snapshot taken in the middle of an
// upload, with and without the bytes.
func TestDBFSStreamSurvivesRestore(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		bodies     bool
		file, want string
	}{{true, "body", "part1-part2"}, {false, "", "part2"}} {
		t.Run(fmt.Sprintf("bodies %t", tc.bodies), func(t *testing.T) {
			src := newTestMock()
			ws := newWorkspace(t, src, "ws-one").WorkspaceID
			requireNoError(t, src.PutDBFSFile(ctx, ws, "/d/f", []byte("body"), false))

			handle, err := src.OpenDBFSStream(ctx, ws, "/d/stream", false)
			requireNoError(t, err)
			requireNoError(t, src.AppendDBFSStream(ctx, ws, handle, []byte("part1-")))

			seg, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: tc.bodies})
			requireNoError(t, err)

			m := newTestMock()
			requireNoError(t, m.Restore(ctx, seg))

			// Another workspace cannot write to the stream.
			assertEqual(t, errors.InvalidArgument, errors.GetCode(m.AppendDBFSStream(ctx, "", handle, []byte("x"))))
			requireNoError(t, m.AppendDBFSStream(ctx, ws, handle, []byte("part2")))
			requireNoError(t, m.CloseDBFSStream(ctx, ws, handle))

			for p, want := range map[string]string{"/d/f": tc.file, "/d/stream": tc.want} {
				got, err := m.ReadDBFSFile(ctx, ws, p, 0, 0)
				requireNoError(t, err)
				assertEqual(t, want, string(got))
			}

			next, err := m.OpenDBFSStream(ctx, ws, "/d/next", false)
			requireNoError(t, err)

			if next == handle {
				t.Fatalf("a stream after the restore reused handle %d", next)
			}
		})
	}
}

// TestDBFSMetadataOnlySnapshot restores a snapshot without bytes: the files and
// directories are there, the files empty.
func TestDBFSMetadataOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.PutDBFSFile(ctx, "", "/d/f", []byte("body"), false))

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	dir, err := restored.GetDBFSStatus(ctx, "", "/d")
	requireNoError(t, err)
	assertEqual(t, driver.DBFSEntry{Path: "/d", IsDir: true}, *dir)

	file, err := restored.GetDBFSStatus(ctx, "", "/d/f")
	requireNoError(t, err)
	assertEqual(t, driver.DBFSEntry{Path: "/d/f"}, *file)

	data, err := restored.ReadDBFSFile(ctx, "", "/d/f", 0, 0)
	requireNoError(t, err)
	assertEqual(t, "", string(data))
}

func TestDBFSRead(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.PutDBFSFile(ctx, "", "/f", []byte("0123456789"), false))

	for _, tc := range []struct {
		offset, length int64
		want           string
	}{
		{0, 0, "0123456789"},
		{3, 0, "3456789"},
		{3, 4, "3456"},
		{8, 4, "89"},
		{1, math.MaxInt64, "123456789"},
		{10, 1, ""},
		{99, 0, ""},
	} {
		got, err := m.ReadDBFSFile(ctx, "", "/f", tc.offset, tc.length)
		requireNoError(t, err)
		assertEqual(t, tc.want, string(got))
	}
}

func TestDBFSTree(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	requireNoError(t, m.PutDBFSFile(ctx, "", "/a/b/f", []byte("x"), false))
	requireNoError(t, m.MakeDBFSDirs(ctx, "", "/a-other"))

	list := func(p string) string {
		entries, err := m.ListDBFS(ctx, "", p)
		requireNoError(t, err)

		return fmt.Sprint(entries)
	}

	assertEqual(t, "[{/a true 0} {/a-other true 0}]", list("/"))
	assertEqual(t, "[{/a/b true 0}]", list("/a"))
	assertEqual(t, "[{/a/b/f false 1}]", list("/a/b/f"))

	assertEqual(t, errors.InvalidArgument, errors.GetCode(m.DeleteDBFS(ctx, "", "/a", false)))
	requireNoError(t, m.DeleteDBFS(ctx, "", "/a", true))
	assertEqual(t, "[{/a-other true 0}]", list("/"))
	requireNoError(t, m.DeleteDBFS(ctx, "", "/", true))
	assertEqual(t, "[]", list("/"))
}

func TestDBFSErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.PutDBFSFile(ctx, "", "/d/f", []byte("x"), false))

	get := func(_ any, err error) error { return err }

	for name, tc := range map[string]struct {
		err  error
		want errors.Code
	}{
		"put without a path":        {m.PutDBFSFile(ctx, "", "", nil, false), errors.InvalidArgument},
		"put twice":                 {m.PutDBFSFile(ctx, "", "/d/f", nil, false), errors.AlreadyExists},
		"put over a directory":      {m.PutDBFSFile(ctx, "", "/d", nil, true), errors.InvalidArgument},
		"put below a file":          {m.PutDBFSFile(ctx, "", "/d/f/g", nil, true), errors.InvalidArgument},
		"mkdirs over a file":        {m.MakeDBFSDirs(ctx, "", "/d/f"), errors.InvalidArgument},
		"mkdirs in no workspace":    {m.MakeDBFSDirs(ctx, "1", "/d"), errors.NotFound},
		"open over a file":          {get(m.OpenDBFSStream(ctx, "", "/d/f", false)), errors.AlreadyExists},
		"open in no workspace":      {get(m.OpenDBFSStream(ctx, "1", "/d/f", false)), errors.NotFound},
		"append to an unknown one":  {m.AppendDBFSStream(ctx, "", 9, nil), errors.InvalidArgument},
		"close an unknown stream":   {m.CloseDBFSStream(ctx, "", 9), errors.InvalidArgument},
		"delete nothing":            {m.DeleteDBFS(ctx, "", "/x", true), errors.NotFound},
		"status of nothing":         {get(m.GetDBFSStatus(ctx, "", "/x")), errors.NotFound},
		"list nothing":              {get(m.ListDBFS(ctx, "", "/x")), errors.NotFound},
		"read nothing":              {get(m.ReadDBFSFile(ctx, "", "/x", 0, 0)), errors.NotFound},
		"read a directory":          {get(m.ReadDBFSFile(ctx, "", "/d", 0, 0)), errors.InvalidArgument},
		"read from before the file": {get(m.ReadDBFSFile(ctx, "", "/d/f", -1, 0)), errors.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) { assertEqual(t, tc.want, errors.GetCode(tc.err)) })
	}

	got, err := m.GetDBFSStatus(ctx, "", "/d/f")
	requireNoError(t, err)
	assertEqual(t, driver.DBFSEntry{Path: "/d/f", Size: 1}, *got)
}
