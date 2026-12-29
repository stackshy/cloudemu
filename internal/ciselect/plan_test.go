package main

import (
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
	}{
		"aws-provider": {file: "providers/aws/s3/s3.go", legs: awsLegs, tests: []string{"providers/aws/s3", "server/aws/s3", guards},
			left: []string{"providers/azure/vnet", "internal/memstore"}, terraform: []string{"aws-inprocess", "aws-serve", "k8s"}},
		"azure-handler": {file: "server/azure/vnet/handler.go", legs: []string{"azure", "other"}, tests: []string{"server/azure/vnet"},
			left: []string{"providers/aws/s3", "server/aws/s3"}, terraform: []string{"azure", "k8s"}},
		"gcp-handler": {file: "server/gcp/gcs/handler.go", legs: []string{"gcp", "other"}, tests: []string{"server/gcp/gcs"},
			left: []string{"server/azure/vnet"}, terraform: []string{"gcp", "k8s"}},
		"oci-handler": {file: "server/oci/vcn/handler.go", legs: []string{"other"}, tests: []string{"server/oci/vcn"},
			left: []string{"server/aws/s3"}, terraform: []string{"k8s", "oci"}},
		"shared-driver": {file: "services/storage/driver/driver.go", legs: every,
			tests: []string{"providers/aws/s3", "providers/azure/blobstorage", "providers/gcp/gcs"}, terraform: terraformLegs()},
		"memstore":             {file: "internal/memstore/memstore.go", legs: every, tests: []string{"providers/oci/vcn"}, terraform: terraformLegs()},
		"one-test-file":        {file: "providers/aws/s3/s3_test.go", tests: []string{"providers/aws/s3", guards}, left: []string{"server/aws/s3"}},
		"serve-test":           {file: "cmd/cloudemu/cli_test.go", legs: every, tests: []string{"cmd/cloudemu"}, terraform: terraformLegs()},
		"embedded-file":        {file: "providers/aws/ssm/catalog/x.json", legs: awsLegs, tests: []string{"providers/aws/ssm"}, terraform: []string{"aws-inprocess", "aws-serve", "k8s"}},
		"engines":              {file: "contrib/realengine/postgres/postgres.go", legs: every, tests: []string{guards}, terraform: terraformLegs()},
		"fixture":              {file: "contrib/terraform/fixtures/core-services/main.tf", legs: every, tests: []string{guards}, terraform: terraformLegs()},
		"document":             {file: "docs/features.md", tests: []string{guards}, left: []string{"cmd/cloudemu"}},
		"docker-command":       {file: "README.md", docker: true, legs: []string{"other"}, tests: []string{"cmd/cloudemu"}},
		"generated-page":       {file: "docs/coverage/aws.md", tests: []string{"internal/coveragegen"}},
		"go-mod":               {file: "go.mod", why: true},
		"contrib-go-sum":       {file: "contrib/server/go.sum", why: true},
		"workflow":             {file: ".github/workflows/ci.yml", why: true},
		"selector":             {file: "internal/ciselect/plan.go", why: true},
		"dockerfile":           {file: "contrib/server/Dockerfile", why: true},
		"root-file":            {file: "cloudemu.go", why: true},
		"code-owners":          {file: ".github/CODEOWNERS", tests: []string{guards}, left: []string{"server/aws/s3"}},
		"rules":                {file: "internal/archguard/RULES.md", why: true},
		"catch-all-list":       {file: "server/serverkit/testdata/catch_all.txt", why: true},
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
		"internal/servetest/runcheck/rows/contrib-server/all.txt": contribModules(),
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
// file it reads has to run everything (everything), or its callers be readers.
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
		"contrib-page":      {[]change{textChange("contrib/server/README.md")}, true, true},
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

			if got := p.summary(1); strings.Contains(got, "Compat matrix") != tc.text {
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

	// Every program go generate runs is in the list above.
	b, err := os.ReadFile(filepath.Join("..", "..", "cloudemu.go"))
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range regexp.MustCompile(`(?m)^//go:generate (.*)$`).FindAllStringSubmatch(string(b), -1) {
		if !slices.Contains([]string{"go run ./internal/coveragegen", "go run ./internal/interceptgen", "go run ./internal/gcpenumgen",
			"go run ./internal/clonegen"}, m[1]) {
			t.Errorf("go generate also runs %q: check which pages it reads", m[1])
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
	if got := full.outputs(); !strings.Contains(got, "everything=true\nroot=true\ncode=true\ntests=\nrealuser=true\nshards=[1,2,3,4,5,6]\n") {
		t.Errorf("a full run prints\n%s", got)
	}
}
