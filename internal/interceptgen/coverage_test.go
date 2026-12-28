package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/driverscan"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestInterceptgenFailsClosed: a method or package the chain cannot cover is
// an error that names it, unless a marker with a reason lists it.
func TestInterceptgenFailsClosed(t *testing.T) {
	cases := []struct{ fixture, detail string }{
		{"noctx", "Mock.RegisterHandler"},
		{"nochain", "no context-first method"},
		{"stalemark", "remove //cloudemu:nointercept"},
		{"marknoreason", "needs a reason"},
	}

	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			src, err := generate(target{dir: fixture(t, tc.fixture), service: tc.fixture})
			if err == nil {
				t.Fatalf("generate accepted the package, want an error naming %q", tc.detail)
			}

			if !strings.Contains(err.Error(), tc.detail) || !strings.Contains(err.Error(), tc.fixture) {
				t.Errorf("error %q does not name %q and the package", err, tc.detail)
			}

			if strings.Contains(err.Error(), "SetClock") {
				t.Errorf("error %q names SetClock, which is in no driver interface", err)
			}

			if src != nil {
				t.Errorf("source returned with the error")
			}
		})
	}

	if src, err := generate(target{dir: fixture(t, "marked"), service: "marked"}); err != nil || src != nil {
		t.Errorf("generate(marked) = %q, %v; want nothing", src, err)
	}
}

// TestInterceptgenPlacesEveryMockField: a factory field backed by a mock of
// another directory under providers/ gets its API, which later runs keep, and
// a mock field the generator cannot place is an error.
func TestInterceptgenPlacesEveryMockField(t *testing.T) {
	root := t.TempDir()

	const imports = `package aws

import (
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	"github.com/stackshy/cloudemu/v2/services/engine"
	qdriver "github.com/stackshy/cloudemu/v2/services/queue/driver"
)

`

	write(t, root, "providers/aws/aws.go", imports+"type Provider struct {\n\tOCM *ocm.Mock\n\tEngine *engine.Engine\n}\n")

	for _, prov := range []string{"azure", "gcp", "oci"} {
		write(t, root, "providers/"+prov+"/"+prov+".go", "package "+prov+"\n\ntype Provider struct{}\n")
	}

	write(t, root, "docs/coverage/coverage.json", `[]`)
	write(t, root, "providers/openshift/ocm/ocm.go", `package ocm

import "context"

type Mock struct{}

func (m *Mock) GetCluster(ctx context.Context, id string) error { return nil }
`)

	for run := range 2 {
		if written, removed, err := runRepo(root); err != nil || written != 1 || removed != 0 {
			t.Fatalf("run %d = %d written, %d removed, %v; want 1, 0, nil", run, written, removed, err)
		}

		if _, err := os.Stat(filepath.Join(root, "providers/openshift/ocm", genFile)); err != nil {
			t.Fatalf("run %d: OCM has no API: %v", run, err)
		}
	}

	for name, tc := range map[string]struct{ decl, field string }{
		"mock outside providers": {"type Provider struct {\n\tEngine *engine.Mock\n}\n", "Provider.Engine"},
		"API outside providers":  {"type Provider struct {\n\tEngine *engine.API\n}\n", "Provider.Engine"},
		"embedded mock":          {"type Provider struct {\n\t*ocm.Mock\n}\n", "Provider.Mock"},
		"driver set from a local": {
			"type Provider struct {\n\tQueue qdriver.Queue\n}\n\n" +
				"func New() *Provider {\n\tp := &Provider{}\n\tq := ocm.New()\n\tp.Queue = q\n\n\treturn p\n}\n",
			"Provider.Queue",
		},
	} {
		t.Run(name, func(t *testing.T) {
			write(t, root, "providers/aws/aws.go", imports+tc.decl)

			_, err := collectTargets(root)
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("collectTargets = %v, want an error naming %s", err, tc.field)
			}
		})
	}
}

// deferralID finds the Deferrals row a marker's reason names.
var deferralID = regexp.MustCompile(`\b(?:[A-Z]\d+-)?def-[a-z0-9-]+`) //nolint:gochecknoglobals // compiled once

// TestInterceptgenExceptionsAreDeferred: a //cloudemu:nointercept reason that
// names a Deferrals row names a row internal/archguard/RULES.md still has, and the
// row names the package. So the row stays until every package it covers is on
// the chain.
func TestInterceptgenExceptionsAreDeferred(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}

	deferrals, err := servetest.Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	rows := map[string]string{}
	for _, d := range deferrals {
		rows[d.ID] = d.What
	}

	targets, err := collectTargets(root)
	if err != nil {
		t.Fatal(err)
	}

	for _, tg := range targets {
		dir := rel(root, tg.dir)

		for _, mk := range noInterceptMarkers(t, tg.dir) {
			for _, id := range deferralID.FindAllString(mk.Arg, -1) {
				if what, ok := rows[id]; !ok {
					t.Errorf("%s/%s:%d: the marker names %s, which is not in the Deferrals table", dir, mk.File, mk.Line, id)
				} else if !strings.Contains(what, "`"+dir+"`") {
					t.Errorf("%s/%s:%d: Deferrals row %s does not name `%s`", dir, mk.File, mk.Line, id, dir)
				}
			}
		}
	}
}

func noInterceptMarkers(t *testing.T, dir string) []driverscan.Marker {
	t.Helper()

	onMock, err := driverscan.MockMarkers(dir)
	if err != nil {
		t.Fatal(err)
	}

	onMethods, err := driverscan.MethodMarkers(dir)
	if err != nil {
		t.Fatal(err)
	}

	var out []driverscan.Marker

	for _, mk := range append(onMock, onMethods...) {
		if mk.Kind == driverscan.MarkerNoIntercept {
			out = append(out, mk)
		}
	}

	return out
}
