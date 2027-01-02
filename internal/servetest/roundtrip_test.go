//go:build unix

package servetest

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

// fakeServer is the state of a fake instance: one value per row name.
type fakeServer struct {
	mu     sync.Mutex
	state  map[string]string
	sticky map[string]bool // rows a broken reset keeps
	trips  []string        // modes of the round trips, in order
	made   []string        // rows created, in order
}

func newFakeServer() *fakeServer {
	return &fakeServer{state: map[string]string{}, sticky: map[string]bool{}}
}

type fakeStand struct {
	srv *fakeServer
	e   *Env
}

func (f *fakeStand) env() *Env { return f.e }

func (f *fakeStand) roundTrip(_ context.Context, m Mode, hygiene func()) error {
	f.srv.mu.Lock()
	f.srv.trips = append(f.srv.trips, m.String())
	saved := maps.Clone(f.srv.state)

	for k := range f.srv.state {
		if !f.srv.sticky[k] {
			delete(f.srv.state, k)
		}
	}
	f.srv.mu.Unlock()

	if m == ModeAdminRestore || m == ModeRewind {
		hygiene()
	}

	f.srv.mu.Lock()
	f.srv.state = saved
	f.srv.mu.Unlock()

	return nil
}

// fakeCase is a row that stores its name on the fake server.
func fakeCase(srv *fakeServer, name string) Case {
	return Case{
		Name: name,
		Create: func(context.Context, *Env) (Ref, error) {
			srv.mu.Lock()
			defer srv.mu.Unlock()

			srv.state[name] = "v-" + name
			srv.made = append(srv.made, name)

			return Ref{"name": name}, nil
		},
		Read: func(_ context.Context, _ *Env, r Ref) (Observed, error) {
			srv.mu.Lock()
			defer srv.mu.Unlock()

			v, ok := srv.state[r["name"]]
			if !ok {
				return nil, ErrNotFound
			}

			return Observed{"value": v}, nil
		},
		Want: Observed{"value": "v-" + name},
	}
}

func fakeRunner(t *testing.T, srv *fakeServer, cases []Case, modes []Mode, pattern string) *runner {
	t.Helper()

	r, err := newRunner(t.Name(), cases, modes, selection{run: pattern})
	if err != nil {
		t.Fatal(err)
	}

	r.start = func(_ *testing.T, m Mode, _ *group) stand {
		return &fakeStand{srv: srv, e: &Env{Mode: m}}
	}

	return r
}

func TestRoundTripModeOrder(t *testing.T) {
	t.Setenv(envLeg, "") // the CI leg must not filter the runner's own rows

	srv := newFakeServer()
	r := fakeRunner(t, srv, []Case{fakeCase(srv, "aws/s3/a")},
		[]Mode{ModeCrash, ModeAdminRestore, ModeGraceful, ModeRewind, ModeCrash, ModeCrossProcessRestore}, "")

	r.run(t)

	want := []string{"admin-restore", "rewind", "cross-process-restore", "graceful", "crash"}
	if !slices.Equal(srv.trips, want) {
		t.Fatalf("round trips ran in order %v, want %v", srv.trips, want)
	}

	t.Setenv(envImage, "")

	if got := defaultModes(); !slices.Equal(got, []Mode{ModeAdminRestore, ModeRewind, ModeCrossProcessRestore, ModeGraceful, ModeCrash}) {
		t.Fatalf("binary default modes = %v", got)
	}

	t.Setenv(envImage, "cloudemu:test")
	t.Setenv(envDockerModes, "")

	if got := defaultModes(); !slices.Equal(got, []Mode{ModeAdminRestore, ModeCrash, ModeVolume}) {
		t.Fatalf("Docker default modes = %v", got)
	}

	t.Setenv(envDockerModes, dockerModesAll)

	if got := defaultModes(); len(got) != 6 {
		t.Fatalf("CLOUDEMU_DOCKER_MODES=all modes = %v, want all six", got)
	}
}

func TestRoundTripResetHygiene(t *testing.T) {
	srv := newFakeServer()
	srv.sticky["aws/s3/sticky"] = true

	clean, sticky := fakeCase(srv, "aws/s3/clean"), fakeCase(srv, "aws/s3/sticky")

	broken := fakeCase(srv, "aws/s3/broken")
	broken.Read = func(context.Context, *Env, Ref) (Observed, error) { return nil, errors.New("boom") }

	rows := []*row{{c: clean}, {c: sticky}, {c: broken}}
	e := &Env{Mode: ModeAdminRestore}

	prepare(t.Context(), e, rows)

	if rows[2].err == nil || !strings.Contains(rows[2].err.Error(), "read after create: boom") {
		t.Fatalf("row whose first read fails: err = %v", rows[2].err)
	}

	st := &fakeStand{srv: srv, e: e}
	if err := st.roundTrip(t.Context(), ModeAdminRestore, func() { hygiene(t.Context(), e, rows) }); err != nil {
		t.Fatal(err)
	}

	if err := verifyRow(t.Context(), e, rows[0], nil); err != nil {
		t.Fatalf("clean row: %v", err)
	}

	if err := verifyRow(t.Context(), e, rows[1], nil); !errors.Is(err, errNotGone) {
		t.Fatalf("row the reset kept: err = %v, want %v", err, errNotGone)
	}

	// A read that changes across the round trip fails with the key.
	srv.state["aws/s3/clean"] = "other"
	if err := verifyRow(t.Context(), e, rows[0], nil); !errors.Is(err, errChanged) || !strings.Contains(err.Error(), "value:") {
		t.Fatalf("changed row: err = %v", err)
	}

	// A field wrong on every read fails at the first read, before the round
	// trip can only compare it with itself.
	wrong, missing := fakeCase(srv, "aws/s3/wrong"), fakeCase(srv, "aws/s3/missing")
	wrong.Want = Observed{"value": "what Create sent"}
	missing.Want = Observed{"value": "v-aws/s3/missing", "size": "3"}
	written := []*row{{c: wrong}, {c: missing}}

	prepare(t.Context(), e, written)

	for i, want := range []string{`value: "v-aws/s3/wrong", want "what Create sent"`, `size: missing, want "3"`} {
		if err := written[i].err; !errors.Is(err, errNotWritten) || !strings.Contains(err.Error(), want) {
			t.Fatalf("row %s: err = %v, want %v with %q", written[i].c.Name, err, errNotWritten, want)
		}
	}

	if err := verifyRow(t.Context(), e, written[0], nil); !errors.Is(err, errNotWritten) {
		t.Fatalf("verifyRow of a row whose first read is not what Create wrote: err = %v", err)
	}

	// A round-trip failure reaches every row.
	srv.state["aws/s3/clean"] = "v-aws/s3/clean"
	if err := verifyRow(t.Context(), e, rows[0], errRoundTrip); !errors.Is(err, errRoundTrip) {
		t.Fatalf("round-trip failure: err = %v", err)
	}
}

func TestRoundTripCrashBarrier(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	since := time.Now()

	var last time.Time

	done := make(chan struct{})

	go func() {
		defer close(done)

		for i := range 3 {
			time.Sleep(60 * time.Millisecond)

			if err := os.WriteFile(path, []byte{byte(i)}, 0o600); err != nil {
				t.Error(err)

				return
			}

			fi, err := os.Stat(path)
			if err != nil {
				t.Error(err)

				return
			}

			last = fi.ModTime()
		}
	}()

	if err := waitSaved(path, since, 5*time.Second); err != nil {
		t.Fatal(err)
	}

	<-done

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	if !fi.ModTime().Equal(last) {
		t.Fatalf("barrier returned at mtime %v before the last save %v", fi.ModTime(), last)
	}

	// A file written before since never satisfies the barrier.
	stale := filepath.Join(t.TempDir(), "stale.json")
	if err := os.WriteFile(stale, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := waitSaved(stale, time.Now().Add(time.Hour), 300*time.Millisecond); !errors.Is(err, errRoundTrip) {
		t.Fatalf("stale file: err = %v, want a timeout", err)
	}

	if err := waitSaved("", since, time.Second); !errors.Is(err, errRoundTrip) {
		t.Fatalf("no state file: err = %v", err)
	}
}

func TestRoundTripDuplicateNames(t *testing.T) {
	srv := newFakeServer()
	noWant := fakeCase(srv, "aws/s3/w")
	noWant.Want = nil

	for _, tc := range []struct {
		name  string
		cases []Case
		want  string
	}{
		{"duplicate", []Case{fakeCase(srv, "aws/s3/a"), fakeCase(srv, "aws/s3/a")}, `duplicate row name "aws/s3/a"`},
		{"no-cloud", []Case{fakeCase(srv, "serve/s3/a")}, "names no cloud"},
		{"one-segment", []Case{fakeCase(srv, "aws")}, "want <cloud>/<service>/<resource>"},
		{"k8s-without-clouds", []Case{fakeCase(srv, "k8s/deployment")}, "name the listeners it needs"},
		{"no-read", []Case{{Name: "aws/s3/x", Create: fakeCase(srv, "aws/s3/x").Create}}, "Create and Read are required"},
		{"no-want", []Case{noWant}, `row "aws/s3/w": Want lists no value Create wrote`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newRunner(t.Name(), tc.cases, nil, selection{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRoundTripRunSelection(t *testing.T) {
	t.Setenv(envLeg, "") // the CI leg must not filter the runner's own rows

	names := []string{"aws/s3/bucket", "aws/iam/role", "aws/eks/cluster+configmap", "gcp/gcs/bucket+object", "k8s/deployment", "oci/vcn"}
	path := func(mode, name string) []string {
		return slices.Concat([]string{"TestServeStateRoundTrip", mode}, strings.Split(name, "/"))
	}

	for _, tc := range []struct {
		pattern string
		want    []string
	}{
		{"", names},
		{"TestServeStateRoundTrip", names},
		{"TestServeStateRoundTrip//aws/s3/bucket", []string{"aws/s3/bucket"}},
		{"TestServeStateRoundTrip/crash/aws/", []string{"aws/s3/bucket", "aws/iam/role", "aws/eks/cluster+configmap"}},
		{"TestServeStateRoundTrip//(gcp|k8s|openshift)/|TestServeStateRoundTrip//aws/eks/", []string{
			"aws/eks/cluster+configmap", "gcp/gcs/bucket+object", "k8s/deployment",
		}},
		{"TestServeStateRoundTrip//(aws|oci)/", []string{"aws/s3/bucket", "aws/iam/role", "aws/eks/cluster+configmap", "oci/vcn"}},
		{`TestServeStateRoundTrip//aws/eks/cluster\+configmap$`, []string{"aws/eks/cluster+configmap"}},
		{"TestServeStateRoundTrip/aws/s3", nil}, // aws against the mode level selects nothing
		{"TestOther", nil},
	} {
		sel, err := rowset.Compile(tc.pattern)
		if err != nil {
			t.Fatal(err)
		}

		var got []string

		for _, n := range names {
			if sel.Selects(path("crash", n)) {
				got = append(got, n)
			}
		}

		if !slices.Equal(got, tc.want) {
			t.Errorf("pattern %q selects %v, want %v", tc.pattern, got, tc.want)
		}
	}

	left, err := rowset.Compile("^TestServeStateRoundTrip$/.*/^aws$/^(s3|eks)$|^TestOther$")
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]bool{"aws/s3/bucket": true, "aws/eks/cluster+configmap": true, "aws/iam/role": false, "gcp/gcs/bucket+object": false} {
		if got := left.LeavesOut(path("crash", name)); got != want {
			t.Errorf("-skip leaves %s out: %v, want %v", name, got, want)
		}
	}

	if left.LeavesOut([]string{"TestServeStateRoundTrip", "crash", "aws"}) {
		t.Error("-skip of rows leaves out the test above them")
	}

	// The runner creates only the selected rows.
	srv := newFakeServer()

	cases := make([]Case, 0, len(names))
	for _, n := range names {
		c := fakeCase(srv, n)
		if strings.HasPrefix(n, "k8s/") {
			c.Clouds = []Cloud{AWS, K8s}
		}

		cases = append(cases, c)
	}

	r := fakeRunner(t, srv, cases, []Mode{ModeAdminRestore}, t.Name()+"/admin-restore/aws/iam/")
	r.run(t)

	if !slices.Equal(srv.made, []string{"aws/iam/role"}) {
		t.Fatalf("created %v, want only aws/iam/role", srv.made)
	}
}

func TestRoundTripPlanGroupsByLegAndFlags(t *testing.T) {
	srv := newFakeServer()
	t.Setenv(envLeg, "")

	a := fakeCase(srv, "aws/s3/a")
	b := fakeCase(srv, "aws/s3/b")
	b.Flags = []string{"--b", "--a"}
	c := fakeCase(srv, "aws/s3/c")
	c.Flags = []string{"--a", "--b"}
	d := fakeCase(srv, "k8s/deployment")
	d.Clouds = []Cloud{AWS, K8s}
	e := fakeCase(srv, "oci/vcn")
	limited := fakeCase(srv, "aws/s3/limited")
	limited.Modes = []Mode{ModeCrash}

	r := fakeRunner(t, srv, []Case{a, b, c, d, e, limited}, []Mode{ModeAdminRestore}, "")

	groups, otherLeg := r.plan(ModeAdminRestore)
	if len(otherLeg) != 0 || len(groups) != 3 {
		t.Fatalf("plan = %d groups, %d other-leg rows; want 3 groups", len(groups), len(otherLeg))
	}

	if got := len(groups[1].rows); got != 2 || !slices.Equal(groups[1].flags, []string{"--a", "--b"}) {
		t.Fatalf("rows with the same sorted flags: %d rows, flags %v", got, groups[1].flags)
	}

	if groups[2].leg != LegOther || !slices.Equal(groups[2].clouds, []Cloud{AWS, K8s, OCI}) {
		t.Fatalf("other leg group: leg %s clouds %v", groups[2].leg, groups[2].clouds)
	}

	tls := fakeCase(srv, "azure/blob/default-cert")
	tls.DefaultTLS = true
	plain := fakeCase(srv, "azure/blob/container")

	groups, _ = fakeRunner(t, srv, []Case{tls, plain}, []Mode{ModeAdminRestore}, "").plan(ModeAdminRestore)
	if len(groups) != 2 || !groups[0].defaultTLS || groups[1].defaultTLS {
		t.Fatalf("a DefaultTLS row must get its own instance: %d groups", len(groups))
	}

	auth := fakeCase(srv, "aws/sts/session")
	auth.EnforceAuth = true

	groups, _ = fakeRunner(t, srv, []Case{a, auth}, []Mode{ModeAdminRestore}, "").plan(ModeAdminRestore)
	if len(groups) != 2 || groups[0].enforceAuth || !groups[1].enforceAuth {
		t.Fatalf("an EnforceAuth row must get its own instance: %d groups", len(groups))
	}

	if shared, _ := sharedRows([]Case{a, auth}); len(shared) != 1 || shared[0].Name != a.Name {
		t.Fatalf("shared rows = %d, want only %s", len(shared), a.Name)
	}

	t.Setenv(envLeg, string(LegOther))

	groups, otherLeg = r.plan(ModeCrash)
	if len(groups) != 1 || len(otherLeg) != 4 {
		t.Fatalf("CLOUDEMU_LEG=other: %d groups, %d other-leg rows; want 1 and 4 (limited row included)", len(groups), len(otherLeg))
	}
}

func TestRoundTripFlagValue(t *testing.T) {
	flags := []string{"--a", "x", "--project-id=p1", "--azure-subscription", "s1"}

	for name, want := range map[string]string{"--project-id": "p1", "--azure-subscription": "s1", "--missing": ""} {
		if got := flagValue(flags, name); got != want {
			t.Errorf("flagValue(%s) = %q, want %q", name, got, want)
		}
	}
}

func TestRoundTripSnapshotSegments(t *testing.T) {
	before := `{"format":"cloudemu-snapshot","formatVersion":8,"meta":{"name":"a"},"idCounter":4,` +
		`"kubernetes":{"c1":{"b":[2,1]}},"providers":{` +
		`"aws":{"iam":{"state":{"roles":[]}}},` +
		`"aws@us-east-1":{"s3":{"state":{"buckets":[{"n":"x"},{"n":"y"}]}}},` +
		`"gcp":{"gcs":{"state":{}}}},"end":{"sha256":"a"}}`
	after := `{"format":"cloudemu-snapshot","formatVersion":8,"meta":{"name":"b"},"idCounter":9,` +
		`"kubernetes":{"c1":{"b":[1,2]}},"providers":{` +
		`"aws":{"iam":{"state":{"roles":[]}}},` +
		`"aws@us-east-1":{"s3":{"state":{"buckets":[{"n":"y"},{"n":"x"}]}}},` +
		`"gcp":{"gcs":{"state":{"buckets":["b"]},"bodies":["c"]}}},"end":{"sha256":"b"}}`

	was, err := snapshotSegments([]byte(before))
	if err != nil {
		t.Fatal(err)
	}

	now, err := snapshotSegments([]byte(after))
	if err != nil {
		t.Fatal(err)
	}

	if got := slices.Sorted(maps.Keys(now)); !slices.Equal(got, []string{"aws/iam", "aws@<region>/s3", "gcp/gcs", "kubernetes"}) {
		t.Fatalf("keys %v", got)
	}

	for k, changed := range map[string]bool{"aws/iam": false, "aws@<region>/s3": false, "gcp/gcs": true, "kubernetes": false} {
		if (was[k] != now[k]) != changed {
			t.Errorf("%s: changed %v, want %v (a reorder, the id counter and meta are no change)", k, !changed, changed)
		}
	}
}
