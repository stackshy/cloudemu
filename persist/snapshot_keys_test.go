package persist_test

import (
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/persist"
)

//nolint:gochecknoglobals // a test flag, read once per run.
var updateKeys = flag.Bool("update", false, "rewrite testdata/snapshot_keys.golden from the code")

const snapshotKeysGolden = "testdata/snapshot_keys.golden"

// TestGuardSnapshotKeys pins the name of every section a snapshot file
// holds, because a renamed key silently drops that data on the next restore
// of an older file. Lines are <provider>/<service> ("aws" for the global AWS
// services and OCM, "aws@<region>" for the regional ones) plus the top-level
// "kubernetes" section. A change fails until the golden is rewritten with
// go test -run TestGuardSnapshotKeys ./persist -update, so it shows in review.
func TestGuardSnapshotKeys(t *testing.T) {
	got := strings.Join(snapshotKeys(t), "\n") + "\n"

	if *updateKeys {
		if err := os.WriteFile(snapshotKeysGolden, []byte(got), 0o644); err != nil { //nolint:gosec // a tracked text file
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(snapshotKeysGolden)
	if err != nil {
		t.Fatal(err)
	}

	if got == string(want) {
		return
	}

	gotSet, wantSet := lineSet(got), lineSet(string(want))

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range wantSet {
			if !gotSet[k] && !yield(k) {
				return
			}
		}
	}) {
		t.Errorf("snapshot key %s is gone: an older snapshot loses that data on restore", k)
	}

	for _, k := range slices.Sorted(func(yield func(string) bool) {
		for k := range gotSet {
			if !wantSet[k] && !yield(k) {
				return
			}
		}
	}) {
		t.Errorf("new snapshot key %s: run go test -run TestGuardSnapshotKeys ./persist -update", k)
	}
}

// snapshotKeys derives the keys the way serve writes them: the AWS global and
// regional service maps, the OCM key serverkit adds under "aws", the Azure,
// GCP and OCI service maps, and the top-level sections of persist.Snapshot
// other than the header and the provider map.
func snapshotKeys(t *testing.T) []string {
	t.Helper()

	aws := cloudemu.NewAWS()

	var out []string

	add := func(prefix string, services map[string]snapshot.Snapshottable) {
		for k := range services {
			out = append(out, prefix+"/"+k)
		}
	}

	add("aws", aws.GlobalSnapshotServices())
	add("aws@<region>", aws.RegionalSnapshotServices())
	add("azure", cloudemu.NewAzure().SnapshotServices())
	add("gcp", cloudemu.NewGCP().SnapshotServices())
	add("oci", cloudemu.NewOCI().SnapshotServices())

	out = append(out, "aws/"+ocmSnapshotKey(t))

	st := reflect.TypeFor[persist.Snapshot]()
	for i := range st.NumField() {
		name, _, _ := strings.Cut(st.Field(i).Tag.Get("json"), ",")
		if name != "schemaVersion" && name != "meta" && name != "providers" {
			out = append(out, name)
		}
	}

	slices.Sort(out)

	return out
}

// ocmSnapshotKey reads the key serverkit stores OCM under. The constant is
// unexported, so it is parsed from the source.
func ocmSnapshotKey(t *testing.T) string {
	t.Helper()

	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "server", "serverkit", "serverkit.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}

		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}

			for i, n := range vs.Names {
				if n.Name != "ocmSnapshotKey" || i >= len(vs.Values) {
					continue
				}

				if lit, ok := vs.Values[i].(*ast.BasicLit); ok {
					if v, err := strconv.Unquote(lit.Value); err == nil {
						return v
					}
				}
			}
		}
	}

	t.Fatal("server/serverkit/serverkit.go: no string constant ocmSnapshotKey")

	return ""
}

func lineSet(text string) map[string]bool {
	out := map[string]bool{}

	for l := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if l != "" {
			out[l] = true
		}
	}

	return out
}
