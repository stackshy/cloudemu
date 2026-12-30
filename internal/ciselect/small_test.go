package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

func repoServices(t *testing.T, g *graph) *services {
	t.Helper()

	s, err := readServices(filepath.Join("..", ".."), g)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// TestSmall holds which changes are those of single services, and that every
// other one is shared: a wrong small one would only turn red after it landed.
func TestSmall(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	for name, tc := range map[string]struct {
		files []string
		want  []string // nil: shared
	}{
		"provider":          {[]string{"providers/aws/sns/sns.go"}, []string{"aws/sns"}},
		"handler":           {[]string{"server/azure/vnet/handler.go"}, []string{"azure/vnet"}},
		"both-and-page":     {[]string{"providers/gcp/gcs/gcs.go", "server/gcp/gcs/handler.go", "docs/coverage/gcp.md", "docs/services.md"}, []string{"gcp/gcs"}},
		"only-a-test":       {[]string{"providers/aws/sns/sns_test.go"}, []string{"aws/sns"}},
		"three":             {[]string{"providers/aws/sns/sns.go", "providers/aws/acm/acm.go", "server/gcp/gcs/handler.go"}, []string{"aws/acm", "aws/sns", "gcp/gcs"}},
		"four":              {[]string{"providers/aws/sns/sns.go", "providers/aws/acm/acm.go", "server/gcp/gcs/handler.go", "server/azure/vnet/handler.go"}, nil},
		"factory":           {[]string{"providers/aws/sns/sns.go", "providers/aws/aws.go"}, nil},
		"server-of-a-cloud": {[]string{"server/aws/aws.go"}, nil},
		"shared-driver":     {[]string{"services/storage/driver/driver.go"}, nil},
		"driver-of-one":     {[]string{"services/containerregistry/driver/driver.go"}, []string{"aws/ecr", "azure/acr", "gcp/artifactregistry"}},
		"driver-of-four":    {[]string{"services/cache/driver/driver.go"}, nil},
		"memstore":          {[]string{"providers/aws/sns/sns.go", "internal/memstore/memstore.go"}, nil},
		"config":            {[]string{"config/config.go"}, nil},
		"errors":            {[]string{"errors/errors.go"}, nil},
		"intercept":         {[]string{"features/intercept/intercept.go"}, nil},
		"wire":              {[]string{"server/wire/awsquery/awsquery.go"}, nil},
		"cli":               {[]string{"cmd/cloudemu/main.go"}, nil},
		"fixture":           {[]string{"providers/aws/sns/sns.go", "contrib/terraform/fixtures/core-services/main.tf"}, nil},
		"workflow":          {[]string{"providers/aws/sns/sns.go", ".github/workflows/ci.yml"}, nil},
		"go-mod":            {[]string{"providers/aws/sns/sns.go", "go.mod"}, nil},
		"unknown":           {[]string{"providers/aws/sns/sns.go", "somewhere/new.txt"}, nil},
		"guard":             {[]string{"providers/aws/sns/sns.go", "internal/archguard/packages_test.go"}, nil},
		"guard-list":        {[]string{"providers/aws/sns/sns.go", "internal/archguard/testdata/driver_api.golden"}, []string{"aws/sns"}},
		"only-a-guard-list": {[]string{"internal/archguard/testdata/driver_api.golden"}, nil},
		"row-list":          {[]string{"providers/aws/sns/sns.go", "internal/servetest/runcheck/rows/terraform/gcp.txt"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			changes := make([]change, 0, len(tc.files))
			for _, f := range tc.files {
				changes = append(changes, change{file: f, edited: true})
			}

			p := choose(changes, graphs, contrib)
			shared := p
			p.narrow(changes, graphs, s)

			if !slices.Equal(p.Small, tc.want) {
				t.Fatalf("services %v, want %v", p.Small, tc.want)
			}

			if tc.want == nil {
				if p.SkipRows+p.SkipFixtures != "" || !slices.Equal(p.Tests, shared.Tests) || !slices.Equal(p.Legs, shared.Legs) {
					t.Errorf("a shared change is cut down: %+v", p)
				}

				return
			}

			checkSmall(t, &p, shared.Tests)
		})
	}
}

// checkSmall wants the packages of the services and the guards tested, and one
// shard of each job.
func checkSmall(t *testing.T, p *plan, shared []string) {
	t.Helper()

	for _, name := range p.Small {
		for _, layer := range []string{"providers/", "server/"} {
			if slices.Contains(shared, layer+name) && !slices.Contains(p.Tests, layer+name) {
				t.Errorf("%s is not tested: %v", layer+name, p.Tests)
			}
		}
	}

	if !slices.Contains(p.Tests, "persist") {
		t.Errorf("a small change does not test persist, which reads a list of the guards: %v", p.Tests)
	}

	if !slices.Contains(p.Tests, guards) || slices.ContainsFunc(slowReaders(), func(r string) bool { return slices.Contains(p.Tests, r) }) {
		t.Errorf("a small change tests the guards and not the slow readers, got %v", p.Tests)
	}

	got := p.outputs()
	for _, want := range []string{"shards=[1]\n", "race_shards=[1", "race=true\n", "race_subset=false\n", "compat=false\n", "terraform_legs=[]\n", "contrib_terraform=false\n", "image=false\n", "image_legs=[]\n", "program=true\n", "binary=true\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("outputs lack %q:\n%s", want, got)
		}
	}
}

// skips reports whether a -skip pattern leaves a test out.
func skips(t *testing.T, pattern, test string) bool {
	t.Helper()

	p, err := rowset.Compile(pattern)
	if err != nil {
		t.Fatal(err)
	}

	return p.LeavesOut(strings.Split(test, "/"))
}

// TestRowsOfAService wants each state row of a service to run for a change of it,
// and a row whose service is not known to run for every one.
func TestRowsOfAService(t *testing.T) {
	graphs, _ := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	for name := range s.known {
		rows := s.otherStates([]string{name})

		for row, of := range s.states {
			want := of != "" && of != name
			if got := skips(t, rows, stateTest+"/rewind/"+row+"/x"); got != want {
				t.Errorf("a change of %s leaves out the state rows of %s: %v, want %v", name, row, got, want)
			}
		}
	}
}

// TestCompileOfAService: the contrib modules compile again when a small change
// touches what they can name, a driver, an import or the field of a provider, and
// the CLI for every platform always.
func TestCompileOfAService(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	for file, want := range map[string]bool{
		"providers/aws/sns/sns.go": false, "services/containerregistry/driver/driver.go": true, "providers/azure/blobstorage/blobstorage.go": true,
		// contrib/realengine/redis calls cloud.ElastiCache.ReconcileEngines without an import of the package.
		"providers/aws/elasticache/elasticache.go": true,
	} {
		changes := []change{{file: file, edited: true}}

		p := choose(changes, graphs, contrib)
		p.narrow(changes, graphs, s)

		if len(p.Small) == 0 || p.Compile != want || !p.Release {
			t.Errorf("a change of %s compiles the modules: %v, want %v, and checks every platform: %v", file, p.Compile, want, p.Release)
		}
	}
}

// TestCompatOfAService: a small change of a service with a cell of the compat page
// runs the tests of the page for its cloud, without the job of the matrix.
func TestCompatOfAService(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	for file, want := range map[string]bool{"providers/aws/s3/s3.go": true, "providers/aws/acm/acm.go": false} {
		changes := []change{{file: file, edited: true}}

		p := choose(changes, graphs, contrib)
		p.narrow(changes, graphs, s)

		if got := slices.Contains(p.Tests, "compat/aws"); got != want || p.Compat {
			t.Errorf("a change of %s tests compat/aws: %v, want %v, and runs the matrix: %v", file, got, want, p.Compat)
		}
	}
}

// TestFixturesOnly: a change of some Terraform fixtures runs their rows alone, on
// every leg that has one. Any other file of the module runs every leg.
func TestFixturesOnly(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	const fixtures = "contrib/terraform/fixtures/"

	for name, tc := range map[string]struct {
		files, legs, rows []string // no rows: nothing is skipped
	}{
		"gcp":       {[]string{fixtures + "gcp-core/main.tf"}, []string{"gcp"}, []string{"gcp-core"}},
		"in-a-page": {[]string{fixtures + "gcp-core/main.tf", "docs/features.md"}, []string{"gcp"}, []string{"gcp-core"}},
		"with-auth": {[]string{fixtures + "azure-core/main.tf"}, []string{"azure"}, []string{"azure-core", "azure-core-enforce-auth"}},
		"aws-both":  {[]string{fixtures + "networking/main.tf"}, []string{"aws-inprocess", "aws-serve"}, []string{"networking"}},
		"aws-serve": {[]string{fixtures + "s3-bucket-metric/main.tf"}, []string{"aws-serve"}, []string{"s3-bucket-metric"}},
		"two":       {[]string{fixtures + "ecr/main.tf", fixtures + "oci-core/main.tf"}, []string{"aws-inprocess", "aws-serve", "oci"}, []string{"ecr", "ecr-enforce-auth", "oci-core", "oci-core-enforce-auth"}},
		"new-one":   {[]string{fixtures + "gcp-core/main.tf", fixtures + "gcp-new/main.tf"}, terraformLegs(), nil},
		"its-test":  {[]string{fixtures + "gcp-core/main.tf", "contrib/terraform/lifecycle_test.go"}, terraformLegs(), nil},
		"its-list":  {[]string{fixtures + "gcp-core/main.tf", "internal/servetest/runcheck/rows/terraform/gcp.txt"}, terraformLegs(), nil},
	} {
		t.Run(name, func(t *testing.T) {
			changes := make([]change, 0, len(tc.files))
			for _, f := range tc.files {
				changes = append(changes, change{file: f, edited: true})
			}

			p := choose(changes, graphs, contrib)
			p.fixturesOnly(changes, s)

			if !slices.Equal(p.Terraform, tc.legs) || !slices.Equal(p.Contrib, []string{terraform}) {
				t.Errorf("legs %v of the modules %v, want %v", p.Terraform, p.Contrib, tc.legs)
			}

			for _, x := range s.fixtures {
				if got, want := p.SkipFixtures != "" && skips(t, p.SkipFixtures, lifecycleTest+"/"+x.name+"/serve/apply"),
					tc.rows != nil && !slices.Contains(tc.rows, x.name); got != want {
					t.Errorf("the fixture %s is left out: %v, want %v", x.name, got, want)
				}
			}
		})
	}
}

// TestSourcesAreRead wants the rows the lists name and the rows read from the
// code to be the same, so a new way to write one shows here.
func TestSourcesAreRead(t *testing.T) {
	graphs, _ := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])
	root := filepath.Join("..", "..")

	var listed, read []string

	files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(harness), "runcheck", "rows", "terraform", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}

	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}

		for _, m := range regexp.MustCompile(lifecycleTest+`/([^/\n]+)`).FindAllStringSubmatch(string(b), -1) {
			listed = append(listed, m[1])
		}
	}

	both := 0

	for _, x := range s.fixtures {
		read = append(read, x.name)

		if x.both {
			both++
		}
	}

	if listed, read = sorted(listed), sorted(read); !slices.Equal(listed, read) {
		t.Errorf("the lists have the fixtures %v, the code %v", listed, read)
	}

	if both == 0 || both == len(s.fixtures) {
		t.Errorf("%d of %d fixtures run in process, want some", both, len(s.fixtures))
	}

	for name := range s.known {
		if len(s.states) > 0 && strings.HasPrefix(name, "aws/s3") && s.states["aws/s3"] != "aws/s3" {
			t.Errorf("the state rows of aws/s3 belong to %q", s.states["aws/s3"])
		}
	}

	for _, want := range []string{"messagequeue", "storage"} {
		if !s.compat[want] {
			t.Errorf("the compat page has a cell of %s, read %v", want, s.compat)
		}
	}
}

// TestSkipMutations: the tests that prove the guards run when a change touches
// what they prove.
func TestSkipMutations(t *testing.T) {
	for file, skipped := range map[string]bool{
		"providers/aws/sns/sns.go": true, "docs/guide.md": true, "internal/memstore/memstore.go": true,
		"internal/archguard/packages_test.go": false, "internal/servetest/binary.go": false, "cmd/cloudemu/main.go": false,
		".github/workflows/ci.yml": false, ".github/scripts/x.sh": false, "internal/ciselect/plan.go": false, "go.mod": false,
	} {
		if got := skipMutations([]change{{file: "docs/a.md"}, {file: file}}) != ""; got != skipped {
			t.Errorf("a change of %s leaves the mutation tests out: %v, want %v", file, got, skipped)
		}
	}

	root := filepath.Join("..", "..")

	// Another package with such tests has to be named, or its change skips them.
	for _, dir := range []string{"internal", "cmd", "server", "providers", "services", "features"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, "_test.go") {
				return err
			}

			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}

			rel, _ := filepath.Rel(root, filepath.Dir(p))
			if regexp.MustCompile(`(?m)^func Test\w*Catches\(`).Match(b) && !slices.Contains(append(mutationTests(), harness), filepath.ToSlash(rel)) {
				t.Errorf("%s has a mutation test: add its package to mutationTests", p)
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
