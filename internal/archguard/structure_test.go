package archguard

import (
	"io/fs"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// clouds are the per-cloud trees under providers/ and server/.
func clouds() []string { return []string{"aws", "azure", "gcp", "oci", "openshift"} }

// topLevelDirs is the contract's list of top-level directories (contract 2.6).
func topLevelDirs() []string {
	return []string{"cmd", "compat", "config", "contrib", "docs", "errors", "examples", "features", "internal",
		"persist", "providers", "seed", "server", "services"}
}

// layerDirs are the directories allowed directly under providers/ and
// server/ besides the clouds (decision 4, OD-1).
func layerDirs() map[string][]string {
	return map[string][]string{
		"providers": {"kubernetes", "operations"},
		"server":    {"admin", "authctx", "grpc", "kubernetes", "serveflags", "serverkit", "wire"},
	}
}

// TestGuardStructure keeps the layout of docs/STRUCTURE.md: (a) no directory
// under providers/<cloud> or server/<cloud> repeats the cloud as a prefix;
// (b) a directory directly under providers/ or server/ is a cloud or a
// listed shared package; (c) the repo's top-level directories are the
// contract's list.
func TestGuardStructure(t *testing.T) {
	root := repo(t).root

	dirs, err := layerTree(root)
	if err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("git", "-C", root, "ls-files").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	for _, p := range structureProblems(dirs, trackedTopLevel(string(out))) {
		t.Error(p)
	}
}

// layerTree returns every directory under providers/ and server/, repo
// relative, skipping hidden ones.
func layerTree(root string) ([]string, error) {
	var dirs []string

	for _, layer := range []string{"providers", "server"} {
		err := filepath.WalkDir(filepath.Join(root, layer), func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return err
			}

			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}

			rel, err := filepath.Rel(root, p)
			dirs = append(dirs, filepath.ToSlash(rel))

			return err
		})
		if err != nil {
			return nil, err
		}
	}

	return dirs, nil
}

// trackedTopLevel returns the non-hidden first path elements of the tracked
// files that are directories.
func trackedTopLevel(lsFiles string) []string {
	var out []string

	for _, f := range strings.Split(strings.TrimSpace(lsFiles), "\n") {
		top, _, ok := strings.Cut(f, "/")
		if ok && !strings.HasPrefix(top, ".") && !slices.Contains(out, top) {
			out = append(out, top)
		}
	}

	slices.Sort(out)

	return out
}

func structureProblems(dirs, topLevel []string) []string {
	var out []string

	for _, d := range dirs {
		parts := strings.Split(d, "/")
		if len(parts) < 2 {
			continue
		}

		layer, top := parts[0], parts[1]

		if len(parts) == 2 && !slices.Contains(clouds(), top) && !slices.Contains(layerDirs()[layer], top) {
			out = append(out, d+": not a cloud or a listed shared package of "+layer+"/ (docs/STRUCTURE.md)")
		}

		if len(parts) > 2 && slices.Contains(clouds(), top) {
			if base := path.Base(d); len(base) > len(top) && strings.HasPrefix(base, top) {
				out = append(out, d+": drop the redundant '"+top+"' prefix (docs/STRUCTURE.md section 2.2)")
			}
		}
	}

	if !slices.Equal(topLevel, topLevelDirs()) {
		out = append(out, "top-level directories "+strings.Join(topLevel, ",")+", want the contract's list "+
			strings.Join(topLevelDirs(), ",")+": no new top-level folders")
	}

	return out
}

// TestStructureFixtures checks the fixture tree testdata/src/structure: each
// broken directory is reported and the good ones are not.
func TestStructureFixtures(t *testing.T) {
	dirs, err := layerTree(filepath.Join("testdata", "src", "structure"))
	if err != nil {
		t.Fatal(err)
	}

	got := structureProblems(dirs, append(topLevelDirs(), "tests"))
	want := []string{
		"providers/aws/awsextra: drop the redundant 'aws' prefix",
		"providers/misc: not a cloud",
		"server/oci/objectstorage/ocipar: drop the redundant 'oci' prefix",
		"top-level directories",
	}

	if len(got) != len(want) {
		t.Fatalf("problems = %q, want %d", got, len(want))
	}

	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d = %q, want prefix %q", i, got[i], want[i])
		}
	}
}
