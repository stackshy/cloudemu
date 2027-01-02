package cloudfunctions

import (
	"context"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// TestSnapshotRoundTripCloudFunctions proves a snapshot/restore round-trip
// preserves a function, its published version (with CodeSHA), an alias, and a
// layer version under their original identities.
func TestSnapshotRoundTripCloudFunctions(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateFunction(ctx, driver.FunctionConfig{
		Name: "fn1", Runtime: "python312", Handler: "Handle", Memory: 256, Timeout: 60,
		Code: []byte("deployment-package-bytes"), Framework: "http",
	}); err != nil {
		t.Fatalf("create function: %v", err)
	}

	ver, err := src.PublishVersion(ctx, "fn1", "v1")
	if err != nil {
		t.Fatalf("publish version: %v", err)
	}

	if _, err := src.CreateAlias(ctx, driver.AliasConfig{
		FunctionName: "fn1", Name: "prod", FunctionVersion: ver.Version,
	}); err != nil {
		t.Fatalf("create alias: %v", err)
	}

	if _, err := src.PublishLayerVersion(ctx, driver.LayerConfig{
		Name: "shared", Content: []byte("layer-bytes"), CompatibleRuntimes: []string{"python312"},
	}); err != nil {
		t.Fatalf("publish layer: %v", err)
	}

	raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	dst := newTestMock()
	if err := dst.Restore(ctx, raw); err != nil {
		t.Fatalf("restore: %v", err)
	}

	fn, err := dst.GetFunction(ctx, "fn1")
	if err != nil || fn.Runtime != "python312" || fn.Handler != "Handle" {
		t.Fatalf("restored function = %+v, err %v", fn, err)
	}

	vers, err := dst.ListVersions(ctx, "fn1")
	if err != nil {
		t.Fatalf("list versions: %v", err)
	}

	var found bool

	for _, v := range vers {
		if v.Version == "1" && v.CodeSHA256 == ver.CodeSHA256 {
			found = true
		}
	}

	if !found {
		t.Fatalf("published version 1 with sha %q not found in %+v", ver.CodeSHA256, vers)
	}

	if a, err := dst.GetAlias(ctx, "fn1", "prod"); err != nil || a.FunctionVersion != "1" {
		t.Fatalf("restored alias = %+v, err %v", a, err)
	}

	if lv, err := dst.GetLayerVersion(ctx, "shared", 1); err != nil || lv.ContentSize != int64(len("layer-bytes")) {
		t.Fatalf("restored layer version = %+v, err %v", lv, err)
	}
}

// TestSnapshotKeepsSavedCode: a snapshot without bodies keeps the code that is
// saved already.
func TestSnapshotKeepsSavedCode(t *testing.T) {
	m := newEngineMock(newFakeEngine())

	if _, err := m.CreateFunction(t.Context(), driver.FunctionConfig{
		Name: "kept", Runtime: "python312", Handler: "h", Code: []byte("zip"),
	}); err != nil {
		t.Fatal(err)
	}

	if err := snapshottest.KeepsSaved(t.Context(), m); err != nil {
		t.Error(err)
	}
}

// TestSnapshotFunctionSource checks that the deployment package survives a
// restore, except in a metadata-only snapshot, and that an update replaces it
// only when it carries code.
func TestSnapshotFunctionSource(t *testing.T) {
	ctx := context.Background()
	src := newTestMock()

	if _, err := src.CreateFunction(ctx, driver.FunctionConfig{Name: "fn1", Runtime: "python312", Code: []byte("one")}); err != nil {
		t.Fatalf("create: %v", err)
	}

	for _, step := range []struct{ code, want string }{{"", "one"}, {"two", "two"}} {
		if _, err := src.UpdateFunction(ctx, "fn1", driver.FunctionConfig{Code: []byte(step.code)}); err != nil {
			t.Fatalf("update: %v", err)
		}

		if got, err := src.FunctionSource(ctx, "fn1", ""); err != nil || string(got) != step.want {
			t.Fatalf("source after update %q = %q, %v, want %q", step.code, got, err, step.want)
		}
	}

	got, _ := src.FunctionSource(ctx, "fn1", "")
	got[0] = 'X'

	for assets, want := range map[bool]string{true: "two", false: ""} {
		raw, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: assets})
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}

		dst := newTestMock()
		if err := dst.Restore(ctx, raw); err != nil {
			t.Fatalf("restore: %v", err)
		}

		restored, err := dst.FunctionSource(ctx, "fn1", "")
		if string(restored) != want || cerrors.IsNotFound(err) != (want == "") {
			t.Errorf("assets %v: source = %q, %v, want %q", assets, restored, err, want)
		}
	}

	if _, err := src.FunctionSource(ctx, "none", ""); !cerrors.IsNotFound(err) {
		t.Errorf("source of a missing function: %v, want NotFound", err)
	}

	src.dropSource(t.Context(), "fn1")

	if _, err := src.FunctionSource(ctx, "fn1", ""); !cerrors.IsNotFound(err) {
		t.Errorf("source after a drop: %v, want NotFound", err)
	}
}
