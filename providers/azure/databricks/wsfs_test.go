package databricks

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/databricks/driver"
)

func workspaceFileObjects() workspaceObjects {
	return workspaceObjects{
		lines: 2,
		add: func(ctx context.Context, m *Mock, ws string, n int) error {
			return m.ImportWorkspaceObject(ctx, ws, &driver.WorkspaceImport{Path: fmt.Sprintf("/n%d", n), Content: []byte{byte('a' + n)}})
		},
		read: func(ctx context.Context, m *Mock, ws string) ([]string, error) {
			objects, err := m.ListWorkspaceObjects(ctx, ws, "/")
			out := each(objects)

			for _, o := range objects {
				content, _ := m.ExportWorkspaceObject(ctx, ws, o.Path)
				out = append(out, string(content))
			}

			return out, err
		},
	}
}

func TestWorkspaceFilesPerWorkspace(t *testing.T) { checkWorkspaceObjects(t, workspaceFileObjects()) }

func TestWorkspaceFilesConcurrent(t *testing.T) { checkConcurrentObjects(t, workspaceFileObjects()) }

func TestWorkspaceFilesMetadataOnlySnapshot(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{Path: "/n", Content: []byte("x")}))

	want, err := m.GetWorkspaceObject(ctx, "", "/n")
	requireNoError(t, err)

	seg, err := snapshottest.Take(ctx, m, snapshot.Options{})
	requireNoError(t, err)

	restored := newTestMock()
	requireNoError(t, restored.Restore(ctx, seg))

	got, err := restored.GetWorkspaceObject(ctx, "", "/n")
	requireNoError(t, err)
	assertEqual(t, *want, *got)

	content, err := restored.ExportWorkspaceObject(ctx, "", "/n")
	requireNoError(t, err)
	assertEqual(t, "", string(content))
}

func TestWorkspaceImportType(t *testing.T) {
	const auto = driver.WorkspaceFormatAuto

	tests := []struct {
		name, path, format, language, content string
		wantType, wantLanguage                string
	}{
		{"source", "/a", "SOURCE", "SCALA", "", driver.WorkspaceNotebook, "SCALA"},
		{"default language", "/a", "", "", "", driver.WorkspaceNotebook, "PYTHON"},
		{"text file", "/a.txt", auto, "", "# Databricks notebook source", driver.WorkspaceFile, ""},
		{"python module", "/a.py", auto, "", "print(1)", driver.WorkspaceFile, ""},
		{"python notebook", "/a.py", auto, "", "# Databricks notebook source\nprint(1)", driver.WorkspaceNotebook, "PYTHON"},
		{"R notebook", "/a.R", auto, "", "# Databricks notebook source", driver.WorkspaceNotebook, "R"},
		{"scala notebook", "/a.scala", auto, "", "// Databricks notebook source", driver.WorkspaceNotebook, "SCALA"},
		{"sql notebook", "/a.sql", auto, "", "-- Databricks notebook source", driver.WorkspaceNotebook, "SQL"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newTestMock()
			requireNoError(t, m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{
				Path: tc.path, Format: tc.format, Language: tc.language, Content: []byte(tc.content),
			}))

			got, err := m.GetWorkspaceObject(ctx, "", tc.path)
			requireNoError(t, err)
			assertEqual(t, tc.wantType, got.Type)
			assertEqual(t, tc.wantLanguage, got.Language)
		})
	}
}

func TestWorkspaceTree(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	requireNoError(t, m.MakeWorkspaceDirs(ctx, "", "/Users/a"))
	requireNoError(t, m.MakeWorkspaceDirs(ctx, "", "/Users/a"))
	requireNoError(t, m.MakeWorkspaceDirs(ctx, "", "/Users-other"))
	requireNoError(t, m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{Path: "/Users/a/nb"}))

	names := func(dir string) string {
		objects, err := m.ListWorkspaceObjects(ctx, "", dir)
		requireNoError(t, err)

		out := []string{}
		for _, o := range objects {
			out = append(out, o.Path)
		}

		return fmt.Sprint(out)
	}

	assertEqual(t, "[/Users /Users-other]", names("/"))
	assertEqual(t, "[/Users/a]", names("/Users"))

	root, err := m.GetWorkspaceObject(ctx, "", "/")
	requireNoError(t, err)

	dir, err := m.GetWorkspaceObject(ctx, "", "/Users")
	requireNoError(t, err)

	if root.ID == dir.ID {
		t.Fatalf("the root and %s share id %d", dir.Path, dir.ID)
	}

	err = m.DeleteWorkspaceObject(ctx, "", "/Users", false)
	assertEqual(t, errors.FailedPrecondition, errors.GetCode(err))
	assertEqual(t, driver.ReasonDirectoryNotEmpty, errors.ReasonOf(err))
	requireNoError(t, m.DeleteWorkspaceObject(ctx, "", "/Users", true))
	assertEqual(t, "[/Users-other]", names("/"))
}

func TestWorkspaceFileErrors(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	requireNoError(t, m.MakeWorkspaceDirs(ctx, "", "/d"))
	requireNoError(t, m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{Path: "/n"}))

	get := func(_ any, err error) error { return err }

	for name, tc := range map[string]struct {
		err  error
		want errors.Code
	}{
		"import without a path":   {m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{}), errors.InvalidArgument},
		"import over a directory": {m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{Path: "/d", Overwrite: true}), errors.InvalidArgument},
		"import twice":            {m.ImportWorkspaceObject(ctx, "", &driver.WorkspaceImport{Path: "/n"}), errors.AlreadyExists},
		"export a directory":      {get(m.ExportWorkspaceObject(ctx, "", "/d")), errors.InvalidArgument},
		"export nothing":          {get(m.ExportWorkspaceObject(ctx, "", "/x")), errors.NotFound},
		"get nothing":             {get(m.GetWorkspaceObject(ctx, "", "/x")), errors.NotFound},
		"get without a path":      {get(m.GetWorkspaceObject(ctx, "", "")), errors.InvalidArgument},
		"get in no workspace":     {get(m.GetWorkspaceObject(ctx, "1", "/")), errors.NotFound},
		"list nothing":            {get(m.ListWorkspaceObjects(ctx, "", "/x")), errors.NotFound},
		"mkdirs without a path":   {m.MakeWorkspaceDirs(ctx, "", ""), errors.InvalidArgument},
		"mkdirs over a notebook":  {m.MakeWorkspaceDirs(ctx, "", "/n"), errors.AlreadyExists},
		"mkdirs in no workspace":  {m.MakeWorkspaceDirs(ctx, "1", "/a"), errors.NotFound},
		"delete nothing":          {m.DeleteWorkspaceObject(ctx, "", "/x", false), errors.NotFound},
		"delete in no workspace":  {m.DeleteWorkspaceObject(ctx, "1", "/n", false), errors.NotFound},
		"delete the root":         {m.DeleteWorkspaceObject(ctx, "", "/", true), errors.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) { assertEqual(t, tc.want, errors.GetCode(tc.err)) })
	}
}
