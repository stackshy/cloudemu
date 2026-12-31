package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestPullRequest holds what a pull request runs: the tests and the legs of its own
// change, on at most a few machines, and never the race detector.
func TestPullRequest(t *testing.T) {
	graphs, contrib := repoGraphs(t)
	s := repoServices(t, graphs[len(graphs)-1])

	for name, tc := range map[string]struct {
		files             []string
		tests, left       []string
		legs, tf, modules []string
		image             []string
		compile           bool
	}{
		"service": {files: []string{"providers/aws/sns/sns.go"}, tests: []string{"providers/aws/sns", "server/aws/sns"}, left: []string{"providers/aws/s3"},
			legs: []string{"aws", "aws-state"}},
		"server-of-a-cloud": {files: []string{"server/azure/azure.go"}, tests: []string{"server/azure"}, left: []string{"server/aws", "providers/azure/vnet"}, legs: []string{"azure"}},
		"two-clouds":        {files: []string{"providers/gcp/gcp.go", "server/aws/aws.go"}, tests: []string{"server/aws"}, legs: []string{"aws", "gcp"}},
		"shared-store":      {files: []string{"internal/memstore/memstore.go"}, tests: []string{"internal/memstore"}, left: []string{"providers/aws/s3", "cmd/cloudemu"}, legs: []string{"aws"}},
		"few-importers":     {files: []string{"internal/pagination/pagination_test.go"}, tests: []string{"internal/pagination"}, left: []string{"providers/aws/s3"}},
		"cli":               {files: []string{"cmd/cloudemu/main.go"}, tests: []string{"cmd/cloudemu"}, legs: []string{"aws"}},
		"rows":              {files: []string{"internal/servetest/runcheck/rows/realuser-binary/gcp.txt"}, tests: []string{harness + "/runcheck"}, legs: []string{"gcp"}},
		"image-rows":        {files: []string{"internal/servetest/runcheck/rows/realuser-image/gcp.txt"}, image: []string{"gcp"}},
		"terraform-rows":    {files: []string{"internal/servetest/runcheck/rows/terraform/gcp.txt"}, tf: []string{"gcp"}, modules: []string{terraform}},
		"fixture":           {files: []string{"contrib/terraform/fixtures/gcp-core/main.tf"}, legs: []string{"aws"}, tf: []string{"gcp"}, modules: []string{terraform}},
		"terraform-test":    {files: []string{"contrib/terraform/lifecycle_test.go"}, legs: []string{"aws"}, tf: []string{awsServeLeg}, modules: []string{terraform}},
		"module":            {files: []string{"contrib/realengine/postgres/postgres.go"}, legs: []string{"aws"}, modules: []string{"realengine"}},
		"go-mod":            {files: []string{"go.mod"}, legs: []string{"aws"}, compile: true},
		"go-mod-service":    {files: []string{"go.mod", "providers/gcp/gcs/gcs.go"}, tests: []string{"providers/gcp/gcs"}, legs: []string{"gcp"}, compile: true},
		"module-sum":        {files: []string{"contrib/server/go.sum"}, legs: []string{"aws"}, modules: []string{"server"}, compile: true},
		"terraform-sum":     {files: []string{"contrib/terraform/go.sum"}, legs: []string{"aws"}, tf: []string{awsServeLeg}, modules: []string{terraform}, compile: true},
		"dockerfile":        {files: []string{"Dockerfile"}, legs: []string{"aws"}, image: []string{"aws"}},
		"workflow":          {files: []string{".github/workflows/ci.yml"}, legs: []string{"aws"}, left: []string{"providers/aws/s3"}},
		"other-workflow":    {files: []string{".github/workflows/release.yml"}},
		"selection":         {files: []string{"internal/ciselect/plan.go"}, tests: []string{"internal/ciselect"}, legs: []string{"aws"}},
		"unknown":           {files: []string{"somewhere/new.txt"}, legs: []string{"aws"}},
		"docker-command":    {files: []string{"README.md"}, image: []string{"other"}},
		"command-list":      {files: []string{servetest.DockerCommandsFile}, tests: []string{serveDir}, legs: []string{"aws"}, image: []string{"other"}},
		"docker-and-image":  {files: []string{"README.md", "Dockerfile"}, legs: []string{"aws"}, image: []string{"aws", "other"}},
		"page":              {files: []string{"docs/features.md"}, tests: documentReaders()},
	} {
		t.Run(name, func(t *testing.T) {
			var changes []change
			for _, f := range tc.files {
				changes = append(changes, change{file: f, edited: true, docker: f == "README.md"})
			}

			p := planOfChange(changes, graphs, contrib, s)

			for _, want := range append(tc.tests, guards) {
				if !slices.Contains(p.Tests, want) {
					t.Errorf("%s is not tested: %v", want, p.Tests)
				}
			}

			for _, not := range tc.left {
				if slices.Contains(p.Tests, not) {
					t.Errorf("%s is tested", not)
				}
			}

			if !slices.Equal(p.Legs, tc.legs) || !slices.Equal(p.Terraform, tc.tf) || !slices.Equal(p.Contrib, tc.modules) || !slices.Equal(p.ImageLegs, tc.image) || p.Compile != tc.compile {
				t.Errorf("legs %v, Terraform %v, modules %v, images %v and compile %v, want %+v", p.Legs, p.Terraform, p.Contrib, p.ImageLegs, p.Compile, tc)
			}

			for _, line := range []string{"race=false\n", "release=false\n", "shards=[1]\n"} {
				if got := p.outputs(); !strings.Contains(got, line) {
					t.Errorf("outputs lack %q:\n%s", line, got)
				}
			}
		})
	}
}

// TestServicesUnknown: when the lists of the services cannot be read, the change is
// still cut down to itself.
func TestServicesUnknown(t *testing.T) {
	graphs, contrib := repoGraphs(t)

	p := planOfChange([]change{{file: "providers/aws/sns/sns.go", edited: true}}, graphs, contrib, nil)
	if !slices.Contains(p.Tests, "providers/aws/sns") || slices.Contains(p.Tests, "providers/gcp/gcs") || !slices.Equal(p.Legs, []string{"aws"}) {
		t.Errorf("plan = %+v", p)
	}
}

// TestQueue: the merge queue runs Build and the guards for a change of code, and not
// what the pull request ran.
func TestQueue(t *testing.T) {
	for file, build := range map[string]string{"providers/aws/sns/sns.go": "true", "go.mod": "true", "docs/features.md": "false"} {
		p := guardsOnly([]change{{file: file, edited: true}})

		for _, line := range []string{"root=true\n", "tests=./" + guards + "\n", "binary=" + build + "\n", "program=false\n", "realuser=false\n", "contrib_compile=false\n",
			"compat=false\n", "image=false\n", "terraform_legs=[]\n", "contrib_server=false\n"} {
			if got := p.outputs(); !strings.Contains(got, line) {
				t.Errorf("%s: outputs lack %q:\n%s", file, line, got)
			}
		}

		if got := p.summary(1); !strings.Contains(got, "The pull request ran the tests") {
			t.Errorf("summary = %q", got)
		}
	}
}

// TestPrintWithoutTests: a plan without a test is a broken selection, not a green
// run.
func TestPrintWithoutTests(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	t.Setenv("GITHUB_OUTPUT", output)
	t.Setenv("GITHUB_STEP_SUMMARY", "")

	if err := (&plan{Code: true}).print(io.Discard, 1); !errors.Is(err, errEmpty) {
		t.Errorf("err = %v, want %v", err, errEmpty)
	}

	if _, err := os.Stat(output); err == nil {
		t.Error("a broken selection leaves an answer")
	}
}
