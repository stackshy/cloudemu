package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// repoGraphs loads the root module and the contrib modules of this checkout, as
// base and as head.
func repoGraphs(t *testing.T) ([]*graph, map[string][]*graph) {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	graphs, contrib, err := load(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}

	return graphs, contrib
}

// TestChoose holds the answer for one changed file of every kind.
func TestChoose(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	awsLegs, every := []string{"aws", "aws-state", "other"}, realUserLegs()

	for name, tc := range map[string]struct {
		file      string
		docker    bool
		why       bool
		legs      []string
		tests     []string // in the answer
		left      []string // not in the answer
		terraform []string
		image     bool // a leg on the image runs
	}{
		"aws-provider": {file: "providers/aws/s3/s3.go", legs: awsLegs, tests: []string{"providers/aws/s3", "server/aws/s3", guards},
			left: []string{"providers/azure/vnet", "internal/memstore"}},
		"azure-handler": {file: "server/azure/vnet/handler.go", legs: []string{"azure", "other"}, tests: []string{"server/azure/vnet"},
			left: []string{"providers/aws/s3", "server/aws/s3"}},
		"gcp-handler": {file: "server/gcp/gcs/handler.go", legs: []string{"gcp", "other"}, tests: []string{"server/gcp/gcs"},
			left: []string{"server/azure/vnet"}},
		"oci-handler": {file: "server/oci/vcn/handler.go", legs: []string{"other"}, tests: []string{"server/oci/vcn"},
			left: []string{"server/aws/s3"}},
		"shared-driver": {file: "services/storage/driver/driver.go", legs: every,
			tests: []string{"providers/aws/s3", "providers/azure/blobstorage", "providers/gcp/gcs"}},
		"memstore":             {file: "internal/memstore/memstore.go", legs: every, tests: []string{"providers/oci/vcn"}},
		"one-test-file":        {file: "providers/aws/s3/s3_test.go", tests: []string{"providers/aws/s3", guards}, left: []string{"server/aws/s3"}},
		"serve-test":           {file: "cmd/cloudemu/cli_test.go", legs: every, tests: []string{"cmd/cloudemu"}},
		"embedded-file":        {file: "providers/aws/ssm/catalog/x.json", legs: awsLegs, tests: []string{"providers/aws/ssm"}},
		"engines":              {file: "contrib/realengine/postgres/postgres.go", legs: every, tests: []string{guards}, image: true},
		"fixture":              {file: "contrib/terraform/fixtures/core-services/main.tf", legs: every, tests: []string{guards}, terraform: terraformLegs()},
		"document":             {file: "docs/features.md", tests: []string{guards}, left: []string{"cmd/cloudemu"}},
		"docker-command":       {file: "README.md", docker: true, legs: []string{"other"}, tests: []string{"cmd/cloudemu"}, image: true},
		"generated-page":       {file: "docs/coverage/aws.md", tests: []string{"internal/coveragegen"}},
		"go-mod":               {file: "go.mod", why: true},
		"contrib-go-sum":       {file: "contrib/server/go.sum", why: true},
		"workflow":             {file: ".github/workflows/ci.yml", why: true},
		"script":               {file: ".github/scripts/ci-passed.sh", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"other-workflow":       {file: ".github/workflows/release.yml", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"selector":             {file: "internal/ciselect/plan.go", why: true},
		"dockerfile":           {file: "contrib/server/Dockerfile", why: true},
		"root-file":            {file: "cloudemu.go", why: true},
		"code-owners":          {file: ".github/CODEOWNERS", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"rules":                {file: "internal/archguard/RULES.md", legs: every, tests: []string{guards, harness, "cmd/cloudemu"}, left: []string{"providers/aws/s3"}},
		"catch-all-list":       {file: "server/serverkit/testdata/catch_all.txt", legs: every, tests: []string{"server/aws", "server/oci", "server/serverkit"}},
		"terraform-rows":       {file: "internal/servetest/runcheck/rows/terraform/gcp.txt", tests: []string{guards, harness + "/runcheck"}, terraform: terraformLegs()},
		"binary-rows":          {file: "internal/servetest/runcheck/rows/realuser-binary/gcp.txt", legs: every, tests: []string{harness + "/runcheck"}},
		"image-tf-rows":        {file: "internal/servetest/runcheck/rows/realuser-terraform/gcp.txt", tests: []string{harness + "/runcheck"}, image: true},
		"image-rows":           {file: "internal/servetest/runcheck/rows/realuser-image/gcp.txt", tests: []string{harness + "/runcheck"}, image: true},
		"npm":                  {file: "contrib/npm/build.mjs", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"python":               {file: "contrib/python/smoke_test.py", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"testcontainers-input": {file: "contrib/testcontainers/testdata/x.txt", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"unknown":              {file: "somewhere/new.txt", why: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := choose([]change{{file: tc.file, docker: tc.docker}}, graphs, contrib)

			if (p.Why != "") != tc.why {
				t.Fatalf("everything runs because %q, want %t", p.Why, tc.why)
			}

			if tc.why {
				return
			}

			if (len(p.ImageLegs) > 0) != tc.image {
				t.Errorf("legs %v on the image, want some: %v", p.ImageLegs, tc.image)
			}

			// The slow jobs run for a change of exactly what they test.
			if len(tc.legs) > 0 && !tc.image && len(tc.terraform) == 0 && (p.Compat || len(p.Contrib) > 0) {
				t.Errorf("Compat matrix %v and the modules %v run, want none", p.Compat, p.Contrib)
			}

			if !slices.Equal(p.Legs, tc.legs) || !slices.Equal(p.Terraform, tc.terraform) {
				t.Errorf("legs %v and Terraform %v, want %v and %v", p.Legs, p.Terraform, tc.legs, tc.terraform)
			}

			for _, want := range tc.tests {
				if !slices.Contains(p.Tests, want) {
					t.Errorf("%s is not selected", want)
				}
			}

			for _, not := range tc.left {
				if slices.Contains(p.Tests, not) {
					t.Errorf("%s is selected", not)
				}
			}
		})
	}
}

// TestDeletedFileCounts: a file and an import that only the base has still
// select what was built from them.
func TestDeletedFileCounts(t *testing.T) {
	base := &graph{
		packages: map[string]bool{"a": true, "b": true},
		tests:    map[string]map[string]bool{"b": {"a": true, "b": true}},
		users:    map[string]map[string]bool{"a": {"a": true, "b": true}, "b": {"b": true}},
	}
	head := &graph{
		packages: map[string]bool{"b": true}, tests: map[string]map[string]bool{"b": {"b": true}},
		users: map[string]map[string]bool{"b": {"b": true}},
	}

	p := choose([]change{{file: "a/a.go"}}, []*graph{base, head}, nil)
	if p.Why != "" || !slices.Contains(p.Tests, "b") {
		t.Fatalf("plan = %+v, want the test of b, which imported a", p)
	}
}

// TestContribJobs: the contrib jobs run runcheck without importing it, and a
// file below a package of one module reaches the modules built on that package.
func TestContribJobs(t *testing.T) {
	graphs, contrib := repoGraphs(t)

	for file, want := range map[string][]string{
		"internal/servetest/runcheck/runcheck.go":                 contribModules(),
		"internal/servetest/runcheck/rows/contrib-server/all.txt": {"server"},
		"contrib/realengine/postgres/init/new.sql":                {"realengine", "server"},
	} {
		p := choose([]change{{file: file}}, graphs, contrib)

		for _, m := range want {
			if !slices.Contains(p.Contrib, m) {
				t.Errorf("%s: the job of contrib/%s is not selected, only %v", file, m, p.Contrib)
			}
		}
	}
}

// TestHarnessReadsKnownFiles: a new place where the harness reads the repository
// reaches every package that calls it, which the import graph does not show. The
// file it reads has to count as one of the harness (harnessReads), or its callers
// be readers.
func TestHarnessReadsKnownFiles(t *testing.T) {
	want := map[string]int{"binary.go": 1, "docker_commands.go": 1, "golden.go": 1, "issues.go": 1, "routing.go": 1}

	files, err := filepath.Glob(filepath.Join("..", "servetest", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}

	got := map[string]int{}

	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}

		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}

		if n := strings.Count(string(b), "= RepoRoot()"); n > 0 {
			got[filepath.Base(f)] = n
		}
	}

	if !maps.Equal(got, want) {
		t.Errorf("the harness reads the repository in %v, known are %v", got, want)
	}
}

// readsRepo matches a test that reads the repository while it runs: a path that
// leaves the package, go list, git, or the harness's repository root.
var readsRepo = regexp.MustCompile("RepoRoot\\(|[\"`]\\.\\./|Join\\(\"\\.\\.\"|packages\\.Load|\\b(exec\\.Command(Context)?|git|goList)\\([^)]*\"(go|git|list)\"")

// TestReadersAreListed keeps readers complete: a test package that reads the
// repository at run time and is not listed would not run on a change it checks.
func TestReadersAreListed(t *testing.T) {
	root := filepath.Join("..", "..")

	out, err := exec.CommandContext(t.Context(), "git", "-C", root, "ls-files", "*_test.go").Output()
	if err != nil {
		t.Fatal(err)
	}

	for _, f := range strings.Fields(string(out)) {
		dir := filepath.ToSlash(filepath.Dir(f))
		if strings.HasPrefix(f, "contrib/") || strings.Contains(f, "/testdata/") || dir == "internal/ciselect" || slices.Contains(readers(), dir) {
			continue
		}

		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}

		if m := readsRepo.Find(b); m != nil {
			t.Errorf("%s reads the repository (%s): add %q to readers", f, m, dir)
		}
	}
}

// textChange is a changed page that nothing embeds.
func textChange(file string) change { return change{file: file, edited: true} }

// TestTextOnly: only text that nothing is built from and no generator reads
// leaves the jobs of the code out, and Build runs when a leg needs its binary.
func TestTextOnly(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	page := textChange("docs/architecture.md")

	for name, tc := range map[string]struct {
		changes      []change
		text, binary bool
	}{
		"page":              {[]change{page, textChange("AGENTS.md"), textChange("docs/img/flow.png")}, true, false},
		"page-of-a-package": {[]change{textChange("services/storage/NOTES.md")}, true, false},
		"docker-command":    {[]change{{file: "README.md", docker: true, edited: true}}, true, true},
		"contrib-page":      {[]change{textChange("contrib/server/README.md")}, true, false},
		"contrib-docker":    {[]change{{file: "contrib/server/README.md", docker: true, edited: true}}, true, true},
		"with-go":           {[]change{page, {file: "providers/aws/s3/s3.go", edited: true}}, false, true},
		"with-go-test":      {[]change{page, {file: "providers/aws/s3/s3_test.go", edited: true}}, false, true},
		"embedded":          {[]change{page, {file: "services/storage/NOTES.md", edited: true, embed: true}}, false, true},
		"embedded-document": {[]change{{file: "docs/guide.md", edited: true, embed: true}}, false, true},
		"deleted":           {[]change{page, {file: "docs/old.md"}}, false, true},
		"compat":            {[]change{textChange("docs/compat/aws/README.md")}, false, true},
		"coverage":          {[]change{textChange("docs/coverage/nongoals/s3.md")}, false, true},
		"testdata":          {[]change{textChange("internal/servetest/testdata/issues/valid.md")}, false, true},
		"root-testdata":     {[]change{textChange("testdata/x.md")}, false, true},
		"other-document":    {[]change{textChange("docs/data.json")}, false, true},
		"script":            {[]change{textChange("install.sh")}, false, true},
		"rules":             {[]change{textChange("internal/archguard/RULES.md")}, false, true},
		"workflow":          {[]change{page, textChange(".github/workflows/ci.yml")}, false, true},
		"go-mod":            {[]change{page, textChange("go.mod")}, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := choose(tc.changes, graphs, contrib)
			if p.Text != tc.text || p.binary() != tc.binary {
				t.Fatalf("text %v and binary %v, want %v and %v", p.Text, p.binary(), tc.text, tc.binary)
			}

			if !slices.Contains(p.Tests, guards) && p.Why == "" {
				t.Errorf("the guards are not selected: %v", p.Tests)
			}

			for _, line := range []string{"program=" + strconv.FormatBool(!tc.text) + "\n", "binary=" + strconv.FormatBool(tc.binary) + "\n"} {
				if got := p.outputs(); !strings.Contains(got, line) {
					t.Errorf("outputs lack %q:\n%s", line, got)
				}
			}

			if got := p.summary(1); strings.Contains(got, "Left out: Race, Release builds, Compat matrix, Contrib compile, Lint") != tc.text {
				t.Errorf("the summary must say what is left out exactly when text is %v: %s", tc.text, got)
			}
		})
	}

	if textOnly(nil) {
		t.Error("no change counts as text")
	}
}

// TestEmbeddedFilesAreSeen: every file go list says a package embeds is below a
// directory of embedders.
func TestEmbeddedFilesAreSeen(t *testing.T) {
	root := filepath.Join("..", "..")

	dirs, err := embedders(t.Context(), root, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), "go", "list", "-f",
		`{{$d := .ImportPath}}{{range .EmbedFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .TestEmbedFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .XTestEmbedFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}`, "./...")
	cmd.Dir = root

	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}

	files := strings.Fields(string(out))
	if len(files) == 0 {
		t.Fatal("go list names no embedded file")
	}

	for _, f := range files {
		f = strings.TrimPrefix(f, "github.com/stackshy/cloudemu/v2/")
		if !slices.ContainsFunc(dirs, func(d string) bool { return under(f, d) }) {
			t.Errorf("%s is embedded, and embedders does not name a directory above it: %v", f, dirs)
		}
	}
}

// TestGeneratorsReadKnownPages: a change of only text leaves Generate, Compat
// matrix and Release builds out, because their programs name no page outside
// docs/coverage and docs/compat. A new one has to be left out of textOnly.
func TestGeneratorsReadKnownPages(t *testing.T) {
	// render.go writes the pages of docs/coverage and reads its nongoals,
	// compatgen writes the page of docs/compat.
	want := map[string]int{"coveragegen/render.go": 4, "compatgen/main.go": 1}
	got := map[string]int{}

	for _, dir := range []string{"coveragegen", "interceptgen", "gcpenumgen", "clonegen", "driverscan", "compatgen", "compat", "platformcheck"} {
		files, err := filepath.Glob(filepath.Join("..", dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatal(dir, files, err)
		}

		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") && dir != "compat" {
				continue
			}

			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}

			if n := len(namesPage.FindAll(b, -1)); n > 0 {
				got[dir+"/"+filepath.Base(f)] = n
			}
		}
	}

	if !maps.Equal(got, want) {
		t.Errorf("the generators name pages in %v, known are %v", got, want)
	}

	// Every program go generate runs, in any file, is in the list above.
	lines, err := git(t.Context(), filepath.Join("..", ".."), "grep", "-h", "^//go:generate ", "--", "*.go")
	if err != nil {
		t.Fatal(err)
	}

	runs := sorted(strings.Split(strings.TrimSpace(strings.ReplaceAll(lines, "//go:generate ", "")), "\n"))
	if known := []string{
		"go run ../../../../internal/interceptgen -dir .", "go run ./internal/clonegen", "go run ./internal/coveragegen",
		"go run ./internal/gcpenumgen", "go run ./internal/interceptgen",
	}; !slices.Equal(runs, known) {
		t.Errorf("go generate runs %q, known are %q: check which pages a new one reads", runs, known)
	}
}

// TestDocumentReadersAreListed: a change of only pages runs documentReaders. No
// other package that reads the repository, and no contrib module, names a page.
func TestDocumentReadersAreListed(t *testing.T) {
	root := filepath.Join("..", "..")

	out, err := git(t.Context(), root, "ls-files", "*_test.go")
	if err != nil {
		t.Fatal(err)
	}

	for _, f := range strings.Fields(out) {
		dir := filepath.ToSlash(filepath.Dir(f))
		if slices.Contains(documentReaders(), dir) || !under(f, "contrib") && !slices.Contains(readers(), dir) {
			continue
		}

		// runcheck writes a summary.md of its own, server/aws object keys.
		if dir == harness+"/runcheck" || dir == "server/aws" {
			continue
		}

		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}

		if m := namesPage.Find(b); m != nil {
			t.Errorf("%s names a page (%s): add %q to documentReaders if it reads one of the repository", f, m, dir)
		}
	}
}

// TestChanged reads what git says about each kind of change. Only an ordinary
// file that was added or edited is edited: not one made executable, a link, a
// deleted or a renamed one.
func TestChanged(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	commit := func() string {
		for _, args := range [][]string{
			{"add", "-A"},
			{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "c"},
		} {
			if _, err := git(t.Context(), dir, args...); err != nil {
				t.Fatal(err)
			}
		}

		id, err := git(t.Context(), dir, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}

		return strings.TrimSpace(id)
	}

	if _, err := git(t.Context(), dir, "init", "-q"); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"edited.md", "deleted.md", "old.md", "chmod.md", "linked.md", "was/page.md"} {
		write(name, "text of "+name)
	}

	write("docker.md", "docker run x")
	write("was/embed.go", "package was\n\n//go:embed page.md\n")

	if err := os.Symlink("edited.md", filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}

	base := commit()

	for _, name := range []string{"deleted.md", "linked.md", "link.md", "was/page.md", "was/embed.go"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	write("edited.md", "new")
	write("added.md", "new")
	write("docker.md", "no command")
	write("link.md", "a file now")
	write("is/embed.go", "package is\n\nvar (\n\t//go:embed page.md\n\tpage string\n)\n")
	write("is/page.md", "new")

	if err := errors.Join(os.Rename(filepath.Join(dir, "old.md"), filepath.Join(dir, "new.md")),
		os.Chmod(filepath.Join(dir, "chmod.md"), 0o700), //nolint:gosec // the mode is the case
		os.Symlink("edited.md", filepath.Join(dir, "linked.md"))); err != nil {
		t.Fatal(err)
	}

	got, err := changed(t.Context(), dir, base, commit())
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]change{
		"added.md": {edited: true}, "edited.md": {edited: true}, "docker.md": {edited: true, docker: true}, "new.md": {edited: true},
		"deleted.md": {}, "old.md": {}, "chmod.md": {}, "linked.md": {}, "link.md": {},
		"is/page.md": {edited: true, embed: true}, "is/embed.go": {edited: true, embed: true},
		"was/page.md": {embed: true}, "was/embed.go": {embed: true},
	}

	for _, c := range got {
		w, ok := want[c.file]
		w.file = c.file

		if !ok || c != w {
			t.Errorf("got %+v, want %+v", c, w)
		}

		delete(want, c.file)
	}

	if len(want) > 0 {
		t.Errorf("not reported: %v", want)
	}

	if textOnly(got) {
		t.Error("the changes count as text")
	}
}

// TestSinglePages: what one changed page selects when nothing else changed.
func TestSinglePages(t *testing.T) {
	graphs, contrib := repoGraphs(t)

	for name, tc := range map[string]struct {
		change change
		tests  []string // the exact answer, nil for more than documents
		legs   []string
	}{
		"read-by-a-test":    {textChange("docs/services.md"), documentReaders(), nil},
		"deleted":           {change{file: "docs/services.md"}, documentReaders(), nil},
		"root-page":         {textChange("SECURITY.md"), documentReaders(), nil},
		"page-of-a-package": {textChange("providers/aws/s3/NOTES.md"), sorted(append(documentReaders(), "providers/aws/s3")), nil},
		"contrib-page":      {textChange("contrib/server/NOTES.md"), documentReaders(), nil},
		"testcontainers":    {textChange("contrib/testcontainers/README.md"), documentReaders(), nil},
		"docker-line":       {change{file: "README.md", docker: true, edited: true}, nil, []string{"other"}},
		"embedded-row":      {change{file: "internal/servetest/runcheck/rows/x.md", edited: true, embed: true}, nil, realUserLegs()},
	} {
		t.Run(name, func(t *testing.T) {
			p := choose([]change{tc.change}, graphs, contrib)
			if p.Why != "" || !slices.Equal(p.Legs, tc.legs) || tc.tests != nil && (!slices.Equal(p.Tests, tc.tests) || len(p.Contrib) > 0) {
				t.Errorf("plan = %+v, want the tests %v and the legs %v", p, tc.tests, tc.legs)
			}

			for _, r := range documentReaders() {
				if !slices.Contains(p.Tests, r) {
					t.Errorf("%s, which reads documents, is not selected", r)
				}
			}
		})
	}

	// A page the package at the root or one under docs embeds is no document.
	for _, file := range []string{"README.md", "docs/guide.md"} {
		if p := choose([]change{{file: file, edited: true, embed: true}}, graphs, contrib); p.Why == "" {
			t.Errorf("%s, embedded by a package that is not known, does not run everything: %+v", file, p)
		}
	}
}

// namesPage matches a string with the name of a page.
var namesPage = regexp.MustCompile("\\.(md|png|svg|jpg|gif)[\"`]")

// TestRaceReadersAreKnown: a change of only text leaves the Race job out. Of the
// packages it always races, only the guards read text, and the Test job runs
// them on such a change. The harness reads servetest.RulesDoc, which runs
// everything, and the filtered tests of cmd/cloudemu and server/serverkit read
// no page. A new package that reads the repository needs the same look.
func TestRaceReadersAreKnown(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}

	for _, line := range regexp.MustCompile(`(?m)go test -race .*$`).FindAllString(string(b), -1) {
		for _, m := range regexp.MustCompile(` \./(\S+)`).FindAllStringSubmatch(line, -1) {
			for _, r := range readers() {
				if m[1] == r || strings.HasSuffix(m[1], "/...") && under(r, strings.TrimSuffix(m[1], "/...")) {
					filter := regexp.MustCompile(`-run (\S+)`).FindStringSubmatch(line)
					if filter != nil {
						r += " " + filter[1]
					}

					got[r] = true
				}
			}
		}
	}

	want := []string{
		serveDir + " '^TestServeLoad$'", guards, harness,
		"server/serverkit 'TestFailedSaveIsLoud|TestRebuildStopsBackgroundWork|TestEnginesKeptOnResetAndRestore|TestInjectRace|TestBackendRebuildWhileInUse'",
	}
	if g := slices.Sorted(maps.Keys(got)); !slices.Equal(g, want) {
		t.Errorf("the Race job always races the readers %q, known are %q", g, want)
	}
}

// TestScriptsAreNotCI: a changed script runs only the guards, so ci.yml may not
// call one. If it has to, everything() needs that script.
func TestScriptsAreNotCI(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(b), ".github/scripts") {
		t.Error("ci.yml uses .github/scripts: add the script to everything() in plan.go")
	}
}

// TestExactJobs: a slow job runs in a pull request that changes exactly what it
// tests, and the fixed list of the Race job after a change of the shared stores.
func TestExactJobs(t *testing.T) {
	graphs, contrib := repoGraphs(t)

	for name, tc := range map[string]struct {
		change                                 change
		compat, release, compile, race, subset bool
		raced                                  []string
	}{
		"handler":       {change: change{file: "server/gcp/gcs/handler.go"}, release: true, compile: true, race: true, raced: []string{"server/gcp/gcs"}},
		"without-tests": {change: change{file: "services/storage/driver/driver.go"}, release: true, compile: true, race: true},
		"memstore":      {change: change{file: "internal/memstore/memstore.go"}, release: true, compile: true, race: true, subset: true, raced: []string{"internal/memstore"}},
		"memstore-test": {change: change{file: "internal/memstore/memstore_test.go"}, race: true, raced: []string{"internal/memstore"}},
		"compat-test":   {change: change{file: "compat/aws/x_test.go"}, compat: true, race: true, raced: []string{"compat/aws"}},
		"compat-page":   {change: change{file: "docs/compat/README.md"}, compat: true},
		"coverage":      {change: change{file: "docs/coverage/coverage.json"}, compat: true},
		"other-page":    {change: change{file: "docs/coverage/gcp.md"}},
		"one-platform":  {change: change{file: "persist/lock_windows.go"}, release: true, compile: true, race: true, raced: []string{"persist"}},
		"platformcheck": {change: change{file: "internal/platformcheck/main.go"}, release: true, race: true},
		"contrib":       {change: change{file: "contrib/testcontainers/module.go"}, race: true},
		"go-mod":        {change: change{file: "go.mod"}, compat: true, release: true, compile: true, race: true, subset: true},
	} {
		t.Run(name, func(t *testing.T) {
			p := choose([]change{tc.change}, graphs, contrib)
			if p.Compat != tc.compat || p.Release != tc.release || p.Compile != tc.compile || p.Race != tc.race || p.Subset != tc.subset ||
				tc.raced != nil && !slices.Equal(p.Raced, tc.raced) {
				t.Errorf("compat %v, release %v, compile %v, race %v of %v with the fixed list %v, want %+v", p.Compat, p.Release, p.Compile, p.Race, p.Raced, p.Subset, tc)
			}

			for _, line := range []string{fmt.Sprintf("compat=%t\n", tc.compat), fmt.Sprintf("release=%t\n", tc.release),
				fmt.Sprintf("contrib_compile=%t\n", tc.compile), `release_targets=["every platform"]` + "\n", fmt.Sprintf("race=%t\n", tc.race), fmt.Sprintf("race_subset=%t\n", tc.subset)} {
				if got := p.outputs(); !strings.Contains(got, line) {
					t.Errorf("outputs lack %q:\n%s", line, got)
				}
			}
		})
	}
}

// TestOutputs holds the lines ci.yml reads.
func TestOutputs(t *testing.T) {
	got := (&plan{Code: true, Tests: []string{".", "a"}, Legs: []string{"aws"}, Contrib: []string{"server"}}).outputs()
	for _, want := range []string{"everything=false\n", "root=true\n", "tests=./ ./a\n", "realuser=true\n", "clouds=none\n", "shards=[1]\n", `legs=["aws"]` + "\n", "terraform_legs=[]\n",
		"contrib_server=true\n", "contrib_terraform=false\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("outputs lack %q:\n%s", want, got)
		}
	}

	full := all("x")
	if got := full.outputs(); !strings.Contains(got, "everything=true\nroot=true\ncode=true\ntests=\nrealuser=true\nshards=[1,2,3,4,5,6,7,8]\n") {
		t.Errorf("a full run prints\n%s", got)
	}
}
