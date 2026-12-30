package gcp_test

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	crmdriver "github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	containerAnswers = "testdata/container_answers.golden"
	missingProject   = "never-created"
	deletedProject   = "deleted-project"
)

// containerServer returns the server serve builds, with one project pending
// deletion that owns a bucket.
func containerServer(t *testing.T) (*server.Server, string) {
	t.Helper()

	p := cloudemu.NewGCP()

	created, err := p.ResourceManager.CreateProject(t.Context(), &crmdriver.CreateProjectInput{ID: deletedProject})
	if err != nil {
		t.Fatal(err)
	}

	ctx := scope.WithProject(t.Context(), deletedProject)
	if err := p.GCS.CreateBucket(ctx, "deleted-bucket"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ResourceManager.DeleteProject(t.Context(), deletedProject); err != nil {
		t.Fatal(err)
	}

	d := gcpserver.DriversFrom(p)
	d.K8sAPI = goldenDrivers().K8sAPI

	return gcpserver.New(d), created.Number
}

// apiRequests returns one request of every handler that serves a path below a
// project, taken from the routing golden.
func apiRequests(t *testing.T) map[string]string {
	t.Helper()

	rows, err := servetest.ReadRoutingGolden("testdata/routing_golden.txt")
	if err != nil {
		t.Fatal(err)
	}

	out := map[string]string{}

	for i := range rows {
		row := &rows[i]
		if _, seen := out[row.Winner]; seen || row.Host != "" && row.Host != "-" || !strings.Contains(row.Target, "/projects/demo/") {
			continue
		}

		out[row.Winner] = row.Method + " " + row.Target
	}

	return out
}

// TestContainerAnswers pins what each API answers in a project that was never
// created and in one pending deletion, and which Resource Manager calls still
// answer there.
func TestContainerAnswers(t *testing.T) {
	srv, number := containerServer(t)

	var b strings.Builder

	b.WriteString("# What each API answers in a project that does not exist or is pending deletion.\n" +
		"# go test ./server/gcp -run TestContainerAnswers -update rewrites it.\n")

	answer := func(method, target string) {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(method, target, http.NoBody))

		body := strings.Join(strings.Fields(w.Body.String()), " ")
		if w.Code == http.StatusOK { // a state the check must let through
			body = "-"
		}

		fmt.Fprintf(&b, "%s %s\n  %d %s\n", method, target, w.Code, strings.ReplaceAll(body, number, "<number>"))
	}

	requests := apiRequests(t)
	for _, handler := range slices.Sorted(maps.Keys(requests)) {
		method, target, _ := strings.Cut(requests[handler], " ")

		fmt.Fprintf(&b, "\n%s\n", handler)

		for _, project := range []string{missingProject, deletedProject} {
			answer(method, strings.Replace(target, "/projects/demo/", "/projects/"+project+"/", 1))
		}
	}

	b.WriteString("\nbuckets\n")

	for _, target := range []string{"/storage/v1/b?project=" + missingProject, "/storage/v1/b?project=" + deletedProject,
		"/storage/v1/b/deleted-bucket", "/storage/v1/b/deleted-bucket/o"} {
		answer(http.MethodGet, target)
	}

	b.WriteString("\nResource Manager: get, list and undelete answer for the project themselves\n")

	for _, target := range []string{
		"GET /v3/projects/" + missingProject, "GET /v3/projects/" + deletedProject, "GET /v1/projects/" + deletedProject,
		"GET /v3/projects:search", "GET /v1/projects",
		"POST /v3/projects/" + missingProject + ":getIamPolicy", "POST /v3/projects/" + deletedProject + ":getIamPolicy",
		"POST /v3/projects/" + missingProject + ":undelete", "POST /v3/projects/" + deletedProject + ":undelete",
	} {
		method, path, _ := strings.Cut(target, " ")
		answer(method, path)
	}

	if *updateRoutingGolden {
		if err := os.WriteFile(containerAnswers, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(containerAnswers)
	if err != nil {
		t.Fatal(err)
	}

	got, old := strings.Split(b.String(), "\n"), strings.Split(string(want), "\n")
	for i := range max(len(got), len(old)) {
		g, o := cmp.Or(at(got, i), "(none)"), cmp.Or(at(old, i), "(none)")
		if g != o {
			t.Fatalf("line %d:\n got %s\nwant %s", i+1, g, o)
		}
	}
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}

	return ""
}
