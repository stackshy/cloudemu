//go:build unix

package servetest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTB records what the harness reports instead of failing the real test.
// Fatalf and Skipf end the goroutine, as testing does.
type fakeTB struct {
	testing.TB

	mu      sync.Mutex
	errs    []string
	logs    []string
	fatal   string
	skipped string
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) Errorf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.errs = append(f.errs, fmt.Sprintf(format, args...))
}

func (f *fakeTB) Logf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.logs = append(f.logs, fmt.Sprintf(format, args...))
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.mu.Lock()
	f.fatal = fmt.Sprintf(format, args...)
	f.mu.Unlock()
	runtime.Goexit()
}

func (f *fakeTB) Skipf(format string, args ...any) {
	f.mu.Lock()
	f.skipped = fmt.Sprintf(format, args...)
	f.mu.Unlock()
	runtime.Goexit()
}

func runFake(t *testing.T, fn func(tb testing.TB)) *fakeTB {
	t.Helper()

	f := &fakeTB{TB: t}
	done := make(chan struct{})

	go func() {
		defer close(done)
		fn(f)
	}()
	<-done

	return f
}

func (f *fakeTB) errText() string { return strings.Join(f.errs, "\n") }

func TestStartRestartKeepsPorts(t *testing.T) {
	inst := Start(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS, GCP, OCI))
	ctx := t.Context()

	code, body, err := inst.Admin().Health(ctx)
	if err != nil || code != http.StatusOK {
		t.Fatalf("health = %d %s, %v; want 200", code, body, err)
	}

	fromFile, err := readEndpoints(filepath.Join(inst.Home, endpointsFileName))
	if err != nil {
		t.Fatal(err)
	}

	if inst.docker != nil {
		loopbackURLs(fromFile) // serve in the container binds 0.0.0.0
	}

	got := inst.Listeners()
	if fmt.Sprint(got) != fmt.Sprint(fromFile) {
		t.Fatalf("Listeners() = %v, endpoints file = %v", got, fromFile)
	}

	keys := slices.Sorted(func(yield func(Cloud) bool) {
		for k := range got {
			if !yield(k) {
				return
			}
		}
	})
	if fmt.Sprint(keys) != fmt.Sprint([]Cloud{AWS, GCP, OCI}) {
		t.Fatalf("listeners = %v, want aws, gcp, oci", keys)
	}

	for _, how := range []StopMode{StopGraceful, StopCrash} {
		inst.Restart(how)

		if fmt.Sprint(inst.Listeners()) != fmt.Sprint(got) {
			t.Fatalf("after restart (mode %d) listeners = %v, want %v", how, inst.Listeners(), got)
		}

		if code, _, err := inst.Admin().Health(ctx); err != nil || code != http.StatusOK {
			t.Fatalf("health after restart (mode %d) = %d, %v", how, code, err)
		}
	}

	// The verbs find the run dir the way they find ~/.cloudemu.
	if exit, err := inst.CLI(ctx, "snapshot", "save", "harness-snap"); err != nil || exit.Code != 0 {
		t.Fatalf("cloudemu snapshot save = %+v, %v", exit, err)
	}

	exit, err := inst.CLI(ctx, "snapshot", "list")
	if err != nil || exit.Code != 0 || !strings.Contains(exit.Output, "harness-snap") {
		t.Fatalf("cloudemu snapshot list = %+v, %v; want harness-snap listed", exit, err)
	}

	if exit := inst.Stop(StopGraceful); exit.Code != 0 {
		t.Fatalf("graceful stop exit = %d, want 0\n%s", exit.Code, exit.Output)
	}
}

func TestWaitSaved(t *testing.T) {
	inst := Start(t, WithLeg(LegAWS), InTestJob(), WithProviders(AWS), WithPersist("on-request"))
	hc := inst.HTTPClient()

	since := time.Now()
	if code := do(t, hc, http.MethodPut, inst.URL[AWS]+"/waitsaved-bucket", nil); code != http.StatusOK {
		t.Fatalf("create bucket = %d, want 200", code)
	}

	inst.WaitSaved(since)
	inst.Restart(StopCrash)

	if code := do(t, hc, http.MethodHead, inst.URL[AWS]+"/waitsaved-bucket", nil); code != http.StatusOK {
		t.Fatalf("bucket after crash = %d, want 200", code)
	}
}

func TestAzureTLSWithHarnessCA(t *testing.T) {
	const path = "/subscriptions/00000000-0000-0000-0000-000000000000/resourcegroups?api-version=2021-04-01"

	for _, tc := range []struct {
		name string
		opts []Option
	}{
		{"harness-cert", nil},
		{"default-cert", []Option{WithDefaultTLS()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst := Start(t, append([]Option{WithLeg(LegAzure), InTestJob(), WithProviders(Azure)}, tc.opts...)...)

			if code := do(t, inst.HTTPClient(), http.MethodGet, inst.URL[Azure]+path, nil); code != http.StatusOK {
				t.Fatalf("list resource groups = %d, want 200", code)
			}

			// serve's default certificate changes on every start; the client follows it.
			inst.Restart(StopCrash)

			if code := do(t, inst.HTTPClient(), http.MethodGet, inst.URL[Azure]+path, nil); code != http.StatusOK {
				t.Fatalf("list resource groups after restart = %d, want 200", code)
			}

			untrusting := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
				RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12,
			}}}

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, inst.URL[Azure]+path, nil)
			if err != nil {
				t.Fatal(err)
			}

			resp, err := untrusting.Do(req)
			if err == nil {
				resp.Body.Close()
				t.Fatal("a client that trusts nothing reached the Azure listener")
			}
		})
	}
}

func TestK8sTLSWithDescribeClusterCA(t *testing.T) {
	inst := Start(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS, K8s))
	hc := inst.HTTPClient()
	eks := inst.URL[AWS]

	create := `{"name":"harness","roleArn":"arn:aws:iam::123456789012:role/eks",` +
		`"resourcesVpcConfig":{"subnetIds":["subnet-a","subnet-b"]}}`
	if code := do(t, hc, http.MethodPost, eks+"/clusters", strings.NewReader(create)); code != http.StatusOK {
		t.Fatalf("CreateCluster = %d, want 200", code)
	}

	var out struct {
		Cluster struct {
			Endpoint             string `json:"endpoint"`
			CertificateAuthority struct {
				Data string `json:"data"`
			} `json:"certificateAuthority"`
		} `json:"cluster"`
	}

	getJSON(t, hc, eks+"/clusters/harness", &out)

	advertised, err := base64.StdEncoding.DecodeString(out.Cluster.CertificateAuthority.Data)
	if err != nil {
		t.Fatalf("certificateAuthority.data: %v", err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(advertised) {
		t.Fatal("the advertised CA is not PEM")
	}

	k8s := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	if code := do(t, k8s, http.MethodGet, out.Cluster.Endpoint+"/version", nil); code != http.StatusOK {
		t.Fatalf("GET /version trusting the advertised CA = %d, want 200", code)
	}
}

func TestStartExpectExit(t *testing.T) {
	exit := StartExpectExit(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS), WithFlags("--no-such-flag"))
	if exit.Code == 0 || exit.Stopped || !strings.Contains(exit.Output, "no-such-flag") {
		t.Fatalf("exit = %+v, want a non-zero code naming the flag", exit)
	}
}

// TestStartExpectExitStopsARunningServe: a serve that starts fine is stopped
// after the wait, and the Exit says so.
func TestStartExpectExitStopsARunningServe(t *testing.T) {
	exit := StartExpectExit(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS))
	if !exit.Stopped || exit.Code != 0 {
		t.Fatalf("exit = %+v, want a serve stopped by the harness with code 0", exit)
	}
}

func TestStartWithoutLegFails(t *testing.T) {
	f := runFake(t, func(tb testing.TB) { Start(tb, InTestJob()) })
	if !strings.Contains(f.fatal, "declare the CI leg") {
		t.Fatalf("fatal = %q, want it to ask for the leg", f.fatal)
	}
}

// An unknown leg, or an unknown CLOUDEMU_LEG, would skip as another leg's in
// every job; both fail.
func TestStartUnknownLegFails(t *testing.T) {
	t.Setenv(envLeg, "")

	f := runFake(t, func(tb testing.TB) { Start(tb, WithLeg("k8s"), InTestJob()) })
	if !strings.Contains(f.fatal, `leg "k8s" is not a CI leg`) {
		t.Fatalf("fatal = %q, want the unknown leg named", f.fatal)
	}

	t.Setenv(envLeg, "Other")

	f = runFake(t, func(tb testing.TB) { Start(tb, WithLeg(LegOther), InTestJob()) })
	if !strings.Contains(f.fatal, envLeg+"=Other is not a CI leg") || f.skipped != "" {
		t.Fatalf("fatal %q skip %q, want the unknown %s named", f.fatal, f.skipped, envLeg)
	}
}

func TestLegAndJobSkips(t *testing.T) {
	t.Run("other-leg", func(t *testing.T) {
		t.Setenv(envLeg, string(LegAWS))
		t.Setenv(envServe, "")

		f := runFake(t, func(tb testing.TB) { Start(tb, WithLeg(LegOther), InTestJob()) })
		if !strings.HasPrefix(f.skipped, markerOtherLeg+": ") {
			t.Fatalf("skip = %q, want the %s marker", f.skipped, markerOtherLeg)
		}
	})

	t.Run("real-user-job", func(t *testing.T) {
		t.Setenv(envLeg, "")
		t.Setenv(envServe, serveGuardsValue)

		f := runFake(t, func(tb testing.TB) { Start(tb, WithLeg(LegAWS)) })
		if !strings.HasPrefix(f.skipped, markerRealUserJob+": ") {
			t.Fatalf("skip = %q, want the %s marker", f.skipped, markerRealUserJob)
		}
	})

	t.Run("heavy", func(t *testing.T) {
		t.Setenv(envHeavy, "")

		f := runFake(t, Heavy)
		if !strings.HasPrefix(f.skipped, markerHeavy+": ") {
			t.Fatalf("skip = %q, want the %s marker", f.skipped, markerHeavy)
		}
	})

	t.Run("short", func(t *testing.T) {
		f := runFake(t, func(tb testing.TB) { SkipInShort(tb, "builds a binary") })
		if testing.Short() != strings.HasPrefix(f.skipped, markerShort+": builds a binary") {
			t.Fatalf("skip = %q under -short=%v, want the %s marker only in -short", f.skipped, testing.Short(), markerShort)
		}
	})

	t.Run("skip-other-leg", func(t *testing.T) {
		f := runFake(t, func(tb testing.TB) { SkipOtherLeg(tb, "backend serve", "CLOUDEMU_TF_LEG=aws-inprocess") })
		if !strings.HasPrefix(f.skipped, markerOtherLeg+": backend serve") {
			t.Fatalf("skip = %q, want the %s marker", f.skipped, markerOtherLeg)
		}
	})
}

func TestToolUnusable(t *testing.T) {
	t.Setenv(envRequireTools, "")

	f := runFake(t, func(tb testing.TB) { ToolUnusable(tb, "tofu", "no CA") })
	if !strings.HasPrefix(f.skipped, markerToolMissing+": ") || f.fatal != "" {
		t.Fatalf("skip %q fatal %q, want the %s marker", f.skipped, f.fatal, markerToolMissing)
	}

	t.Setenv(envRequireTools, "tofu")

	f = runFake(t, func(tb testing.TB) { ToolUnusable(tb, "tofu", "no CA") })
	if f.skipped != "" || !strings.Contains(f.fatal, "cannot run here: no CA") {
		t.Fatalf("with %s: skip %q fatal %q, want a failure", envRequireTools, f.skipped, f.fatal)
	}
}

func TestSize(t *testing.T) {
	t.Setenv(envScale, "")

	if got := Size(3, 300); got != 3 {
		t.Fatalf("Size = %d, want 3", got)
	}

	t.Setenv(envScale, "1")

	if got := Size(3, 300); got != 300 {
		t.Fatalf("Size under %s=1 = %d, want 300", envScale, got)
	}
}

func TestRequireTool(t *testing.T) {
	t.Setenv(envRequireTools, "")

	if f := runFake(t, func(tb testing.TB) { RequireTool(tb, "go") }); f.skipped != "" || f.fatal != "" {
		t.Fatalf("RequireTool(go): skip %q fatal %q", f.skipped, f.fatal)
	}

	f := runFake(t, func(tb testing.TB) { RequireTool(tb, "servetest-no-such-tool") })
	if !strings.HasPrefix(f.skipped, markerToolMissing+": ") {
		t.Fatalf("skip = %q, want the %s marker", f.skipped, markerToolMissing)
	}

	t.Setenv(envRequireTools, "docker, servetest-no-such-tool")

	f = runFake(t, func(tb testing.TB) { RequireTool(tb, "servetest-no-such-tool") })
	if f.skipped != "" || !strings.Contains(f.fatal, "not installed") {
		t.Fatalf("with %s: skip %q fatal %q, want a failure", envRequireTools, f.skipped, f.fatal)
	}
}

func TestGuardCLIEnvHasNoRealCloudSettings(t *testing.T) {
	for _, name := range []string{"AWS_PROFILE", "GOOGLE_APPLICATION_CREDENTIALS", "ARM_CLIENT_ID", "CLOUDSDK_CORE_ACCOUNT"} {
		t.Setenv(name, "servetest-real-setting")
	}

	inst := &Instance{
		URL:     map[Cloud]string{AWS: "http://127.0.0.1:1", Azure: "https://127.0.0.1:2", GCP: "http://127.0.0.1:3"},
		AzureCA: "ca",
	}

	for _, c := range []Cloud{AWS, Azure, GCP, GCPGRPC, OCI, K8s} {
		env := CLIEnv(t, inst, c)
		joined := "\n" + strings.Join(env, "\n")

		for _, prefix := range []string{"AWS_PROFILE=", "GOOGLE_", "ARM_", "OCI_", "AZURE_CLIENT", "CLOUDSDK_CORE_ACCOUNT="} {
			if strings.Contains(joined, "\n"+prefix) {
				t.Errorf("CLIEnv(%s) has %s", c, prefix)
			}
		}

		if strings.Contains(joined, "servetest-real-setting") {
			t.Errorf("CLIEnv(%s) copied a value from the parent environment", c)
		}

		if !strings.Contains(joined, "\nCLOUDSDK_CONFIG=") || !strings.Contains(joined, "\nHTTPS_PROXY="+deadProxy) {
			t.Errorf("CLIEnv(%s) misses CLOUDSDK_CONFIG or the dead proxy", c)
		}
	}
}

func TestExpect(t *testing.T) {
	issues := mustParseIssues(t, "valid.md")
	fail := func() error { return errors.New("status 200, want 400") } //nolint:err113 // test failure text

	for _, tc := range []struct {
		name    string
		gap     *Gap
		fn      func() error
		wantErr string
		wantLog string
	}{
		{name: "strict-pass", fn: func() error { return nil }},
		{name: "strict-fail", fn: fail, wantErr: "status 200, want 400"},
		{name: "known-gap", gap: &Gap{Issues: []string{"A1"}, Symptom: `want 400`}, fn: fail, wantLog: "known gap A1"},
		{name: "other-failure", gap: &Gap{Issues: []string{"A1"}, Symptom: `NoSuchBucket`}, fn: fail, wantErr: "unexpected failure"},
		{name: "gap-passes", gap: &Gap{Issues: []string{"A1"}, Symptom: `x`}, fn: func() error { return nil }, wantErr: "A1 fixed here"},
		{name: "flaky-passes", gap: &Gap{Issues: []string{"A1"}, Symptom: `x`, Flaky: true}, fn: func() error { return nil },
			wantLog: "flaky gap A1"},
		{name: "unknown-id", gap: &Gap{Issues: []string{"Z9"}, Symptom: `want 400`}, fn: fail, wantErr: "Z9, which is not in"},
		{name: "fixed-id", gap: &Gap{Issues: []string{"A2"}, Symptom: `want 400`}, fn: fail, wantErr: "A2, which is fixed"},
		{name: "narrow", gap: &Gap{Issues: []string{"A1", "A2"}, Symptom: `want 400`}, fn: fail, wantErr: "A2, which is fixed"},
		{name: "no-ids", gap: &Gap{Symptom: `want 400`}, fn: fail, wantErr: "at least one issue"},
		{name: "bad-symptom", gap: &Gap{Issues: []string{"A1"}, Symptom: `(`}, fn: fail, wantErr: "Gap.Symptom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := runFake(t, func(tb testing.TB) { expect(tb, issues, tc.gap, tc.name, tc.fn) })

			if tc.wantErr == "" && len(f.errs) > 0 {
				t.Fatalf("errors = %v, want none", f.errs)
			}

			if tc.wantErr != "" && !strings.Contains(f.errText(), tc.wantErr) {
				t.Fatalf("errors = %v, want one with %q", f.errs, tc.wantErr)
			}

			if tc.wantLog != "" && !strings.Contains(strings.Join(f.logs, "\n"), tc.wantLog) {
				t.Fatalf("logs = %v, want one with %q", f.logs, tc.wantLog)
			}
		})
	}
}

// TestGapNamesDeferral: a Gap may name a Deferrals row for as long as the row
// is in internal/archguard/RULES.md, for a gap no open issue covers.
func TestGapNamesDeferral(t *testing.T) {
	fail := func() error { return errors.New("status 200, want 400") } //nolint:err113 // test failure text

	deferrals, err := Deferrals()
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range deferrals {
		gap := &Gap{Issues: []string{d.ID}, Symptom: `want 400`}

		if f := runFake(t, func(tb testing.TB) { Expect(tb, gap, "row", fail) }); len(f.errs) > 0 {
			t.Errorf("Gap naming %s: errors = %v, want none", d.ID, f.errs)
		}

		if f := runFake(t, func(tb testing.TB) { checkLog(tb, "", gap) }); len(f.errs) > 0 {
			t.Errorf("log Gap naming %s: errors = %v, want none", d.ID, f.errs)
		}
	}

	gone := &Gap{Issues: []string{"def-no-such-row"}, Symptom: `want 400`}

	f := runFake(t, func(tb testing.TB) { Expect(tb, gone, "row", fail) })
	if !strings.Contains(f.errText(), "def-no-such-row, which is not in") {
		t.Errorf("Gap naming a deleted row: errors = %v, want a failure", f.errs)
	}
}

func TestGapIn(t *testing.T) {
	var none *Gap
	if none.In(ModeCrash) != nil {
		t.Fatal("nil gap In = non-nil")
	}

	all := &Gap{Issues: []string{"A1"}}
	if all.In(ModeRewind) != all {
		t.Fatal("a gap with no Modes must cover every mode")
	}

	crash := &Gap{Issues: []string{"A1"}, Modes: []Mode{ModeCrash}}
	if crash.In(ModeCrash) != crash || crash.In(ModeAdminRestore) != nil {
		t.Fatal("a gap with Modes must cover only those modes")
	}

	want := []string{"admin-restore", "rewind", "cross-process-restore", "graceful", "crash", "volume"}
	for m, name := range want {
		if Mode(m).String() != name {
			t.Errorf("Mode(%d) = %q, want %q", m, Mode(m).String(), name)
		}
	}
}

func TestLogScan(t *testing.T) {
	for file, want := range map[string]string{
		"panic.log":      "panic:",
		"fatal.log":      "fatal error:",
		"http-panic.log": "http: panic serving",
		"tick-panic.log": "tick panicked",
		"race.log":       "WARNING: DATA RACE",
		"clean.log":      "",
	} {
		t.Run(file, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("testdata", "logs", file))
			if err != nil {
				t.Fatal(err)
			}

			found := scanLog(string(b))

			var got []string
			for p := range found {
				got = append(got, p)
			}

			if want == "" && len(got) != 0 || want != "" && (len(got) != 1 || got[0] != want) {
				t.Fatalf("findings = %v, want [%s]", got, want)
			}

			f := runFake(t, func(tb testing.TB) { checkLog(tb, string(b), nil) })
			if (want != "") != (len(f.errs) > 0) {
				t.Fatalf("checkLog errors = %v, want a failure only for a finding", f.errs)
			}
		})
	}
}

// A failing row prints each distinct race once, in full: two reports whose
// accesses start in the same functions are one race, however deep the stack.
func TestRaceReports(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "logs", "race-reports.log"))
	if err != nil {
		t.Fatal(err)
	}

	got := raceReports(string(b))

	for _, want := range []string{
		"data race 1 of 2, reported 2 time(s):\nWARNING: DATA RACE\nWrite at 0x00c000123456 by goroutine 12:",
		"Previous read at 0x00c000123456 by goroutine 9:\n  github.com/stackshy/cloudemu/v2/providers/aws/s3.snapshotBucket()",
		"Goroutine 12 (running) created at:",
		"data race 2 of 2, reported 1 time(s):\nWARNING: DATA RACE\nRead at 0x00c000777777 by goroutine 40:",
		"Previous write at 0x00c000777777 by goroutine 41:",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("raceReports misses %q in:\n%s", want, got)
		}
	}

	if strings.Contains(got, "goroutine 31") || strings.Contains(got, "cloudemu: serving") {
		t.Errorf("raceReports printed a repeated race or a non-race line:\n%s", got)
	}

	if raceReports("cloudemu: serving\n") != "" {
		t.Error("raceReports of a clean log is not empty")
	}
}

func TestLogGap(t *testing.T) {
	issues := mustParseIssues(t, "valid.md")
	found := map[string]string{"tick panicked": "background tick panicked: boom"}

	f := runFake(t, func(tb testing.TB) {
		checkFindings(tb, issues, found, &Gap{Issues: []string{"A10"}, Log: []string{"tick panicked"}})
	})
	if len(f.errs) != 0 {
		t.Fatalf("expected finding: errors = %v", f.errs)
	}

	f = runFake(t, func(tb testing.TB) {
		checkFindings(tb, issues, map[string]string{}, &Gap{Issues: []string{"A10"}, Log: []string{"tick panicked"}})
	})
	if !strings.Contains(f.errText(), "A10 fixed here") {
		t.Fatalf("finding gone: errors = %v, want a fixed-here failure", f.errs)
	}

	f = runFake(t, func(tb testing.TB) {
		checkFindings(tb, issues, map[string]string{}, &Gap{Issues: []string{"A10"}, Log: []string{"segfault"}})
	})
	if !strings.Contains(f.errText(), "does not look for") {
		t.Fatalf("unknown log entry: errors = %v", f.errs)
	}
}

// rulesDocRow names the subtests that parse RulesDoc itself. CI's row lists
// never lose a name, so it is still the name of the file the tables came from.
const rulesDocRow = "docs/architecture.md"

func TestIssuesParse(t *testing.T) {
	issues := mustParseIssues(t, "valid.md")

	want := map[string]Issue{
		"A1":  {ID: "A1", Status: StatusOpen, GitHub: "-", Closer: "WS2-53", Title: "No single rule for where data lives"},
		"A2":  {ID: "A2", Status: StatusFixed, GitHub: "#12", Closer: "WS2-36", Title: "Data lost on restore"},
		"A10": {ID: "A10", Status: StatusOpen, GitHub: "-", Closer: "WS4-26", Title: "Store hands out shared pointers"},
		"B7":  {ID: "B7", Status: StatusOpen, GitHub: "-", Closer: "W0-05", Title: "Docker image cannot write a /data volume"},
		"G1":  {ID: "G1", Status: StatusOpen, GitHub: "-", Closer: "-", Title: "Business rules in the server | layer"},
	}
	if fmt.Sprint(issues) != fmt.Sprint(want) {
		t.Fatalf("issues = %v\nwant %v", issues, want)
	}

	for file, wantErr := range map[string]string{
		"issues-bad-status.md":   `status "closed"`,
		"issues-bad-github.md":   `GitHub "12"`,
		"issues-bad-id.md":       `"AB1"`,
		"issues-unsorted.md":     "A2 comes after A10",
		"issues-duplicate.md":    "A1 comes after A1",
		"issues-short-row.md":    "4 cells, want 5",
		"issues-no-title.md":     "needs a closer",
		"issues-bad-header.md":   "header is",
		"issues-no-separator.md": "no |---| line",
		"issues-no-section.md":   "no \"Open architecture issues\" section",
		"issues-no-table.md":     "has no table",
	} {
		t.Run(file, func(t *testing.T) {
			_, err := parseIssues(openFixture(t, file))
			if !errors.Is(err, ErrBadTable) || !strings.Contains(err.Error(), wantErr) {
				t.Fatalf("err = %v, want ErrBadTable with %q", err, wantErr)
			}
		})
	}

	t.Run(rulesDocRow, func(t *testing.T) {
		real, err := Issues()
		if err != nil {
			t.Fatal(err)
		}

		if len(real) == 0 {
			t.Fatal("internal/archguard/RULES.md has no issues")
		}
	})
}

func TestDeferralsParse(t *testing.T) {
	got, err := parseDeferrals(openFixture(t, "valid.md"))
	if err != nil {
		t.Fatal(err)
	}

	want := []Deferral{
		{ID: "A1-def-where", Issue: "A1", What: "Some data stays", Where: "`server/x.go:1`", Why: "needs a move",
			FixLocus: "providers/x", GitHub: "-"},
		{ID: "def-chaos-propagate", Issue: "-", What: "Chaos stays local", Where: "`features/chaos/chaos.go:2`",
			Why: "owner decision", FixLocus: "features/chaos", GitHub: "#9"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("deferrals = %v\nwant %v", got, want)
	}

	for file, wantErr := range map[string]string{
		"deferrals-bad-id.md":        `"A1-deferred"`,
		"deferrals-wrong-issue.md":   `Issue "B2", want A1`,
		"deferrals-no-issue.md":      `Issue "A1", want -`,
		"deferrals-missing-where.md": "needs What, Where",
		"deferrals-bad-github.md":    `GitHub "9"`,
		"deferrals-unsorted.md":      "A1-def-a comes after def-b",
	} {
		t.Run(file, func(t *testing.T) {
			_, err := parseDeferrals(openFixture(t, file))
			if !errors.Is(err, ErrBadTable) || !strings.Contains(err.Error(), wantErr) {
				t.Fatalf("err = %v, want ErrBadTable with %q", err, wantErr)
			}
		})
	}

	t.Run(rulesDocRow, func(t *testing.T) {
		if _, err := Deferrals(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestPeakRSS(t *testing.T) {
	if runtime.GOOS != "linux" {
		if _, err := (&Instance{}).PeakRSS(t.Context()); !errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("PeakRSS on %s = %v, want errors.ErrUnsupported", runtime.GOOS, err)
		}

		return
	}

	inst := Start(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS))

	rss, err := inst.PeakRSS(t.Context())
	if err != nil || rss <= 0 {
		t.Fatalf("PeakRSS = %d, %v; want a positive size", rss, err)
	}
}

func mustParseIssues(t *testing.T, file string) map[string]Issue {
	t.Helper()

	issues, err := parseIssues(openFixture(t, file))
	if err != nil {
		t.Fatal(err)
	}

	return issues
}

func openFixture(t *testing.T, file string) io.Reader {
	t.Helper()

	f, err := os.Open(filepath.Join("testdata", "issues", file))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { f.Close() })

	return f
}

func do(t *testing.T, hc *http.Client, method, url string, body io.Reader) int {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}

	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode
}

func getJSON(t *testing.T, hc *http.Client, url string, out any) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := hc.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s = %d: %s", url, resp.StatusCode, b)
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
}
