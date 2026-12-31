//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

func TestRunDir(t *testing.T) {
	// Explicit --home wins.
	got, err := runDir("/tmp/custom-home")
	if err != nil || got != "/tmp/custom-home" {
		t.Fatalf("runDir(explicit) = %q, %v", got, err)
	}

	// Empty falls back to ~/.cloudemu.
	home, err := os.UserHomeDir()
	if err != nil {
		servetest.ToolUnusable(t, "home", err.Error())
	}

	got, err = runDir("")
	if err != nil || got != filepath.Join(home, ".cloudemu") {
		t.Fatalf("runDir(default) = %q, %v; want %q", got, err, filepath.Join(home, ".cloudemu"))
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()

	want := daemonState{
		PID:       4321,
		Endpoints: map[string]string{"aws": "http://127.0.0.1:4566"},
		StartedAt: "2026-08-06T00:00:00Z",
		Args:      []string{"--region", "eu-west-1"},
	}
	if err := writeState(dir, want); err != nil {
		t.Fatalf("writeState: %v", err)
	}

	got, err := readState(dir)
	if err != nil {
		t.Fatalf("readState: %v", err)
	}
	if got.PID != want.PID || got.Endpoints["aws"] != want.Endpoints["aws"] ||
		got.StartedAt != want.StartedAt || len(got.Args) != 2 {
		t.Fatalf("readState = %+v, want %+v", got, want)
	}

	if err := removeState(dir); err != nil {
		t.Fatalf("removeState: %v", err)
	}
	if _, err := readState(dir); err == nil {
		t.Fatal("readState after remove: expected error, got nil")
	}
}

func TestReadStateMissing(t *testing.T) {
	if _, err := readState(t.TempDir()); err == nil {
		t.Fatal("expected error reading state from empty dir")
	}
}

func TestProcessAlive(t *testing.T) {
	// The test process itself is alive.
	if !processAlive(os.Getpid()) {
		t.Fatal("processAlive(self) = false, want true")
	}

	// PID 0 / a very unlikely PID is not a live cloudemu process.
	if processAlive(-1) {
		t.Fatal("processAlive(-1) = true, want false")
	}
}

// A daemon in a container without an init stays a zombie after it exits.
func TestProcessAliveIgnoresZombies(t *testing.T) {
	if runtime.GOOS != "linux" {
		servetest.ToolUnusable(t, "proc", "zombie detection reads /proc, which only Linux has")
	}

	cmd := exec.Command("true")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	defer func() { _ = cmd.Wait() }()

	// Not waited for yet, so it becomes a zombie once it exits.
	if err := waitExit(cmd.Process.Pid, stopTimeout); err != nil {
		t.Fatalf("an exited process still counts as alive: %v", err)
	}
}

func TestSplitHomeFlag(t *testing.T) {
	// --home is extracted; the rest passes through to serve untouched.
	home, rest := splitHomeFlag([]string{"--home", "/tmp/h", "--region", "eu-west-1", "--aws-port", "4600"})
	if home != "/tmp/h" {
		t.Fatalf("home = %q, want /tmp/h", home)
	}
	if len(rest) != 4 || rest[0] != "--region" || rest[2] != "--aws-port" {
		t.Fatalf("rest = %v, want [--region eu-west-1 --aws-port 4600]", rest)
	}

	// --home=value form.
	home, rest = splitHomeFlag([]string{"--home=/tmp/h2", "--quiet"})
	if home != "/tmp/h2" || len(rest) != 1 || rest[0] != "--quiet" {
		t.Fatalf("splitHomeFlag(=form) home=%q rest=%v", home, rest)
	}

	// Absent → empty home, all args pass through.
	home, rest = splitHomeFlag([]string{"--region", "us-east-1"})
	if home != "" || len(rest) != 2 {
		t.Fatalf("splitHomeFlag(absent) home=%q rest=%v", home, rest)
	}
}

func TestHostPortOf(t *testing.T) {
	hp, err := hostPortOf("https://127.0.0.1:4568")
	if err != nil || hp != "127.0.0.1:4568" {
		t.Fatalf("hostPortOf = %q, %v", hp, err)
	}
}

func TestStripFlag(t *testing.T) {
	// --endpoints-file (with value) and --quiet are dropped; everything else stays.
	in := []string{"--endpoints-file", "/user/eps.json", "--region", "eu-west-1", "--quiet", "--aws-port", "4600"}
	got := stripFlag(in, "endpoints-file", true)
	got = stripFlag(got, "quiet", false)

	want := []string{"--region", "eu-west-1", "--aws-port", "4600"}
	if len(got) != len(want) {
		t.Fatalf("stripFlag = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("stripFlag = %v, want %v", got, want)
		}
	}

	// --endpoints-file=value form is dropped too.
	if got := stripFlag([]string{"--endpoints-file=/x", "--region", "us-east-1"}, "endpoints-file", true); len(got) != 2 || got[0] != "--region" {
		t.Fatalf("stripFlag(=form) = %v", got)
	}
}

func TestReadEndpointsPrunesEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "eps.json")
	if err := os.WriteFile(path, []byte(`{"aws":"http://x:1","azure":"","gcp":"http://y:2"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	eps, err := readEndpoints(path)
	if err != nil {
		t.Fatalf("readEndpoints: %v", err)
	}
	if len(eps) != 2 || eps["aws"] == "" || eps["gcp"] == "" {
		t.Fatalf("readEndpoints = %v, want aws+gcp only", eps)
	}
}

// A daemon or container bound to all interfaces records 0.0.0.0 or :: in its
// endpoints file; every verb must dial loopback, which its certificate names.
func TestDialURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://0.0.0.0:4566":      "http://127.0.0.1:4566",
		"https://0.0.0.0:45747":    "https://127.0.0.1:45747",
		"https://[::]:4568":        "https://127.0.0.1:4568",
		"http://:4569":             "http://127.0.0.1:4569",
		"http://0.0.0.0":           "http://127.0.0.1",
		"0.0.0.0:50004":            "127.0.0.1:50004",
		"[::]:50004":               "127.0.0.1:50004",
		"http://127.0.0.1:4566":    "http://127.0.0.1:4566",
		"https://[::1]:4568":       "https://[::1]:4568",
		"https://myhost:4568/base": "https://myhost:4568/base",
		"http://192.168.1.5:4566":  "http://192.168.1.5:4566",
	} {
		if got := dialURL(in); got != want {
			t.Errorf("dialURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReadEndpointsDialsLoopback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "eps.json")
	if err := os.WriteFile(path, []byte(`{"aws":"http://0.0.0.0:1","azure":"https://[::]:2","gcpGrpc":"0.0.0.0:3"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	eps, err := readEndpoints(path)
	if err != nil {
		t.Fatalf("readEndpoints: %v", err)
	}

	want := map[string]string{"aws": "http://127.0.0.1:1", "azure": "https://127.0.0.1:2", "gcpGrpc": "127.0.0.1:3"}
	if fmt.Sprint(eps) != fmt.Sprint(want) {
		t.Fatalf("readEndpoints = %v, want %v", eps, want)
	}
}

func TestWaitForEndpointsTimeout(t *testing.T) {
	if _, err := waitForEndpoints(filepath.Join(t.TempDir(), "never.json"), 200*time.Millisecond, nil); err == nil {
		t.Fatal("waitForEndpoints(absent) = nil, want timeout")
	}
}

// TestWaitForEndpointsNoticesExit: a serve that exits during start fails the
// wait at once instead of after the start-up timeout.
func TestWaitForEndpointsNoticesExit(t *testing.T) {
	exited := make(chan struct{})
	close(exited)

	start := time.Now()

	_, err := waitForEndpoints(filepath.Join(t.TempDir(), "never.json"), time.Minute, exited)
	if !errors.Is(err, errServeExited) || time.Since(start) > 10*time.Second {
		t.Fatalf("waitForEndpoints after the child exited = %v after %s, want errServeExited at once", err, time.Since(start))
	}
}

func TestWaitServerReady(t *testing.T) {
	// M1 regression guard: readiness is a plain TCP-accept probe, so an AWS
	// endpoint that is NOT serving /_cloudemu/health (e.g. `serve --admin=false`,
	// modeled here by a bare listener with no HTTP handler) is still seen as
	// ready. It must not time out and get the healthy server killed.
	awsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer awsLn.Close()
	if err := waitServerReady(map[string]string{"aws": "http://" + awsLn.Addr().String()}, time.Second); err != nil {
		t.Fatalf("waitServerReady(aws, no admin plane) = %v", err)
	}

	// A self-signed HTTPS endpoint is probed the same way (TCP accept).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := waitServerReady(map[string]string{"azure": "https://" + ln.Addr().String()}, time.Second); err != nil {
		t.Fatalf("waitServerReady(tcp) = %v", err)
	}

	// Empty set is an error.
	if err := waitServerReady(map[string]string{}, time.Second); err == nil {
		t.Fatal("waitServerReady(empty) = nil, want errNoEndpoints")
	}
}

func TestPollTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := pollTCP(ln.Addr().String(), time.Second); err != nil {
		t.Fatalf("pollTCP(open) = %v", err)
	}
	if err := pollTCP("127.0.0.1:1", 200*time.Millisecond); err == nil {
		t.Fatal("pollTCP(dead) = nil, want timeout")
	}
}

func TestWaitExit(t *testing.T) {
	// A never-alive pid returns immediately.
	if err := waitExit(-1, time.Second); err != nil {
		t.Fatalf("waitExit(dead) = %v", err)
	}
	// The test process itself is alive → times out.
	if err := waitExit(os.Getpid(), 200*time.Millisecond); err == nil {
		t.Fatal("waitExit(self) = nil, want timeout")
	}
}

func TestKillChildReaps(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		servetest.ToolUnusable(t, "sleep", err.Error())
	}
	if !processAlive(cmd.Process.Pid) {
		t.Fatal("child not alive after start")
	}

	killChild(cmd, watchExit(cmd)) // SIGTERM + reap (Wait), no zombie left behind

	if processAlive(cmd.Process.Pid) {
		t.Fatal("child still alive after killChild")
	}
}

func TestRunStopStaleState(t *testing.T) {
	dir := t.TempDir()
	// A state whose pid is not alive → runStop cleans it up, no signal sent.
	if err := writeState(dir, daemonState{PID: -1, Endpoints: map[string]string{"aws": "http://127.0.0.1:1"}}); err != nil {
		t.Fatal(err)
	}
	if err := runStop([]string{"--home", dir}); err != nil {
		t.Fatalf("runStop(stale) = %v", err)
	}
	if _, err := readState(dir); err == nil {
		t.Fatal("stale state.json should have been removed")
	}
}

// TestHelpAndUnknownOptionsChangeNothing: --help prints and an unknown option or
// a stray argument is refused, before a command touches the run dir.
func TestHelpAndUnknownOptionsChangeNothing(t *testing.T) {
	verbs := map[string]func([]string) error{
		cmdStop: runStop, cmdStatus: runStatus, cmdLogs: runLogs, cmdDelete: runDelete, cmdCost: runCost,
	}

	for name, run := range verbs {
		for _, tc := range []struct {
			args    []string
			wantErr bool
		}{
			{args: []string{"--help"}},
			{args: []string{"-h"}},
			{args: []string{"--jsn"}, wantErr: true},
			{args: []string{"stray"}, wantErr: true},
			{args: []string{"--home"}, wantErr: true},
			{args: []string{"--home="}, wantErr: true},
			{args: []string{"--home", ""}, wantErr: true},
		} {
			// The default run dir, so that a --home without a value is covered too.
			t.Setenv("HOME", t.TempDir())

			dir, err := runDir("")
			if err != nil {
				t.Fatal(err)
			}

			if err := os.MkdirAll(dir, dirPerm); err != nil {
				t.Fatal(err)
			}

			// A state that stop would clean up, and what delete would remove.
			if err := writeState(dir, daemonState{PID: -1}); err != nil {
				t.Fatal(err)
			}

			kept := []string{statePath(dir), logPath(dir), persistPath(dir)}
			for _, p := range kept[1:] {
				if err := os.WriteFile(p, []byte("keep"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if err := run(tc.args); (err != nil) != tc.wantErr {
				t.Errorf("%s %v = %v, want an error: %v", name, tc.args, err, tc.wantErr)
			}

			for _, p := range kept {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("%s %v touched the run dir: %v", name, tc.args, err)
				}
			}
		}
	}
}

func TestLogsFollowFlags(t *testing.T) {
	home := t.TempDir()

	for _, f := range []string{"-f", "-follow", "--follow"} {
		if dir, follow, err := parseLogsFlags([]string{f, "--home", home}); err != nil || !follow || dir != home {
			t.Errorf("parseLogsFlags(%s) = %q, %v, %v, want %q and following", f, dir, follow, err, home)
		}
	}

	if _, follow, err := parseLogsFlags([]string{"--home", home}); err != nil || follow {
		t.Errorf("parseLogsFlags without -f = %v, %v, want no following", follow, err)
	}
}

// TestHelpPrintsTheUsage: --help shows how to call the command.
func TestHelpPrintsTheUsage(t *testing.T) {
	for name, run := range map[string]func([]string) error{
		cmdStop: runStop, cmdStatus: runStatus, cmdLogs: runLogs, cmdDelete: runDelete, cmdCost: runCost,
	} {
		out, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
		if err != nil {
			t.Fatal(err)
		}

		old := os.Stderr
		os.Stderr = out
		runErr := run([]string{"--help"})
		os.Stderr = old
		_ = out.Close()

		b, err := os.ReadFile(out.Name())
		if err != nil {
			t.Fatal(err)
		}

		if got := string(b); runErr != nil || !strings.Contains(got, "Usage: cloudemu "+name+" [flags]") || !strings.Contains(got, "-home") {
			t.Errorf("%s --help = %v, printed %q", name, runErr, got)
		}
	}
}

func TestRunStartAlreadyRunning(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()

	// State pointing at ourselves (alive) with a reachable endpoint → runStart
	// must short-circuit without spawning a new server.
	if err := writeState(dir, daemonState{PID: os.Getpid(), Endpoints: map[string]string{"aws": srv.URL}}); err != nil {
		t.Fatal(err)
	}
	if err := runStart([]string{"--home", dir}); err != nil {
		t.Fatalf("runStart(already-running) = %v", err)
	}
	s, err := readState(dir)
	if err != nil || s.PID != os.Getpid() {
		t.Fatalf("runStart overwrote state: %+v (%v)", s, err)
	}
}

func TestRunLifecycleUnknown(t *testing.T) {
	if err := runLifecycle("bogus", nil); err == nil {
		t.Fatal("runLifecycle(bogus) = nil, want error")
	}
}

// TestCLILifecycle holds the background daemon rows: `cloudemu start`,
// `status`, `logs`, `stop` and `delete` as a user runs them.
func TestCLILifecycle(t *testing.T) {
	runServeRows(t, []serveRow{
		// The instance only supplies the harness's cloudemu binary; the row
		// runs its own daemon under a private --home.
		{Name: "CL7", Leg: servetest.LegAWS, Opts: []servetest.Option{servetest.WithProviders(servetest.AWS)}, Run: cliLifecycle},
	})
}

// cliLifecycle is CL7: start a persisting daemon, see it running, create a
// bucket, read its log, stop it, start it again with the bucket still there,
// delete it.
func cliLifecycle(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	home := t.TempDir()
	port := servetest.Port(t)
	start := []string{"start", "--home", home, "--persist", "--providers", "aws", "--aws-port", port, "--k8s-port", ""}

	t.Cleanup(func() { _, _ = inst.CLI(context.Background(), "delete", "--home", home) })

	if _, err := cloudemuVerb(ctx, inst, start...); err != nil {
		return err
	}

	if out, err := cloudemuVerb(ctx, inst, "status", "--home", home); err != nil || strings.Count(out, "cloudemu: running") != 1 {
		return fmt.Errorf("%w: status after start = %q, %v", errUnexpected, out, err)
	}

	daemon := s3.NewFromConfig(sdkconfig.AWS("http://127.0.0.1:"+port, "us-east-1", "test", "test", ""), func(o *s3.Options) {
		o.UsePathStyle = true
	})

	if _, err := daemon.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String("cl7-bucket")}); err != nil {
		return fmt.Errorf("CreateBucket on the daemon: %w", err)
	}

	if _, err := cloudemuVerb(ctx, inst, "logs", "--home", home); err != nil {
		return err
	}

	if _, err := cloudemuVerb(ctx, inst, "stop", "--home", home); err != nil {
		return err
	}

	if out, err := cloudemuVerb(ctx, inst, "status", "--home", home); err != nil || !strings.Contains(out, "stopped") {
		return fmt.Errorf("%w: status after stop = %q, %v", errUnexpected, out, err)
	}

	if _, err := cloudemuVerb(ctx, inst, start...); err != nil {
		return err
	}

	if _, err := daemon.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String("cl7-bucket")}); err != nil {
		return fmt.Errorf("bucket after restart: %w", err)
	}

	if _, err := cloudemuVerb(ctx, inst, "delete", "--home", home); err != nil {
		return err
	}

	if out, err := cloudemuVerb(ctx, inst, "status", "--home", home); err != nil || !strings.Contains(out, "stopped") {
		return fmt.Errorf("%w: status after delete = %q, %v", errUnexpected, out, err)
	}

	left, err := savedFiles(persistPath(home))
	if err != nil {
		return err
	}

	if len(left) != 0 {
		return fmt.Errorf("%w: delete left %d files of the saved state in %s", errUnexpected, len(left), home)
	}

	return nil
}
