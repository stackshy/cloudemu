package lambda

import (
	"archive/zip"
	"bytes"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

func zipOf(t *testing.T, name string) []byte {
	t.Helper()

	var buf bytes.Buffer

	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	requireNoError(t, err)

	_, err = w.Write([]byte("body of " + name))
	requireNoError(t, err)
	requireNoError(t, zw.Close())

	return buf.Bytes()
}

// filesOf lists the files of a zip, sorted.
func filesOf(t *testing.T, data []byte) string {
	t.Helper()

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	requireNoError(t, err)

	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}

	slices.Sort(names)

	return strings.Join(names, " ")
}

func publishLayer(t *testing.T, m *Mock, name, file string) *driver.LayerVersion {
	t.Helper()

	lv, err := m.PublishLayerVersion(context.Background(), driver.LayerConfig{Name: name, Content: zipOf(t, file)})
	requireNoError(t, err)

	return lv
}

// TestFunctionLayers follows the layers of one function: the engine always runs
// the function's zip with the files of the current layers, and the function
// always reports the hash and size of its own zip.
func TestFunctionLayers(t *testing.T) {
	ctx := context.Background()
	eng := newFakeEngine()
	m := newEngineMock(eng)

	one := publishLayer(t, m, "one", "python/one.py")
	two := publishLayer(t, m, "two", "python/two.py")

	cfg := engineFuncConfig()
	cfg.Code = zipOf(t, "main.py")
	cfg.Layers = []string{one.ARN}

	check := func(step string, info *driver.FunctionInfo, err error, code []byte, files string, layers ...*driver.LayerVersion) {
		t.Helper()
		requireNoError(t, err)

		if info.CodeSHA256 != codeHash(code) || info.CodeSize != int64(len(code)) {
			t.Errorf("%s: CodeSha256 %s, CodeSize %d are not those of the function's zip", step, info.CodeSHA256, info.CodeSize)
		}

		if got := filesOf(t, eng.deployed["real-fn"]); got != files {
			t.Errorf("%s: the engine runs %q, want %q", step, got, files)
		}

		var want []driver.FunctionLayer
		for _, l := range layers {
			want = append(want, driver.FunctionLayer{ARN: l.ARN, CodeSize: l.ContentSize})
		}

		aws, err := m.GetFunctionAWSConfig(ctx, "real-fn")
		requireNoError(t, err)

		if !slices.Equal(aws.Layers, want) {
			t.Errorf("%s: layers %+v, want %+v", step, aws.Layers, want)
		}
	}

	info, err := m.CreateFunction(ctx, cfg)
	check("create", info, err, cfg.Code, "main.py one.py", one)

	requireNoError(t, m.SetFunctionAWSConfig(ctx, "real-fn", driver.AWSFunctionConfig{}, true))

	info, err = m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Layers: []string{two.ARN, one.ARN}})
	check("other layers", info, err, cfg.Code, "main.py one.py two.py", two, one)

	info, err = m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Timeout: 9})
	check("other setting", info, err, cfg.Code, "main.py one.py two.py", two, one)

	// A function keeps a layer whose version is deleted.
	requireNoError(t, m.DeleteLayerVersion(ctx, "two", two.Version))

	code := zipOf(t, "new.py")
	info, err = m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Code: code})
	check("new code", info, err, code, "new.py one.py two.py", two, one)

	info, err = m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Layers: []string{}})
	check("no layers", info, err, code, "new.py")

	for _, arn := range []string{two.ARN, "not-an-arn"} {
		_, err := m.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Layers: []string{arn}})
		if !cerrors.IsInvalidArgument(err) {
			t.Errorf("update with layer %s = %v, want InvalidArgument", arn, err)
		}

		bad := engineFuncConfig()
		bad.Name, bad.Layers = "bad-fn", []string{arn}

		if _, err := m.CreateFunction(ctx, bad); !cerrors.IsInvalidArgument(err) {
			t.Errorf("create with layer %s = %v, want InvalidArgument", arn, err)
		}
	}

	if _, err := m.GetFunction(ctx, "bad-fn"); !cerrors.IsNotFound(err) {
		t.Errorf("GetFunction after a rejected create = %v, want NotFound", err)
	}
}

// TestLayerUnreadableZip: a function whose zip cannot be merged with a layer
// is not created.
func TestLayerUnreadableZip(t *testing.T) {
	ctx := context.Background()
	m := newEngineMock(newFakeEngine())

	cfg := engineFuncConfig()
	cfg.Layers = []string{publishLayer(t, m, "one", "python/one.py").ARN}

	if _, err := m.CreateFunction(ctx, cfg); !cerrors.IsInvalidArgument(err) {
		t.Fatalf("CreateFunction = %v, want InvalidArgument", err)
	}
}

// TestLayerBytesSnapshot: a snapshot with bodies carries the zips of layers and
// functions, so a restored function can still change layers or code; one
// without them restores the versions with their size and no bytes.
func TestLayerBytesSnapshot(t *testing.T) {
	ctx := context.Background()
	src := newEngineMock(newFakeEngine())

	content := zipOf(t, "python/one.py")
	sent := slices.Clone(content)

	lv, err := src.PublishLayerVersion(ctx, driver.LayerConfig{Name: "one", Content: sent})
	requireNoError(t, err)
	assertEqual(t, codeHash(content), lv.ContentSHA256)

	sent[0] = 'X' // the provider keeps its own copy

	kept := publishLayer(t, src, "kept", "python/kept.py")

	cfg := engineFuncConfig()
	cfg.Code = zipOf(t, "main.py")
	cfg.Layers = []string{kept.ARN}

	_, err = src.CreateFunction(ctx, cfg)
	requireNoError(t, err)
	requireNoError(t, src.DeleteLayerVersion(ctx, "kept", kept.Version))

	restored := func(o snapshot.Options) (*Mock, *fakeEngine) {
		seg, err := snapshottest.Take(ctx, src, o)
		requireNoError(t, err)

		eng := newFakeEngine()
		dst := newEngineMock(eng)
		requireNoError(t, dst.Restore(ctx, seg))

		got, err := dst.GetLayerVersion(ctx, "one", lv.Version)
		requireNoError(t, err)
		assertEqual(t, int64(len(content)), got.ContentSize)

		return dst, eng
	}

	requireNoError(t, snapshottest.KeepsSaved(ctx, src))

	full, eng := restored(snapshot.Options{IncludeBodies: true})

	got, err := full.GetLayerVersionContent(ctx, "one", lv.Version)
	requireNoError(t, err)

	if !bytes.Equal(got, content) {
		t.Fatalf("restored content is %d bytes that differ from the %d published", len(got), len(content))
	}

	got[0] = 'Y' // callers get a copy

	if again, _ := full.GetLayerVersionContent(ctx, "one", lv.Version); !bytes.Equal(again, content) {
		t.Fatal("a caller's write reached the stored content")
	}

	// New code keeps the deleted layer; new layers keep the code.
	_, err = full.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Code: zipOf(t, "new.py")})
	requireNoError(t, err)
	assertEqual(t, "kept.py new.py", filesOf(t, eng.deployed["real-fn"]))

	_, err = full.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Layers: []string{lv.ARN}})
	requireNoError(t, err)
	assertEqual(t, "new.py one.py", filesOf(t, eng.deployed["real-fn"]))

	bare, eng := restored(snapshot.Options{})

	got, err = bare.GetLayerVersionContent(ctx, "one", lv.Version)
	requireNoError(t, err)
	assertEqual(t, 0, len(got))

	// Without its code a function cannot be deployed again; its layers change.
	_, err = bare.UpdateFunction(ctx, "real-fn", driver.FunctionConfig{Layers: []string{lv.ARN}})
	requireNoError(t, err)
	assertEqual(t, 0, len(eng.deployed))

	aws, err := bare.GetFunctionAWSConfig(ctx, "real-fn")
	requireNoError(t, err)

	if len(aws.Layers) != 1 || aws.Layers[0].CodeSize != int64(len(content)) {
		t.Fatalf("layers = %+v, want one of %d bytes", aws.Layers, len(content))
	}

	requireNoError(t, full.DeleteLayerVersion(ctx, "one", lv.Version))

	if _, err := full.GetLayerVersionContent(ctx, "one", lv.Version); !cerrors.IsNotFound(err) {
		t.Fatalf("content after delete = %v, want NotFound", err)
	}
}

// TestLayerConcurrentUse changes code and layers of one function while layer
// versions come and go and snapshots are taken. It is for -race.
func TestLayerConcurrentUse(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	cfg := engineFuncConfig()
	cfg.Layers = []string{publishLayer(t, m, "one", "python/one.py").ARN}

	_, err := m.CreateFunction(ctx, cfg)
	requireNoError(t, err)

	content := zipOf(t, "python/two.py")

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			for range 20 {
				lv, err := m.PublishLayerVersion(ctx, driver.LayerConfig{Name: "two", Content: content})
				if err != nil {
					t.Errorf("publish: %v", err)

					return
				}

				for _, upd := range []driver.FunctionConfig{{Layers: []string{lv.ARN}}, {Code: content}} {
					// Refused only while another update has the function reserved.
					if _, err := m.UpdateFunction(ctx, "real-fn", upd); err != nil && !cerrors.IsAlreadyExists(err) {
						t.Errorf("update: %v", err)
					}
				}

				if _, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true}); err != nil {
					t.Errorf("snapshot: %v", err)
				}

				if err := m.DeleteLayerVersion(ctx, "two", lv.Version); err != nil {
					t.Errorf("delete: %v", err)
				}
			}
		})
	}

	wg.Wait()
}
