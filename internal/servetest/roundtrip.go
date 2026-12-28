//go:build unix

package servetest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ErrNotFound is what a row's Read returns, wrapped or not, once its resource
// is gone. The runner checks it after every reset.
var ErrNotFound = errors.New("servetest: not found")

// errRoundTrip and errSentinel describe failures of the round trip itself.
var (
	errRoundTrip  = errors.New("servetest: round trip")
	errSentinel   = errors.New("servetest: sentinel write")
	errRows       = errors.New("servetest: bad round-trip rows")
	errChanged    = errors.New("changed across the round trip")
	errNotGone    = errors.New("still readable after the reset, want not found")
	errNotWritten = errors.New("is not what Create wrote")
)

// Ref names what a row created (ids, names, URLs) for its later reads.
type Ref map[string]string

// Observed is what a row reads back: ids, timestamps and settings. The runner
// compares the read after the round trip with the read after Create, key by
// key.
type Observed map[string]string

// Env is what a row works with: the instance and the mode it runs in. The
// instance stays the same across restarts; build clients from it on every
// call, because a restart picks a new Azure certificate and HTTP client.
type Env struct {
	Inst *Instance
	Mode Mode
}

// Case is one state round-trip row.
type Case struct {
	Name   string   // "<cloud>/<service>/<resource>"; unique across every table; the first segment picks the leg
	Clouds []Cloud  // listeners the row needs; nil means the cloud of its first segment (k8s and openshift rows name theirs)
	Flags  []string // serve flags; rows of one leg with the same sorted flags share an instance
	Modes  []Mode   // nil means every mode; a base commit may limit a row to the modes that pass today
	Gap    *Gap

	// DefaultTLS starts the Azure listener with serve's own certificate
	// (WithDefaultTLS); such rows share an instance only with each other.
	DefaultTLS bool

	// EnforceAuth starts serve with --enforce-auth and a fixed admin token;
	// such rows share an instance only with each other.
	EnforceAuth bool

	Create func(ctx context.Context, e *Env) (Ref, error)
	Read   func(ctx context.Context, e *Env, r Ref) (Observed, error) // ErrNotFound when gone
	Check  func(ctx context.Context, e *Env, r Ref) error             // optional, after the round trip

	// Want is what Create wrote, key by key as Read reports it: names, tags,
	// settings and content, not what the server fills in. The read after
	// Create must return each value, so a field that is wrong on every read
	// fails the row; the round trip alone compares a read only with another.
	Want Observed
}

const (
	envDockerModes    = "CLOUDEMU_DOCKER_MODES"
	dockerModesAll    = "all"
	roundTripSnapshot = "servetest-roundtrip"
	sentinelName      = "servetest-sentinel"
	defaultProject    = "cloudemu-local"
	defaultSubID      = "00000000-0000-0000-0000-000000000000"
	tenancyOCID       = "ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy" // config.DefaultTenancyOCID
	minNameSegments   = 2
)

// roundTripAdminToken is the admin token of the EnforceAuth rows. It is fixed
// because the volume mode cannot read a generated one.
const roundTripAdminToken = "servetest-admin-token"

// Run runs every row through every mode: per mode, one subtest
// <mode>/<Case.Name> per row. Without modes it runs the five non-Docker modes
// in binary mode, and AdminRestore, Crash and Volume in Docker mode
// (CLOUDEMU_DOCKER_MODES=all: all six). Per mode and per leg and flag set it
// starts one instance with every listener those rows need, creates and reads
// every row, makes one round trip, then reads each row again and compares,
// through Expect with the row's gap for the mode. It creates only the rows the
// -run pattern selects.
func Run(t *testing.T, cases []Case, modes ...Mode) {
	t.Helper()

	r, err := newRunner(t.Name(), cases, modes, runPattern())
	if err != nil {
		t.Fatalf("servetest: %v", err)
	}

	r.parallel = true
	r.run(t)
}

// RunOn runs the rows like Run on the image of kind: ImageEngines runs every
// row on CLOUDEMU_ENGINES_IMAGE in the Docker modes, the same as Run does on
// CLOUDEMU_IMAGE. In binary mode the test skips with
// servetest-skip(other-mode), and an engines run without
// CLOUDEMU_ENGINES_IMAGE skips with servetest-skip(tool-missing).
func RunOn(t *testing.T, kind string, cases []Case, modes ...Mode) {
	t.Helper()

	dockerImage(t, kind)

	r, err := newRunner(t.Name(), cases, modes, runPattern())
	if err != nil {
		t.Fatalf("servetest: %v", err)
	}

	r.start = func(t *testing.T, m Mode, g *group) stand {
		t.Helper()

		return startStand(t, m, g, WithImage(kind))
	}
	r.parallel = true
	r.run(t)
}

// stand is one running instance as the runner sees it.
type stand interface {
	env() *Env
	// roundTrip carries the state across mode m. hygiene runs right after a
	// reset, in the modes that reset.
	roundTrip(ctx context.Context, m Mode, hygiene func()) error
}

type runner struct {
	prefix []string // the test's own name elements
	cases  []Case
	modes  []Mode
	sel    selector
	start  func(t *testing.T, m Mode, g *group) stand
	// parallel runs the modes side by side: each mode starts servers of its
	// own, with their own ports and home, so no mode sees another one's state.
	parallel bool
}

type group struct {
	leg         Leg
	flags       []string
	defaultTLS  bool
	enforceAuth bool
	clouds      []Cloud
	rows        []*row
}

type row struct {
	c     Case
	ref   Ref
	first Observed
	err   error // create, first read or reset hygiene
}

func newRunner(testName string, cases []Case, modes []Mode, pattern string) (*runner, error) {
	if err := validateCases(cases); err != nil {
		return nil, err
	}

	if len(modes) == 0 {
		modes = defaultModes()
	}

	modes = slices.Clone(modes)
	slices.Sort(modes)

	sel, err := newSelector(pattern)
	if err != nil {
		return nil, err
	}

	return &runner{
		prefix: strings.Split(testName, "/"),
		cases:  cases,
		modes:  slices.Compact(modes),
		sel:    sel,
		start: func(t *testing.T, m Mode, g *group) stand {
			t.Helper()

			return startStand(t, m, g)
		},
	}, nil
}

func validateCases(cases []Case) error {
	seen := map[string]bool{}

	var errs []error

	for i := range cases {
		c := &cases[i]
		if seen[c.Name] {
			errs = append(errs, fmt.Errorf("%w: duplicate row name %q", errRows, c.Name))
		}

		seen[c.Name] = true

		if strings.Count(c.Name, "/") < minNameSegments-1 || slices.Contains(strings.Split(c.Name, "/"), "") {
			errs = append(errs, fmt.Errorf("%w: row %q: want <cloud>/<service>/<resource>", errRows, c.Name))
		}

		if _, clouds, err := rowLeg(c.Name); err != nil {
			errs = append(errs, err)
		} else if len(clouds) == 0 && len(c.Clouds) == 0 {
			errs = append(errs, fmt.Errorf("%w: row %q: name the listeners it needs in Clouds", errRows, c.Name))
		}

		errs = append(errs, validateFuncs(c)...)
	}

	return errors.Join(errs...)
}

// validateFuncs wants Create and Read, and a Want for the first read.
func validateFuncs(c *Case) []error {
	var errs []error

	if c.Create == nil || c.Read == nil {
		errs = append(errs, fmt.Errorf("%w: row %q: Create and Read are required", errRows, c.Name))
	}

	if len(c.Want) == 0 {
		errs = append(errs, fmt.Errorf("%w: row %q: Want lists no value Create wrote", errRows, c.Name))
	}

	return errs
}

// rowLeg maps the first segment of a row name to its CI leg and the listener
// it needs by default.
func rowLeg(name string) (Leg, []Cloud, error) {
	first, _, _ := strings.Cut(name, "/")

	switch first {
	case "aws":
		return LegAWSState, []Cloud{AWS}, nil
	case "azure":
		return LegAzure, []Cloud{Azure}, nil
	case "gcp":
		return LegGCP, []Cloud{GCP}, nil
	case "oci":
		return LegOther, []Cloud{OCI}, nil
	case "k8s", "openshift":
		return LegOther, nil, nil
	default:
		return "", nil, fmt.Errorf("%w: row %q: the first segment names no cloud (aws, azure, gcp, oci, k8s, openshift)",
			errRows, name)
	}
}

// defaultModes is the mode list of the current backend.
func defaultModes() []Mode {
	switch {
	case os.Getenv(envImage) == "":
		return []Mode{ModeAdminRestore, ModeRewind, ModeCrossProcessRestore, ModeGraceful, ModeCrash}
	case os.Getenv(envDockerModes) == dockerModesAll:
		return []Mode{ModeAdminRestore, ModeRewind, ModeCrossProcessRestore, ModeGraceful, ModeCrash, ModeVolume}
	default:
		return []Mode{ModeAdminRestore, ModeCrash, ModeVolume}
	}
}

func (r *runner) run(t *testing.T) {
	t.Helper()

	jobLeg(t)

	for _, m := range r.modes {
		t.Run(m.String(), func(t *testing.T) {
			if r.parallel {
				t.Parallel()
			}

			r.runMode(t, m)
		})
	}
}

func (r *runner) runMode(t *testing.T, m Mode) {
	t.Helper()

	groups, otherLeg := r.plan(m)
	if len(groups) == 0 && len(otherLeg) == 0 {
		return
	}

	if m == ModeVolume && os.Getenv(envImage) == "" {
		skipf(t, markerOtherMode, "mode %s needs the Docker image (%s)", m, envImage)
	}

	for i := range otherLeg {
		name := otherLeg[i].Name
		t.Run(name, func(t *testing.T) {
			leg, _, _ := rowLeg(name)
			skipf(t, markerOtherLeg, "leg %s, this job runs %s", leg, os.Getenv(envLeg))
		})
	}

	for _, g := range groups {
		r.runGroup(t, m, g)
	}
}

// plan picks the rows of mode m that the -run pattern selects and groups them
// by leg and flag set. Rows of another CI leg come back on their own.
func (r *runner) plan(m Mode) (groups []*group, otherLeg []Case) {
	byKey := map[string]*group{}
	wantLeg := Leg(os.Getenv(envLeg))

	for i := range r.cases {
		c := &r.cases[i]
		if !r.wants(m, c) {
			continue
		}

		leg, clouds, _ := rowLeg(c.Name)
		if wantLeg != "" && leg != wantLeg {
			otherLeg = append(otherLeg, *c)

			continue
		}

		flags := slices.Clone(c.Flags)
		slices.Sort(flags)
		key := string(leg) + "\x00" + strconv.FormatBool(c.DefaultTLS) + "\x00" + strconv.FormatBool(c.EnforceAuth) + "\x00" +
			strings.Join(flags, "\x00")

		g := byKey[key]
		if g == nil {
			g = &group{leg: leg, flags: flags, defaultTLS: c.DefaultTLS, enforceAuth: c.EnforceAuth}
			byKey[key] = g
			groups = append(groups, g)
		}

		if len(c.Clouds) > 0 {
			clouds = c.Clouds
		}

		g.add(c, clouds)
	}

	return groups, otherLeg
}

// wants reports whether row c runs in mode m: its Modes allow m and the -run
// pattern selects the cell.
func (r *runner) wants(m Mode, c *Case) bool {
	if len(c.Modes) > 0 && !slices.Contains(c.Modes, m) {
		return false
	}

	return r.sel.selects(r.cellPath(m, c.Name))
}

func (g *group) add(c *Case, clouds []Cloud) {
	for _, cl := range clouds {
		if !slices.Contains(g.clouds, cl) {
			g.clouds = append(g.clouds, cl)
		}
	}

	g.rows = append(g.rows, &row{c: *c})
}

func (r *runner) cellPath(m Mode, name string) []string {
	return slices.Concat(r.prefix, []string{m.String()}, strings.Split(name, "/"))
}

func (r *runner) runGroup(t *testing.T, m Mode, g *group) {
	t.Helper()

	s := r.start(t, m, g)
	ctx := t.Context()
	env := s.env()

	prepare(ctx, env, g.rows)

	rtErr := s.roundTrip(ctx, m, func() { hygiene(ctx, env, g.rows) })

	for _, rw := range g.rows {
		t.Run(rw.c.Name, func(t *testing.T) {
			Expect(t, rw.c.Gap.In(m), rw.c.Name, func() error { return verifyRow(t.Context(), env, rw, rtErr) })
		})
	}
}

// prepare creates every row and reads it once.
func prepare(ctx context.Context, env *Env, rows []*row) {
	for _, rw := range rows {
		ref, err := rw.c.Create(ctx, env)
		if err != nil {
			rw.err = fmt.Errorf("create: %w", err)

			continue
		}

		rw.ref = ref

		if rw.first, err = rw.c.Read(ctx, env, ref); err != nil {
			rw.err = fmt.Errorf("read after create: %w", err)
		} else if d := diffWant(rw.c.Want, rw.first); d != "" {
			rw.err = fmt.Errorf("read after create %w: %s", errNotWritten, d)
		}
	}
}

// hygiene checks that the reset removed every row's resource.
func hygiene(ctx context.Context, env *Env, rows []*row) {
	for _, rw := range rows {
		if rw.err != nil {
			continue
		}

		_, err := rw.c.Read(ctx, env, rw.ref)

		switch {
		case err == nil:
			rw.err = errNotGone
		case !errors.Is(err, ErrNotFound):
			rw.err = fmt.Errorf("read after the reset: %w (want not found)", err)
		}
	}
}

// verifyRow reads the row after the round trip, compares the read with the
// one after Create and runs the row's Check.
func verifyRow(ctx context.Context, env *Env, rw *row, rtErr error) error {
	if rw.err != nil {
		return rw.err
	}

	if rtErr != nil {
		return rtErr
	}

	got, err := rw.c.Read(ctx, env, rw.ref)
	if err != nil {
		return fmt.Errorf("read after %s: %w", env.Mode, err)
	}

	if d := diffObserved(rw.first, got); d != "" {
		return fmt.Errorf("read after %s %w: %s", env.Mode, errChanged, d)
	}

	if rw.c.Check == nil {
		return nil
	}

	if err := rw.c.Check(ctx, env, rw.ref); err != nil {
		return fmt.Errorf("check after %s: %w", env.Mode, err)
	}

	return nil
}

// diffWant lists every key of want whose value got lacks or differs, sorted.
func diffWant(want, got Observed) string {
	var out []string

	for _, k := range slices.Sorted(maps.Keys(want)) {
		switch v, ok := got[k]; {
		case !ok:
			out = append(out, fmt.Sprintf("%s: missing, want %q", k, want[k]))
		case v != want[k]:
			out = append(out, fmt.Sprintf("%s: %q, want %q", k, v, want[k]))
		}
	}

	return strings.Join(out, "; ")
}

// diffObserved lists every key whose value differs, sorted.
func diffObserved(before, after Observed) string {
	keys := maps.Clone(before)
	maps.Copy(keys, after)

	var out []string

	for _, k := range slices.Sorted(maps.Keys(keys)) {
		b, inBefore := before[k]
		a, inAfter := after[k]

		switch {
		case inBefore && !inAfter:
			out = append(out, fmt.Sprintf("%s: %q before, missing after", k, b))
		case !inBefore && inAfter:
			out = append(out, fmt.Sprintf("%s: missing before, %q after", k, a))
		case a != b:
			out = append(out, fmt.Sprintf("%s: %q before, %q after", k, b, a))
		}
	}

	return strings.Join(out, "; ")
}

// instanceStand runs a group on a real serve instance.
type instanceStand struct {
	inst  *Instance
	e     *Env
	flags []string
}

func startStand(t *testing.T, m Mode, g *group, extra ...Option) stand {
	t.Helper()

	opts := append([]Option{WithLeg(g.leg), WithProviders(g.clouds...)}, extra...)
	if len(g.flags) > 0 {
		opts = append(opts, WithFlags(g.flags...))
	}

	if g.defaultTLS {
		opts = append(opts, WithDefaultTLS())
	}

	if g.enforceAuth {
		opts = append(opts, WithEnforceAuth(roundTripAdminToken))
	}

	switch m {
	case ModeGraceful:
		opts = append(opts, WithPersist("on-shutdown"))
	case ModeCrash:
		opts = append(opts, WithPersist("on-request"))
	case ModeVolume:
		opts = append(opts, WithVolume(), WithPersist("on-shutdown"))
	case ModeAdminRestore, ModeRewind, ModeCrossProcessRestore:
	}

	inst := Start(t, opts...)

	return &instanceStand{inst: inst, e: &Env{Inst: inst, Mode: m}, flags: g.flags}
}

func (s *instanceStand) env() *Env { return s.e }

func (s *instanceStand) roundTrip(ctx context.Context, m Mode, hygiene func()) error {
	i := s.inst

	switch m {
	case ModeAdminRestore:
		return adminRestore(ctx, i.Admin(), hygiene)
	case ModeRewind:
		return rewind(ctx, i.Admin(), hygiene)
	case ModeCrossProcessRestore:
		if err := s.cli(ctx, "snapshot", "save", roundTripSnapshot); err != nil {
			return err
		}

		// B starts on the same home with nothing in memory: no --persist.
		i.Restart(StopGraceful)

		return s.cli(ctx, "snapshot", "load", roundTripSnapshot)
	case ModeGraceful, ModeVolume:
		i.Restart(StopGraceful)
	case ModeCrash:
		since := time.Now()

		if err := s.sentinel(ctx); err != nil {
			return err
		}

		if err := waitSaved(i.StateFile, since, saveTimeout); err != nil {
			return fmt.Errorf("%w: %w", errRoundTrip, err)
		}

		i.Restart(StopCrash)
	}

	return nil
}

func adminRestore(ctx context.Context, a *Admin, hygiene func()) error {
	snap, err := a.Export(ctx)
	if err != nil {
		return fmt.Errorf("%w: export: %w", errRoundTrip, err)
	}

	if err = a.Reset(ctx); err != nil {
		return fmt.Errorf("%w: reset: %w", errRoundTrip, err)
	}

	hygiene()

	code, body, err := a.Restore(ctx, snap)

	switch {
	case err != nil:
		return fmt.Errorf("%w: restore: %w", errRoundTrip, err)
	case code != http.StatusOK:
		return fmt.Errorf("%w: restore: %w", errRoundTrip, statusError(http.MethodPost, "snapshot", code, body))
	}

	return nil
}

func rewind(ctx context.Context, a *Admin, hygiene func()) error {
	if err := a.Save(ctx, roundTripSnapshot); err != nil {
		return fmt.Errorf("%w: save: %w", errRoundTrip, err)
	}

	if err := a.Reset(ctx); err != nil {
		return fmt.Errorf("%w: reset: %w", errRoundTrip, err)
	}

	hygiene()

	if err := a.Rewind(ctx, roundTripSnapshot); err != nil {
		return fmt.Errorf("%w: rewind: %w", errRoundTrip, err)
	}

	return nil
}

func (s *instanceStand) cli(ctx context.Context, args ...string) error {
	exit, err := s.inst.CLI(ctx, args...)

	switch {
	case err != nil:
		return fmt.Errorf("%w: cloudemu %s: %w", errRoundTrip, strings.Join(args, " "), err)
	case exit.Code != 0:
		return fmt.Errorf("%w: cloudemu %s exited %d: %s", errRoundTrip, strings.Join(args, " "), exit.Code, exit.Output)
	}

	return nil
}

// sentinel makes one write that always changes provider state, so the state
// file is saved after every row's Create: an S3 bucket tag, else an Azure
// resource group tag, else a GCS bucket, else an OCI VCN. Under --enforce-auth
// it seeds an IAM user instead of the S3 tag and a blob container instead of
// the resource group tag, and the GCS bucket is written with the admin token.
func (s *instanceStand) sentinel(ctx context.Context) error {
	i := s.inst
	stamp := strconv.FormatInt(time.Now().UnixNano(), 10)

	switch {
	case i.AdminToken != "" && i.URL[AWS] != "":
		if err := i.Admin().Seed(ctx, map[string]any{"iamUsers": []map[string]string{{"name": sentinelName + "-" + stamp}}}); err != nil {
			return fmt.Errorf("%w: %w", errSentinel, err)
		}

		return nil
	case i.AdminToken != "" && i.URL[Azure] != "":
		if err := i.Admin().Seed(ctx, map[string]any{"buckets": []map[string]string{{"name": sentinelName + "-" + stamp}}}); err != nil {
			return fmt.Errorf("%w: %w", errSentinel, err)
		}

		return nil
	case i.URL[AWS] != "":
		bucket := i.URL[AWS] + "/" + sentinelName
		if err := s.send(ctx, http.MethodPut, bucket, "", http.StatusOK, http.StatusConflict); err != nil {
			return err
		}

		return s.send(ctx, http.MethodPut, bucket+"?tagging",
			`<Tagging><TagSet><Tag><Key>servetest</Key><Value>`+stamp+`</Value></Tag></TagSet></Tagging>`,
			http.StatusOK, http.StatusNoContent)
	case i.URL[Azure] != "":
		sub := cmp.Or(flagValue(s.flags, "--azure-subscription"), defaultSubID)

		return s.send(ctx, http.MethodPut,
			i.URL[Azure]+"/subscriptions/"+sub+"/resourcegroups/"+sentinelName+"?api-version=2021-04-01",
			`{"location":"westus","tags":{"servetest":"`+stamp+`"}}`, http.StatusOK, http.StatusCreated)
	case i.URL[GCP] != "":
		project := cmp.Or(flagValue(s.flags, "--project-id"), defaultProject)

		return s.send(ctx, http.MethodPost, i.URL[GCP]+"/storage/v1/b?project="+project,
			`{"name":"`+sentinelName+`-`+stamp+`"}`, http.StatusOK)
	case i.URL[OCI] != "":
		return s.send(ctx, http.MethodPost, i.URL[OCI]+"/20160918/vcns",
			`{"compartmentId":"`+tenancyOCID+`","cidrBlock":"10.250.0.0/16","displayName":"`+sentinelName+`-`+stamp+`"}`,
			http.StatusOK)
	default:
		return fmt.Errorf("%w: the instance runs no AWS, Azure, GCP or OCI listener", errSentinel)
	}
}

func (s *instanceStand) send(ctx context.Context, method, url, body string, want ...int) error {
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, url, rdr)
	if err != nil {
		return err
	}

	switch {
	case strings.HasPrefix(body, "<"):
		req.Header.Set("Content-Type", "application/xml")
	case body != "":
		req.Header.Set("Content-Type", "application/json")
	}

	if s.inst.AdminToken != "" {
		req.Header.Set("Authorization", "Bearer "+s.inst.AdminToken)
	}

	resp, err := s.inst.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w", errSentinel, method, url, err)
	}

	defer resp.Body.Close()

	b, _ := io.ReadAll(resp.Body)

	if !slices.Contains(want, resp.StatusCode) {
		return fmt.Errorf("%w: %s %s = %d: %s", errSentinel, method, url, resp.StatusCode, b)
	}

	return nil
}

// flagValue returns the value of a serve flag given as "--x v" or "--x=v".
func flagValue(flags []string, name string) string {
	for i, f := range flags {
		if v, ok := strings.CutPrefix(f, name+"="); ok {
			return v
		}

		if f == name && i+1 < len(flags) {
			return flags[i+1]
		}
	}

	return ""
}

// waitSaved waits until the file at path has an mtime after since that stays
// the same over two more polls 200 ms apart. It never reads the contents, so
// it keeps working whatever the file's layout.
func waitSaved(path string, since time.Time, timeout time.Duration) error {
	if path == "" {
		return fmt.Errorf("%w: no state file on the host", errRoundTrip)
	}

	var (
		last   time.Time
		stable int
	)

	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		fi, err := os.Stat(path)

		switch {
		case err != nil || !fi.ModTime().After(since):
			time.Sleep(pollInterval)

			continue
		case fi.ModTime().Equal(last):
			stable++
		default:
			last, stable = fi.ModTime(), 0
		}

		if stable == stableReads {
			return nil
		}

		time.Sleep(settleInterval)
	}

	return fmt.Errorf("%w: state file %s not saved after %s within %s",
		errRoundTrip, path, since.Format(time.RFC3339Nano), timeout)
}

// runPattern returns the -test.run pattern of this test binary.
func runPattern() string {
	if f := flag.Lookup("test.run"); f != nil {
		return f.Value.String()
	}

	return ""
}

// selector matches a cell path the way go test matches -run: alternatives at
// the top level split on '|', path elements on '/', neither inside (...) or
// [...]; each element is an unanchored regexp for one level of the name; a
// path shorter than the pattern still selects (its subtests may match).
type selector [][]*regexp.Regexp

func newSelector(pattern string) (selector, error) {
	if pattern == "" {
		return nil, nil
	}

	var sel selector

	for _, alt := range splitTop(pattern, '|') {
		var elems []*regexp.Regexp

		for _, e := range splitTop(alt, '/') {
			re, err := regexp.Compile(strings.ReplaceAll(e, " ", "_"))
			if err != nil {
				return nil, fmt.Errorf("servetest: -run pattern %q: %w", pattern, err)
			}

			elems = append(elems, re)
		}

		sel = append(sel, elems)
	}

	return sel, nil
}

func (s selector) selects(path []string) bool {
	if len(s) == 0 {
		return true
	}

	for _, alt := range s {
		if matchPath(alt, path) {
			return true
		}
	}

	return false
}

func matchPath(elems []*regexp.Regexp, path []string) bool {
	for i, name := range path {
		if i >= len(elems) {
			break
		}

		if !elems[i].MatchString(name) {
			return false
		}
	}

	return true
}

// splitTop splits s on sep where sep is not inside (...) or [...] and not
// escaped, like the testing package's own split of -run.
func splitTop(s string, sep byte) []string {
	var (
		out   []string
		n     nesting
		start int
	)

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == sep && n.top():
			out = append(out, s[start:i])
			start = i + 1
		default:
			n.step(c)
		}
	}

	return append(out, s[start:])
}

// nesting tracks the brackets and parentheses splitTop is inside.
type nesting struct{ brackets, parens int }

func (n *nesting) step(c byte) {
	switch c {
	case '[':
		n.brackets++
	case ']':
		n.brackets = max(n.brackets-1, 0)
	case '(':
		if n.brackets == 0 {
			n.parens++
		}
	case ')':
		if n.brackets == 0 {
			n.parens--
		}
	}
}

func (n nesting) top() bool { return n.brackets == 0 && n.parens == 0 }

// SnapshotChanges starts the instances Run starts for the rows of leg in
// admin-restore mode, runs every Create, and returns the snapshot keys whose
// segment differs from the export taken before the first Create. Keys are
// <provider>/<service>, with every AWS region written aws@<region>, plus the
// top-level sections such as bodies. Case.Modes is ignored.
func SnapshotChanges(t *testing.T, cases []Case, leg Leg) map[string]bool {
	t.Helper()

	if want := jobLeg(t); want != "" && want != leg {
		skipf(t, markerOtherLeg, "leg %s, this job runs %s", leg, want)
	}

	all := slices.Clone(cases)
	for i := range all {
		all[i].Modes = nil
	}

	r, err := newRunner(t.Name(), all, []Mode{ModeAdminRestore}, "")
	if err != nil {
		t.Fatal(err)
	}

	groups, _ := r.plan(ModeAdminRestore)
	changed := map[string]bool{}

	for _, g := range groups {
		if g.leg != leg {
			continue
		}

		for k := range r.groupChanges(t, g) {
			changed[k] = true
		}
	}

	return changed
}

// CreateExport starts one instance with every listener the rows need, runs
// each row's Create in order and returns the admin export: WS1's golden state.
// Rows that need their own serve flags or certificate (Flags, DefaultTLS,
// EnforceAuth) cannot share the instance and are left out. Case.Modes is ignored.
func CreateExport(t *testing.T, cases []Case) []byte {
	t.Helper()

	if err := validateCases(cases); err != nil {
		t.Fatal(err)
	}

	rows, clouds := sharedRows(cases)

	inst := Start(t, WithLeg(LegOther), WithProviders(clouds...))
	env := &Env{Inst: inst, Mode: ModeAdminRestore}

	for i := range rows {
		if _, err := rows[i].Create(t.Context(), env); err != nil {
			t.Fatalf("%s: create: %v", rows[i].Name, err)
		}
	}

	b, err := inst.Admin().Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// sharedRows returns the rows that can share one instance (no Flags, no
// DefaultTLS, no EnforceAuth) and every listener they need.
func sharedRows(cases []Case) (rows []Case, clouds []Cloud) {
	for i := range cases {
		c := cases[i]
		if len(c.Flags) > 0 || c.DefaultTLS || c.EnforceAuth {
			continue
		}

		_, need, _ := rowLeg(c.Name)
		if len(c.Clouds) > 0 {
			need = c.Clouds
		}

		for _, cl := range need {
			if !slices.Contains(clouds, cl) {
				clouds = append(clouds, cl)
			}
		}

		rows = append(rows, c)
	}

	return rows, clouds
}

func (r *runner) groupChanges(t *testing.T, g *group) map[string]bool {
	t.Helper()

	env := r.start(t, ModeAdminRestore, g).env()
	ctx := t.Context()

	was := export(t, env.Inst)

	for _, rw := range g.rows {
		if _, err := rw.c.Create(ctx, env); err != nil {
			t.Fatalf("%s: create: %v", rw.c.Name, err)
		}
	}

	changed, err := ChangedSegments(was, export(t, env.Inst))
	if err != nil {
		t.Fatal(err)
	}

	return changed
}

// ChangedSegments returns the snapshot keys whose segment differs between two
// exports, one that only one of them has included.
func ChangedSegments(was, now []byte) (map[string]bool, error) {
	before, err := snapshotSegments(was)
	if err != nil {
		return nil, err
	}

	after, err := snapshotSegments(now)
	if err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for k, v := range after {
		if old, ok := before[k]; !ok || old != v {
			out[k] = true
		}
	}

	for k := range before {
		if _, ok := after[k]; !ok {
			out[k] = true
		}
	}

	return out, nil
}

func export(t *testing.T, inst *Instance) []byte {
	t.Helper()

	b, err := inst.Admin().Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	return b
}

// snapshotSegments splits an export into its keys, each with a canonical
// form of its segment: object keys sorted and arrays sorted, so a pure
// reorder between two exports is no change.
func snapshotSegments(b []byte) (map[string]string, error) {
	var snap map[string]json.RawMessage
	if err := json.Unmarshal(b, &snap); err != nil {
		return nil, err
	}

	out := map[string]string{}

	for top, raw := range snap {
		switch top {
		case "format", "formatVersion", "meta", "idCounter", "end": // about the bundle, not state
		case "providers":
			if err := providerSegments(raw, out); err != nil {
				return nil, err
			}
		default:
			c, err := canonicalJSON(raw)
			if err != nil {
				return nil, err
			}

			out[top] = c
		}
	}

	return out, nil
}

func providerSegments(raw json.RawMessage, out map[string]string) error {
	var provs map[string]map[string]struct {
		State json.RawMessage `json:"state"`
	}

	if err := json.Unmarshal(raw, &provs); err != nil {
		return err
	}

	for _, p := range slices.Sorted(maps.Keys(provs)) {
		name, region, regional := strings.Cut(p, "@")
		if regional {
			name += "@<region>"
		}

		for svc, seg := range provs[p] {
			c, err := canonicalJSON(seg.State)
			if err != nil {
				return err
			}

			out[name+"/"+svc] += region + ":" + c
		}
	}

	return nil
}

func canonicalJSON(raw json.RawMessage) (string, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}

	b, err := json.Marshal(canonicalValue(v))

	return string(b), err
}

func canonicalValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			x[k] = canonicalValue(c)
		}
	case []any:
		keys := make([]string, len(x))

		for i := range x {
			x[i] = canonicalValue(x[i])
			b, _ := json.Marshal(x[i])
			keys[i] = string(b)
		}

		slices.Sort(keys)

		out := make([]any, len(keys))
		for i, k := range keys {
			out[i] = json.RawMessage(k)
		}

		return out
	}

	return v
}
