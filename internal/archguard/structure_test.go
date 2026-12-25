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

// movedPaths maps a package path that moved to where it lives now. Nothing
// may stay at the old path: no alias package, no shim (decision 4, contract
// 2.1).
func movedPaths() map[string]string {
	return map[string]string{"services/kubernetes": "providers/kubernetes"}
}

// TestGuardStructure keeps the layout of docs/STRUCTURE.md: (a) no directory
// under providers/<cloud> or server/<cloud> repeats the cloud as a prefix;
// (b) a directory directly under providers/ or server/ is a cloud or a
// listed shared package; (c) the repo's top-level directories are the
// contract's list; (d) no file stays at a moved package path; (e) no file is
// named misc or common or starts with e2e_ or audit_ (contract 2.5), ratchet
// testdata/file_names.txt; (f) a provider file has a same-named file in the
// wire layer of its cloud (section 3), ratchet testdata/same_file_name.txt.
// Both ratchets hold only drift lines, which only shrink.
func TestGuardStructure(t *testing.T) {
	s := repo(t)

	dirs, err := layerTree(s.root)
	if err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command("git", "-C", s.root, "ls-files").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	for _, p := range structureProblems(dirs, trackedTopLevel(string(out))) {
		t.Error(p)
	}

	files := repoFiles(s.files, string(out))

	for _, p := range movedPathProblems(files) {
		t.Error(p)
	}

	checkRatchetClasses(t, "file_names", fileNameSites(files), classDrift)
	checkRatchetClasses(t, "same_file_name", sameFileNameSites(files), classDrift)
}

// repoFiles is the union of the walked Go files (untracked ones included)
// and the tracked files, sorted.
func repoFiles(goFiles []string, lsFiles string) []string {
	out := slices.Clone(goFiles)

	for _, f := range strings.Split(strings.TrimSpace(lsFiles), "\n") {
		if f != "" {
			out = append(out, f)
		}
	}

	slices.Sort(out)

	return slices.Compact(out)
}

// movedPathProblems reports every file at a moved package path.
func movedPathProblems(files []string) []string {
	var out []string

	for _, f := range files {
		for old, now := range movedPaths() {
			if strings.HasPrefix(f, old+"/") {
				out = append(out, f+": "+old+" moved to "+now+"; leave no alias package or file at the old path "+
					"(decision 4, contract 2.1): delete it and import "+now)
			}
		}
	}

	return out
}

// fileNameSites returns every file named misc or common (any extension,
// _test included) or starting with e2e_ or audit_ (contract 2.5).
func fileNameSites(files []string) []site {
	var out []site

	for _, f := range files {
		base := path.Base(f)
		stem := strings.TrimSuffix(strings.TrimSuffix(base, path.Ext(base)), "_test")

		if stem == "misc" || stem == "common" || strings.HasPrefix(base, "e2e_") || strings.HasPrefix(base, "audit_") {
			out = append(out, site{key: f, pos: f + ": name the file after its feature (contract 2.5, docs/STRUCTURE.md " +
				"section 3), not misc, common, e2e_ or audit_"})
		}
	}

	return out
}

// sameFileNameSites returns every non-test Go file under
// providers/<cloud>/<service>/ (driver packages aside) that has no
// same-named non-test file anywhere under server/<cloud>/ (docs/STRUCTURE.md
// section 3). The service's own <service>.go, clone.go, tags.go and the
// generated clone_gen.go and intercept_gen.go are provider-only by the
// section 4 template.
func sameFileNameSites(files []string) []site {
	wire := map[string]bool{} // cloud + "/" + base

	for _, f := range files {
		parts := strings.Split(f, "/")
		if len(parts) >= 3 && parts[0] == "server" && slices.Contains(clouds(), parts[1]) && isProdGo(f) {
			wire[parts[1]+"/"+path.Base(f)] = true
		}
	}

	var out []site

	for _, f := range files {
		parts := strings.Split(f, "/")
		if len(parts) < 4 || parts[0] != "providers" || !slices.Contains(clouds(), parts[1]) || !isProdGo(f) ||
			slices.Contains(parts, "driver") {
			continue
		}

		base := path.Base(f)
		if base == path.Base(path.Dir(f))+".go" || base == "clone.go" || base == "clone_gen.go" || base == "tags.go" ||
			base == "intercept_gen.go" || wire[parts[1]+"/"+base] {
			continue
		}

		out = append(out, site{key: f, pos: f + ": no file named " + base + " under server/" + parts[1] + "/; a feature " +
			"has the same file name in every layer (docs/STRUCTURE.md section 3)"})
	}

	return out
}

func isProdGo(f string) bool { return strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, "_test.go") }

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

// TestStructureFileRules checks the file rules on a made-up file list: a file
// at a moved path, the forbidden names and a provider file without a wire
// twin are reported; the allowed ones are not.
func TestStructureFileRules(t *testing.T) {
	files := []string{
		"providers/aws/sqs/clone.go", "providers/aws/sqs/driver/x.go", "providers/aws/sqs/queue.go",
		"providers/aws/sqs/redrive_policy.go", "providers/aws/sqs/sqs.go", "providers/aws/sqs/tags.go",
		"providers/aws/sqs/x_test.go", "providers/gcp/pubsub/queue.go", "providers/kubernetes/api.go",
		"server/aws/sqs/audit_queue_test.go", "server/aws/sqs/common.go", "server/aws/sqs/misc.go", "server/aws/sqs/queue.go",
		"server/aws/sqs/redrive_policy_test.go", "services/kubernetes/alias.go", "docs/e2e_notes.md", "server/aws/sqs/miscellany.go",
	}

	if got := movedPathProblems(files); len(got) != 1 || !strings.HasPrefix(got[0], "services/kubernetes/alias.go: ") {
		t.Errorf("moved path problems = %q, want only services/kubernetes/alias.go", got)
	}

	var names, twins []string
	for _, st := range fileNameSites(files) {
		names = append(names, st.key)
	}

	for _, st := range sameFileNameSites(files) {
		twins = append(twins, st.key)
	}

	if want := []string{"server/aws/sqs/audit_queue_test.go", "server/aws/sqs/common.go", "server/aws/sqs/misc.go",
		"docs/e2e_notes.md"}; !slices.Equal(names, want) {
		t.Errorf("file name sites = %q, want %q", names, want)
	}

	if want := []string{"providers/aws/sqs/redrive_policy.go", "providers/gcp/pubsub/queue.go"}; !slices.Equal(twins, want) {
		t.Errorf("same file name sites = %q, want %q", twins, want)
	}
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
