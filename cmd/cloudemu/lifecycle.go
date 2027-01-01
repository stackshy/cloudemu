//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/server/serverkit"
)

const (
	stateFileName     = "state.json"
	logFileName       = "cloudemu.log"
	endpointsFileName = "endpoints.json"
	persistFileName   = "snapshot.json"
	initDirName       = "init.d"

	startupTimeout = 15 * time.Second
	stopTimeout    = 12 * time.Second
	healthInterval = 100 * time.Millisecond
	dialTimeout    = time.Second

	dirPerm  = 0o755
	filePerm = 0o600
)

// Sentinel errors so callers (and err113) get static, wrappable failures.
var (
	errTimeout     = errors.New("timed out")
	errNoEndpoints = errors.New("no endpoints to probe")
	errUnknownCmd  = errors.New("unknown lifecycle command")

	errUnexpectedArg = errors.New("unexpected argument")
	errHomeValue     = errors.New("--home needs a folder")
	errServeExited   = errors.New("serve exited during start")
)

// endpointOrder is the canonical provider order for probing and printing.
func endpointOrder() []string { return []string{provAWS, provAzure, provGCP, provOCI, provKubernetes} }

// daemonState is the run-dir record describing a running standalone server.
type daemonState struct {
	PID       int               `json:"pid"`
	Endpoints map[string]string `json:"endpoints"`
	StartedAt string            `json:"startedAt"`
	Args      []string          `json:"args"`
}

// runDir resolves the directory that holds the daemon's pid/log/endpoints.
// An explicit --home wins; otherwise it defaults to ~/.cloudemu.
func runDir(home string) (string, error) {
	if home != "" {
		return home, nil
	}

	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(h, ".cloudemu"), nil
}

func statePath(dir string) string     { return filepath.Join(dir, stateFileName) }
func logPath(dir string) string       { return filepath.Join(dir, logFileName) }
func endpointsPath(dir string) string { return filepath.Join(dir, endpointsFileName) }
func persistPath(dir string) string   { return filepath.Join(dir, persistFileName) }

// isDir reports whether path exists and is a directory.
func isDir(path string) bool {
	fi, err := os.Stat(path)

	return err == nil && fi.IsDir()
}

// hasFlag reports whether args contains --name / -name (bare or =value form).
func hasFlag(args []string, name string) bool {
	for _, a := range args {
		if a == "--"+name || a == "-"+name ||
			strings.HasPrefix(a, "--"+name+"=") || strings.HasPrefix(a, "-"+name+"=") {
			return true
		}
	}

	return false
}

func writeState(dir string, s daemonState) error {
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}

	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(statePath(dir), b, filePerm)
}

func readState(dir string) (daemonState, error) {
	var s daemonState

	b, err := os.ReadFile(statePath(dir))
	if err != nil {
		return s, err
	}

	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}

	return s, nil
}

func removeState(dir string) error {
	if err := os.Remove(statePath(dir)); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

// processAlive reports whether pid names a live process (signal 0 probe).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}

	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}

	return p.Signal(syscall.Signal(0)) == nil && !zombie(pid)
}

// zombie reports whether pid has exited but its parent never collected it. That
// is common in containers, where PID 1 is often `tail` or a shell and not an
// init, and signal 0 still succeeds for such a process. Only Linux has /proc;
// elsewhere init always collects it.
func zombie(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}

	// "pid (name) state ...", and the name may contain spaces and brackets.
	_, state, _ := strings.Cut(string(stat[bytes.LastIndexByte(stat, ')')+1:]), " ")

	return strings.HasPrefix(state, "Z")
}

// terminate stops another process (not our child) gracefully (SIGTERM), then
// escalates to SIGKILL if it hasn't exited within stopTimeout. Used by `stop`,
// where the target daemon was started by a previous CLI invocation and has been
// reparented to init (so it's reaped on death and signal-0 reports it gone).
func terminate(p *os.Process) error {
	_ = p.Signal(syscall.SIGTERM)

	if waitExit(p.Pid, stopTimeout) == nil {
		return nil
	}

	_ = p.Kill()

	return waitExit(p.Pid, stopTimeout)
}

// watchExit reaps a process we started in the background and closes the
// returned channel once it has exited, so start notices a serve that dies
// during start-up instead of waiting for its endpoints until the timeout.
func watchExit(cmd *exec.Cmd) <-chan struct{} {
	exited := make(chan struct{})

	go func() {
		_ = cmd.Wait()

		close(exited)
	}()

	return exited
}

// killChild stops a process we started (our direct child), reaping it so it
// doesn't linger as a zombie. SIGTERM first, escalate to SIGKILL after
// stopTimeout. exited is the child's watchExit channel; reaping through it is
// what makes this safe on the spawnServe failure path, where the CLI is still
// the child's parent.
func killChild(cmd *exec.Cmd, exited <-chan struct{}) {
	_ = cmd.Process.Signal(syscall.SIGTERM)

	select {
	case <-exited:
	case <-time.After(stopTimeout):
		_ = cmd.Process.Kill()

		<-exited
	}
}

// daemonReachable reports whether the recorded endpoints answer. It's a portable
// identity check that guards against a recycled PID (a live but unrelated
// process) before we signal it. It TCP-probes the first present endpoint: a
// plain accept works regardless of provider mix, TLS, or whether the admin
// control plane is mounted (which /_cloudemu/health depends on).
func daemonReachable(eps map[string]string) bool {
	for _, k := range endpointOrder() {
		if ep := eps[k]; ep != "" {
			if hp, err := hostPortOf(ep); err == nil {
				return pollTCP(hp, dialTimeout) == nil
			}
		}
	}

	return false
}

// pollTCP polls until a TCP connection to hostPort succeeds or timeout elapses.
// It confirms a listener is accepting without needing TLS trust or the admin
// control plane: serve binds every listener before writing the endpoints file,
// so "accepts a connection" is a sufficient, admin-independent readiness signal.
func pollTCP(hostPort string, timeout time.Duration) error {
	var dialer net.Dialer

	deadline := time.Now().Add(timeout)

	for {
		ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
		conn, err := dialer.DialContext(ctx, "tcp", hostPort)

		cancel()

		if err == nil {
			_ = conn.Close()

			return nil
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("waiting for %s to accept connections: %w", hostPort, errTimeout)
		}

		time.Sleep(healthInterval)
	}
}

// waitServerReady blocks until every present endpoint is accepting TCP
// connections. A TCP-accept probe is used for all providers (not an HTTP
// /_cloudemu/health check) so readiness does not depend on the admin control
// plane being mounted. Otherwise `start --admin=false` would boot a healthy
// server the probe could never see, time out, and kill it.
func waitServerReady(eps map[string]string, timeout time.Duration) error {
	present := 0

	for _, k := range endpointOrder() {
		ep := eps[k]
		if ep == "" {
			continue
		}

		present++

		hp, err := hostPortOf(ep)
		if err != nil {
			return err
		}

		if err := pollTCP(hp, timeout); err != nil {
			return err
		}
	}

	if present == 0 {
		return errNoEndpoints
	}

	return nil
}

// hostPortOf extracts host:port from an endpoint URL.
func hostPortOf(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}

	return u.Host, nil
}

// splitHomeFlag extracts --home / --home=value (also single-dash) from args and
// returns the value plus the remaining args to forward to `serve`.
func splitHomeFlag(args []string) (home string, rest []string) {
	rest = make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		a := args[i]

		switch {
		case a == "--home" || a == "-home":
			if i+1 < len(args) {
				home = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--home="):
			home = strings.TrimPrefix(a, "--home=")
		case strings.HasPrefix(a, "-home="):
			home = strings.TrimPrefix(a, "-home=")
		default:
			rest = append(rest, a)
		}
	}

	return home, rest
}

// homeWithoutValue reports a --home without a folder, such as --home "$UNSET". It
// must not fall back to the default run dir, which delete would then remove.
func homeWithoutValue(args []string) bool {
	for i, a := range args {
		switch a {
		case "--home=", "-home=":
			return true
		case "--home", "-home":
			if i+1 == len(args) || args[i+1] == "" {
				return true
			}
		}
	}

	return false
}

// newVerbFlags starts the flag set of a verb that works on the run dir. The caller
// adds the verb's own options and parses with parseVerbFlags.
func newVerbFlags(verb, about string) (fs *flag.FlagSet, home *string) {
	fs = flag.NewFlagSet(verb, flag.ContinueOnError)
	home = fs.String("home", "", "run directory (default ~/.cloudemu)")

	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "Usage: cloudemu %s [flags]\n\n%s\n\nFlags:\n", verb, about)
		fs.PrintDefaults()
	}

	return fs, home
}

// parseVerbFlags parses args and refuses what is not an option of the verb. It
// returns flag.ErrHelp for --help, so the verb must stop on any error.
func parseVerbFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}

	if homeWithoutValue(args) {
		return errHomeValue
	}

	if fs.NArg() > 0 {
		return fmt.Errorf("%w: %q (see: cloudemu %s --help)", errUnexpectedArg, fs.Arg(0), fs.Name())
	}

	return nil
}

// stripFlag removes every occurrence of a flag (both --flag / -flag forms) from
// args. When takesValue is set, the following token is dropped too (unless the
// flag used --flag=value form). Used to drop serve flags that `start` manages
// itself (--endpoints-file, --quiet): forwarding a user-supplied one would win
// under Go's last-wins flag parsing and break start's readiness handshake.
func stripFlag(args []string, name string, takesValue bool) []string {
	out := make([]string, 0, len(args))

	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--"+name || a == "-"+name {
			if takesValue && i+1 < len(args) {
				i++
			}

			continue
		}

		if strings.HasPrefix(a, "--"+name+"=") || strings.HasPrefix(a, "-"+name+"=") {
			continue
		}

		out = append(out, a)
	}

	return out
}

// readEndpoints loads and prunes the endpoints file serve writes on startup.
// Each endpoint comes back as the URL to dial: serve records its listen
// address, and one bound to all interfaces (a container, --host 0.0.0.0) is
// reached on loopback, the address its certificate names.
func readEndpoints(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	raw := map[string]string{}
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, err
	}

	out := make(map[string]string, len(raw))

	for k, v := range raw {
		if v != "" {
			out[k] = dialURL(v)
		}
	}

	return out, nil
}

// dialURL turns a listen endpoint (scheme://host:port, or host:port for gRPC)
// into the one a client on this machine dials, through serverkit.DialHost.
func dialURL(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		host := serverkit.DialHost(u.Hostname())
		if u.Port() != "" {
			host = net.JoinHostPort(host, u.Port())
		}

		u.Host = host

		return u.String()
	}

	if host, port, err := net.SplitHostPort(endpoint); err == nil {
		return net.JoinHostPort(serverkit.DialHost(host), port)
	}

	return endpoint
}

// waitForEndpoints polls the endpoints file until serve has written it. It
// returns errServeExited as soon as exited closes; a nil exited never does.
func waitForEndpoints(path string, timeout time.Duration, exited <-chan struct{}) (map[string]string, error) {
	deadline := time.Now().Add(timeout)

	for {
		eps, err := readEndpoints(path)
		if err == nil && len(eps) > 0 {
			return eps, nil
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("waiting for endpoints file %s: %w", path, errTimeout)
		}

		select {
		case <-exited:
			return nil, errServeExited
		case <-time.After(healthInterval):
		}
	}
}

func printEndpoints(eps map[string]string) {
	fmt.Println("─────────────────")

	for _, k := range endpointOrder() {
		if ep := eps[k]; ep != "" {
			fmt.Printf("  %-11s %s\n", k, ep)
		}
	}
}

// runStart launches `cloudemu serve` as a detached background process and waits
// for it to become ready. Remaining args (after --home) pass through to serve.
func runStart(args []string) error {
	home, rest := splitHomeFlag(args)

	// start owns --endpoints-file (it points serve at the run dir so the readiness
	// handshake can find it) and always adds --quiet; drop any user-supplied copies
	// so last-wins flag parsing can't redirect the file or duplicate the flag.
	rest = stripFlag(rest, "endpoints-file", true)
	rest = stripFlag(rest, "quiet", false)
	// start also manages the persistence snapshot path under the run dir; drop a
	// user --state-file so it can't point elsewhere.
	rest = stripFlag(rest, "state-file", true)
	// start also owns where the admin token goes, so the snapshot, net and cost
	// commands can read it from the run dir under --enforce-auth.
	rest = stripFlag(rest, "admin-token-file", true)
	// It also owns where the Azure certificate goes, so those commands can
	// use the Azure listener when it is the only one.
	rest = stripFlag(rest, "azure-cert-file", true)

	dir, err := runDir(home)
	if err != nil {
		return err
	}

	rest = append(rest, "--admin-token-file", adminTokenPath(dir), "--azure-cert-file", azureCertPath(dir))

	// Opt-in persistence: if the user asked to persist, point serve at a snapshot
	// file in the run dir (and imply --persist when only --persist-metadata-only
	// is given).
	if hasFlag(rest, "persist") || hasFlag(rest, "persist-metadata-only") {
		if !hasFlag(rest, "persist") {
			rest = append(rest, "--persist")
		}

		rest = append(rest, "--state-file", persistPath(dir))
	}

	// Auto-load a drop-in init.d under the run dir (docker-entrypoint.d style)
	// unless the user pointed --init-dir elsewhere.
	if !hasFlag(rest, "init-dir") {
		if d := filepath.Join(dir, initDirName); isDir(d) {
			rest = append(rest, "--init-dir", d)
		}
	}

	if s, rErr := readState(dir); rErr == nil && processAlive(s.PID) && daemonReachable(s.Endpoints) {
		fmt.Printf("cloudemu already running (pid %d)\n", s.PID)
		printEndpoints(s.Endpoints)

		return nil
	}

	if mkErr := os.MkdirAll(dir, dirPerm); mkErr != nil {
		return mkErr
	}

	epPath := endpointsPath(dir)
	_ = os.Remove(epPath) // drop a stale file so waitForEndpoints sees the fresh one
	// A token left by an earlier --enforce-auth run must not outlive it; serve
	// writes a fresh one only when auth is on. Likewise the certificate of an
	// earlier Azure listener.
	_ = os.Remove(adminTokenPath(dir))
	_ = os.Remove(azureCertPath(dir))

	eps, err := spawnServe(dir, rest, epPath)
	if err != nil {
		return err
	}

	fmt.Println("cloudemu: running")
	printEndpoints(eps)

	return nil
}

// spawnServe forks the detached serve process, waits for readiness, records the
// run state, and returns the resolved endpoints. On a readiness failure it
// stops the child and surfaces the log path.
func spawnServe(dir string, serveArgs []string, epPath string) (map[string]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}

	logF, err := os.OpenFile(logPath(dir), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm)
	if err != nil {
		return nil, err
	}
	defer logF.Close()

	full := append([]string{"serve", "--endpoints-file", epPath, "--quiet"}, serveArgs...)
	cmd := exec.CommandContext(context.Background(), exe, full...)
	cmd.Stdout = logF
	cmd.Stderr = logF
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}

	if startErr := cmd.Start(); startErr != nil {
		return nil, startErr
	}

	exited := watchExit(cmd)

	eps, readyErr := waitForEndpoints(epPath, startupTimeout, exited)
	if errors.Is(readyErr, errServeExited) {
		return nil, serveExitError(dir, cmd)
	}

	if readyErr == nil {
		readyErr = waitServerReady(eps, startupTimeout)
	}

	if readyErr != nil {
		killChild(cmd, exited) // don't leave an untracked, detached child

		return nil, fmt.Errorf("cloudemu failed to start (see %s): %w", logPath(dir), readyErr)
	}

	state := daemonState{
		PID:       cmd.Process.Pid,
		Endpoints: eps,
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Args:      serveArgs,
	}

	// A persisted state is what makes the daemon findable by stop/status; if we
	// can't record it, kill the child rather than orphan it.
	if err := writeState(dir, state); err != nil {
		killChild(cmd, exited)

		return nil, fmt.Errorf("failed to persist daemon state (daemon killed): %w", err)
	}

	return eps, nil
}

// serveExitError reports a serve that exited during start with what it wrote
// to its log, such as an unreadable state file. Call it after the child's
// watchExit channel closed.
func serveExitError(dir string, cmd *exec.Cmd) error {
	out, err := os.ReadFile(logPath(dir))
	if err != nil {
		return fmt.Errorf("%w (%s), see %s", errServeExited, cmd.ProcessState, logPath(dir))
	}

	return fmt.Errorf("%w (%s):\n%s", errServeExited, cmd.ProcessState, strings.TrimSpace(string(out)))
}

// runStop signals the running daemon to shut down and waits for it to exit.
func runStop(args []string) error {
	fs, home := newVerbFlags(cmdStop, "Stop the background emulator.")
	if err := parseVerbFlags(fs, args); err != nil {
		return ignoreHelp(err)
	}

	dir, err := runDir(*home)
	if err != nil {
		return err
	}

	return stopDaemon(dir)
}

// stopDaemon stops the daemon of the run dir, or cleans up a stale state.
func stopDaemon(dir string) error {
	s, err := readState(dir)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("cloudemu is not running")

		return nil
	}

	if err != nil {
		return fmt.Errorf("reading state (daemon may still be running): %w", err)
	}

	// Treat a dead pid, or a live pid whose endpoints don't answer (PID reused
	// by an unrelated process), as stale: clean up without signaling it.
	if !processAlive(s.PID) || !daemonReachable(s.Endpoints) {
		_ = removeState(dir)

		fmt.Println("cloudemu is not running (cleaned up stale state)")

		return nil
	}

	proc, err := os.FindProcess(s.PID)
	if err != nil {
		return err
	}

	if err := terminate(proc); err != nil {
		return fmt.Errorf("stopping pid %d: %w", s.PID, err)
	}

	_ = removeState(dir)

	fmt.Printf("cloudemu stopped (pid %d)\n", s.PID)

	return nil
}

// waitExit blocks until pid is no longer alive or timeout elapses.
func waitExit(pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	for processAlive(pid) {
		if time.Now().After(deadline) {
			return fmt.Errorf("waiting for pid %d to exit: %w", pid, errTimeout)
		}

		time.Sleep(healthInterval)
	}

	return nil
}

// runStatus reports whether the daemon is running and its endpoints.
func runStatus(args []string) error {
	fs, home := newVerbFlags(cmdStatus, "Show whether the background emulator is running and its endpoints.")
	if err := parseVerbFlags(fs, args); err != nil {
		return ignoreHelp(err)
	}

	dir, err := runDir(*home)
	if err != nil {
		return err
	}

	s, err := readState(dir)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("cloudemu: stopped")

		return nil
	}

	if err != nil {
		return fmt.Errorf("reading state (daemon may still be running): %w", err)
	}

	if !processAlive(s.PID) {
		fmt.Println("cloudemu: stopped")

		return nil
	}

	fmt.Printf("cloudemu: running (pid %d, since %s)\n", s.PID, s.StartedAt)
	printEndpoints(s.Endpoints)

	return nil
}

// parseLogsFlags returns the run dir and whether to follow the log.
func parseLogsFlags(args []string) (dir string, follow bool, err error) {
	fs, home := newVerbFlags(cmdLogs, "Print the log of the background emulator.")

	fs.BoolVar(&follow, "f", false, "keep printing new output")
	fs.BoolVar(&follow, "follow", false, "same as -f")

	if parseErr := parseVerbFlags(fs, args); parseErr != nil {
		return "", false, parseErr
	}

	dir, err = runDir(*home)

	return dir, follow, err
}

// runLogs prints the daemon log, optionally following new output with -f.
func runLogs(args []string) error {
	dir, follow, err := parseLogsFlags(args)
	if err != nil {
		return ignoreHelp(err)
	}

	return tailLog(logPath(dir), follow)
}

// runDelete stops the daemon (if running) and removes only cloudemu's own files
// from the run directory. Never a blanket RemoveAll of a user-supplied --home.
func runDelete(args []string) error {
	fs, home := newVerbFlags(cmdDelete, "Stop the background emulator and remove its state and log. Saved snapshots stay.")
	if err := parseVerbFlags(fs, args); err != nil {
		return ignoreHelp(err)
	}

	dir, err := runDir(*home)
	if err != nil {
		return err
	}

	if err := stopDaemon(dir); err != nil {
		return err
	}

	for _, p := range []string{statePath(dir), logPath(dir), endpointsPath(dir), persistPath(dir), adminTokenPath(dir), azureCertPath(dir)} {
		if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
			return rmErr
		}
	}

	if err := os.RemoveAll(persist.StateDataDir(persistPath(dir))); err != nil {
		return err
	}

	// Remove the dir only if it's now empty (ignore "not empty" / "not exist").
	_ = os.Remove(dir)

	fmt.Printf("cloudemu: removed cloudemu files under %s\n", dir)

	return nil
}

// tailLog prints the log file. When follow is set it streams appended output
// until interrupted, re-seeking to the start if the log is truncated (e.g. a
// restart reopens it with O_TRUNC).
func tailLog(path string, follow bool) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("no log at %s: %w", path, err)
	}
	defer f.Close()

	offset, err := io.Copy(os.Stdout, f)
	if err != nil {
		return err
	}

	if !follow {
		return nil
	}

	for {
		time.Sleep(healthInterval)

		fi, err := f.Stat()
		if err != nil {
			return err
		}

		if fi.Size() < offset {
			if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
				return seekErr
			}

			offset = 0
		}

		n, err := io.Copy(os.Stdout, f)
		if err != nil {
			return err
		}

		offset += n
	}
}

// runLifecycle dispatches the start/stop/status/logs/delete subcommands.
func runLifecycle(cmd string, args []string) error {
	switch cmd {
	case cmdStart:
		return runStart(args)
	case cmdStop:
		return runStop(args)
	case cmdStatus:
		return runStatus(args)
	case cmdLogs:
		return runLogs(args)
	case cmdDelete:
		return runDelete(args)
	default:
		return fmt.Errorf("%w: %q", errUnknownCmd, cmd)
	}
}
