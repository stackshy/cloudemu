//go:build unix

package servetest

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Cloud names one listener. It equals the key serve writes in its endpoints file.
type Cloud string

// The listeners serve can start.
const (
	AWS     Cloud = "aws"
	Azure   Cloud = "azure"
	GCP     Cloud = "gcp"
	GCPGRPC Cloud = "gcp_grpc"
	OCI     Cloud = "oci"
	K8s     Cloud = "kubernetes"
)

// StopMode says how an instance stops.
type StopMode int

const (
	// StopGraceful sends SIGTERM and waits, like Ctrl-C or docker stop.
	StopGraceful StopMode = iota
	// StopCrash sends SIGKILL to the process group: nothing runs after it.
	StopCrash
)

// Exit is how a serve process or a cloudemu verb ended.
type Exit struct {
	Code   int
	Output string
	// Stopped is set by StartExpectExit when serve was still running at the
	// end of the wait and the harness stopped it.
	Stopped bool
}

// Instance is one running cloudemu serve: the binary, or a container of
// CLOUDEMU_IMAGE (Docker mode).
type Instance struct {
	URL        map[Cloud]string // from the endpoints file serve writes
	Home       string           // run dir: endpoints.json, admin-token and azure-cert.pem, as ~/.cloudemu
	AzureCA    string           // PEM the Azure listener presents
	StateFile  string           // host path of the state file; empty when it lives in a Docker named volume
	AdminToken string

	tb       testing.TB
	hc       *http.Client
	cfg      options
	bin      string
	ports    map[Cloud]string
	certFile string
	keyFile  string
	stateArg string // --state-file as serve sees it
	log      logBuffer
	proc     *process
	docker   *dockerMode // nil in binary mode
}

type options struct {
	clouds      []Cloud
	strategy    string
	stateFile   string
	enforceAuth bool
	adminToken  string
	defaultTLS  bool
	flags       []string
	logGap      *Gap
	leg         Leg
	inTestJob   bool
	volume      bool
	image       string // ImagePlain or ImageEngines; "" is ImagePlain
}

// Option configures Start.
type Option func(*options)

// WithProviders picks the listeners to start. The default is serve's own
// default set: AWS, Azure and GCP. GCPGRPC also starts GCP.
func WithProviders(c ...Cloud) Option {
	return func(o *options) { o.clouds = append([]Cloud(nil), c...) }
}

// WithPersist turns on --persist with the given strategy. The state file is
// <Home>/state.json unless WithStateFile names another.
func WithPersist(strategy string) Option {
	return func(o *options) { o.strategy = strategy }
}

// WithStateFile sets the --state-file path. In Docker mode a path outside
// the instance's temp dir is bind-mounted at the same path, so a test can
// write the file before the start or change its directory.
func WithStateFile(path string) Option {
	return func(o *options) { o.stateFile = path }
}

// WithVolume runs the image as its own user with a named volume at /data, and
// puts the state file there (/data/state.json) unless WithStateFile names
// another path in the volume. Docker mode only: in binary mode the test skips
// with servetest-skip(other-mode).
func WithVolume() Option {
	return func(o *options) { o.volume = true }
}

// WithEnforceAuth starts serve with --enforce-auth. An empty token lets serve
// generate one; Instance.AdminToken holds it either way.
func WithEnforceAuth(adminToken string) Option {
	return func(o *options) {
		o.enforceAuth = true
		o.adminToken = adminToken
	}
}

// WithDefaultTLS starts the Azure listener with serve's own self-signed
// certificate instead of the harness one. AzureCA is then the chain the
// listener presents.
func WithDefaultTLS() Option {
	return func(o *options) { o.defaultTLS = true }
}

// WithFlags appends serve flags.
func WithFlags(extra ...string) Option {
	return func(o *options) { o.flags = append(o.flags, extra...) }
}

// WithExpectedLog lets the log scan accept the findings g.Log names while the
// issues of g are open.
func WithExpectedLog(g *Gap) Option {
	return func(o *options) { o.logGap = g }
}

// WithImage picks the image a Docker-mode instance runs: ImagePlain
// (CLOUDEMU_IMAGE, the default) or ImageEngines (CLOUDEMU_ENGINES_IMAGE, the
// contrib/server image). An engines instance skips in binary mode with
// servetest-skip(other-mode), and without CLOUDEMU_ENGINES_IMAGE with
// servetest-skip(tool-missing), which fails a Real-user leg.
func WithImage(kind string) Option {
	return func(o *options) { o.image = kind }
}

// Options combines options into one, so a table can pass a leg and an image
// as one value.
func Options(opts ...Option) Option {
	return func(o *options) {
		for _, opt := range opts {
			opt(o)
		}
	}
}

// WithLeg declares the CI leg the instance runs in. Start fails without it.
func WithLeg(l Leg) Option {
	return func(o *options) { o.leg = l }
}

// InTestJob lets the instance start under CLOUDEMU_SERVE=guards too: guards
// and harness self-tests.
func InTestJob() Option {
	return func(o *options) { o.inTestJob = true }
}

const (
	serveHost          = "127.0.0.1"
	endpointsFileName  = "endpoints.json"
	adminTokenFileName = "admin-token"
	azureCertFileName  = "azure-cert.pem"
	readyTimeout       = 60 * time.Second
	gracefulTimeout    = 20 * time.Second
	exitTimeout        = 30 * time.Second
	expectExitTimeout  = 10 * time.Second
	pollInterval       = 20 * time.Millisecond
	startAttempts      = 3
	logTailLines       = 200
	saveTimeout        = 15 * time.Second
	settleInterval     = 200 * time.Millisecond
	stableReads        = 2
	dirMode            = 0o755
)

var (
	// ErrNotReady means serve exited or timed out before its listeners answered.
	ErrNotReady = errors.New("servetest: serve did not become ready")
	// ErrPortInUse means serve could not bind a port the harness picked.
	ErrPortInUse = errors.New("servetest: port in use")
)

// Start runs cloudemu serve and waits until every listener answers. The test's
// cleanup stops it, scans its log and, when the test failed, prints the last
// lines of the log.
func Start(tb testing.TB, opts ...Option) *Instance {
	tb.Helper()

	inst := newInstance(tb, opts)
	if err := inst.launch(); err != nil {
		tb.Fatalf("servetest: start serve: %v", err)
	}

	return inst
}

// StartExpectExit runs cloudemu serve and waits for it to exit on its own,
// for flag and start-up errors. A serve still running after the wait is
// stopped gracefully and the Exit is marked Stopped, so a test of a start
// that should fail reports how it ended instead of hanging.
func StartExpectExit(tb testing.TB, opts ...Option) Exit {
	tb.Helper()

	inst := newInstance(tb, opts)
	if err := inst.spawn(); err != nil {
		tb.Fatalf("servetest: start serve: %v", err)
	}

	select {
	case <-inst.proc.done:
		return inst.exit()
	case <-time.After(expectExitTimeout):
	}

	inst.stop(StopGraceful)

	exit := inst.exit()
	exit.Stopped = true

	return exit
}

func newInstance(tb testing.TB, opts []Option) *Instance {
	tb.Helper()

	cfg := options{clouds: []Cloud{AWS, Azure, GCP}}
	for _, opt := range opts {
		opt(&cfg)
	}

	admit(tb, cfg.leg, cfg.inTestJob)

	image := instanceImage(tb, cfg.image)
	if cfg.volume && image == "" {
		skipf(tb, markerOtherMode, "a named volume needs the Docker image (%s)", envImage)
	}

	if cfg.volume && cfg.enforceAuth && cfg.adminToken == "" {
		tb.Fatalf("servetest: WithVolume with WithEnforceAuth needs an explicit admin token; " +
			"the token file the image user writes is not readable on the host")
	}

	base := tb.TempDir()
	inst := &Instance{
		Home: filepath.Join(base, ".cloudemu"),
		tb:   tb,
		cfg:  cfg,
	}

	if err := os.MkdirAll(inst.Home, dirMode); err != nil {
		tb.Fatalf("servetest: %v", err)
	}

	tb.Cleanup(inst.cleanup)

	if image == "" {
		inst.bin = binary(tb)
	} else if err := inst.newDockerMode(image); err != nil {
		tb.Fatalf("servetest: Docker mode: %v", err)
	}

	inst.setStateFile(base)
	inst.allocatePorts()
	inst.writeAzureCert()

	return inst
}

// instanceImage is the image an instance runs, "" in binary mode: the engines
// image for WithImage(ImageEngines), else CLOUDEMU_IMAGE.
func instanceImage(tb testing.TB, kind string) string {
	tb.Helper()

	switch kind {
	case "", ImagePlain:
		return os.Getenv(envImage)
	case ImageEngines:
		return dockerImage(tb, ImageEngines)
	default:
		tb.Fatalf("servetest: image kind %q, want %s or %s", kind, ImagePlain, ImageEngines)

		return ""
	}
}

// setStateFile picks the state file: WithStateFile, else state.json in the
// instance's temp dir, else /data/state.json in the named volume.
func (i *Instance) setStateFile(base string) {
	switch {
	case i.cfg.strategy == "":
		return
	case i.cfg.volume:
		i.stateArg = i.cfg.stateFile
		if i.stateArg == "" {
			i.stateArg = containerStateFile
		}

		return
	case i.cfg.stateFile != "":
		i.StateFile = i.cfg.stateFile
	default:
		i.StateFile = filepath.Join(base, "state.json")
	}

	i.stateArg = i.servePath(i.StateFile)
}

// launch starts serve, picking new ports when one was taken between the pick
// and serve's bind.
func (i *Instance) launch() error {
	var err error

	for attempt := 1; attempt <= startAttempts; attempt++ {
		if err = i.spawn(); err == nil {
			err = i.waitReady()
		}

		if err == nil || !errors.Is(err, ErrPortInUse) {
			return err
		}

		i.allocatePorts()
	}

	return err
}

// Restart stops the instance and starts it again with the same ports, home,
// state file and flags.
func (i *Instance) Restart(how StopMode) {
	i.tb.Helper()

	i.Stop(how)

	if err := i.spawn(); err != nil {
		i.tb.Fatalf("servetest: restart serve: %v", err)
	}

	if err := i.waitReady(); err != nil {
		i.tb.Fatalf("servetest: restart serve: %v", err)
	}
}

// Stop stops the instance and returns how it ended.
func (i *Instance) Stop(how StopMode) Exit {
	i.tb.Helper()

	if i.proc == nil {
		i.tb.Fatalf("servetest: Stop on an instance that is not running")
	}

	i.stop(how)

	return i.exit()
}

// WaitSaved waits until serve has written the state file after since and no
// further save follows: the file's mtime is after since and stays the same
// over two more polls 200 ms apart. It never reads the contents, so it keeps
// working whatever the file's layout. Record since before the writes the
// save must hold.
func (i *Instance) WaitSaved(since time.Time) {
	i.tb.Helper()

	if i.StateFile == "" {
		i.tb.Fatalf("servetest: WaitSaved needs WithPersist and a state file on the host")
	}

	if err := waitSaved(i.StateFile, since, saveTimeout); err != nil {
		i.tb.Fatalf("%v", err)
	}
}

// Log returns everything serve wrote so far, across restarts.
func (i *Instance) Log() string { return i.log.String() }

// args is serve's command line. In Docker mode serve binds every interface of
// the container, advertises 127.0.0.1 and sees paths under /run/cloudemu.
func (i *Instance) args() []string {
	host := []string{"--host", serveHost}
	if i.docker != nil {
		host = []string{host[0], dockerBindHost, "--advertise-host", serveHost}
	}

	args := append(append([]string{"serve"}, host...),
		"--providers", strings.Join(i.providers(), ","),
		"--endpoints-file", i.servePath(filepath.Join(i.Home, endpointsFileName)),
		"--admin-token-file", i.servePath(filepath.Join(i.Home, adminTokenFileName)),
		"--azure-cert-file", i.servePath(filepath.Join(i.Home, azureCertFileName)),
		"--quiet",
		"--k8s-port", i.ports[K8s],
	)

	for _, c := range []Cloud{AWS, Azure, GCP, OCI, GCPGRPC} {
		if p, ok := i.ports[c]; ok {
			args = append(args, "--"+portFlag(c), p)
		}
	}

	if i.certFile != "" {
		args = append(args, "--tls-cert", i.servePath(i.certFile), "--tls-key", i.servePath(i.keyFile))
	}

	if i.cfg.strategy != "" {
		args = append(args, "--persist", "--state-file", i.stateArg, "--persist-strategy", i.cfg.strategy)
	}

	if i.cfg.enforceAuth {
		args = append(args, "--enforce-auth")
	}

	for _, f := range i.cfg.flags {
		args = append(args, i.serveFlag(f))
	}

	return args
}

// providers returns the --providers list for the requested listeners.
func (i *Instance) providers() []string {
	var out []string

	for _, c := range []Cloud{AWS, Azure, GCP, OCI} {
		if i.wants(c) || (c == GCP && i.wants(GCPGRPC)) {
			out = append(out, string(c))
		}
	}

	return out
}

func (i *Instance) wants(c Cloud) bool {
	for _, have := range i.cfg.clouds {
		if have == c {
			return true
		}
	}

	return false
}

func portFlag(c Cloud) string {
	if c == GCPGRPC {
		return "gcp-grpc-port"
	}

	return string(c) + "-port"
}

// env is the whole environment of serve and the cloudemu verbs: no real cloud
// setting reaches them.
func (i *Instance) env() []string {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Dir(i.Home)}
	if i.cfg.adminToken != "" {
		env = append(env, "CLOUDEMU_ADMIN_TOKEN="+i.cfg.adminToken)
	}

	return env
}

type process struct {
	cmd      *exec.Cmd
	done     chan struct{}
	logStart int
}

func (i *Instance) spawn() error {
	if err := os.Remove(filepath.Join(i.Home, endpointsFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if i.log.Len() > 0 {
		_, _ = i.log.Write([]byte("--- servetest: serve started again ---\n"))
	}

	var cmd *exec.Cmd

	if i.docker != nil {
		cmd = i.dockerCommand()
	} else {
		cmd = exec.Command(i.bin, i.args()...) //nolint:gosec,noctx // the harness runs its own build; the process outlives any request context
		cmd.Env = i.env()
	}

	cmd.Stdout = &i.log
	cmd.Stderr = &i.log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	p := &process{cmd: cmd, done: make(chan struct{}), logStart: i.log.Len()}

	if err := cmd.Start(); err != nil {
		return err
	}

	go func() {
		_ = cmd.Wait()

		close(p.done)
	}()

	i.proc = p

	return nil
}

// waitReady waits for the endpoints file serve writes after binding every
// listener, then dials each listener once.
func (i *Instance) waitReady() error {
	deadline := time.Now().Add(readyTimeout)
	path := filepath.Join(i.Home, endpointsFileName)

	for time.Now().Before(deadline) {
		select {
		case <-i.proc.done:
			if portTaken(i.runLog()) {
				return ErrPortInUse
			}

			return fmt.Errorf("%w: serve exited with code %d", ErrNotReady, i.proc.cmd.ProcessState.ExitCode())
		default:
		}

		urls, err := readEndpoints(path)
		if err == nil {
			return i.ready(urls)
		}

		time.Sleep(pollInterval)
	}

	return fmt.Errorf("%w within %s", ErrNotReady, readyTimeout)
}

func (i *Instance) ready(urls map[Cloud]string) error {
	if i.docker != nil {
		loopbackURLs(urls)
	}

	if err := dialAll(i.tb.Context(), urls); err != nil {
		return err
	}

	i.URL = urls

	if i.cfg.enforceAuth {
		token, err := i.readAdminToken()
		if err != nil {
			return fmt.Errorf("read admin token: %w", err)
		}

		i.AdminToken = token
	}

	if i.cfg.defaultTLS && i.URL[Azure] != "" {
		ca, err := presentedCA(i.tb.Context(), i.URL[Azure])
		if err != nil {
			return err
		}

		i.AzureCA = string(ca)
	}

	i.newHTTPClient()

	return nil
}

// readAdminToken reads the token file serve wrote in its run dir.
func (i *Instance) readAdminToken() (string, error) {
	path := filepath.Join(i.Home, adminTokenFileName)
	if i.docker != nil && i.docker.volume != "" {
		return i.containerFile(i.servePath(path))
	}

	b, err := os.ReadFile(path)

	return strings.TrimSpace(string(b)), err
}

func (i *Instance) running() bool {
	if i.proc == nil {
		return false
	}

	select {
	case <-i.proc.done:
		return false
	default:
		return true
	}
}

func (i *Instance) stop(how StopMode) {
	if !i.running() {
		return
	}

	if i.docker != nil {
		i.stopContainer(how)

		return
	}

	if how == StopGraceful {
		_ = syscall.Kill(-i.proc.cmd.Process.Pid, syscall.SIGTERM)

		select {
		case <-i.proc.done:
			return
		case <-time.After(gracefulTimeout):
			_, _ = i.log.Write([]byte("--- servetest: no exit after SIGTERM, sending SIGKILL ---\n"))
		}
	}

	killGroup(i.proc)

	<-i.proc.done
}

// killGroup sends SIGKILL to the process group of p.
func killGroup(p *process) {
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
}

func (i *Instance) exit() Exit {
	return Exit{Code: i.proc.cmd.ProcessState.ExitCode(), Output: i.runLog()}
}

// runLog is the log of the current or last run.
func (i *Instance) runLog() string {
	s := i.log.String()
	if i.proc == nil || i.proc.logStart > len(s) {
		return s
	}

	return s[i.proc.logStart:]
}

func (i *Instance) tail() string {
	lines := strings.Split(strings.TrimRight(i.log.String(), "\n"), "\n")
	if len(lines) > logTailLines {
		lines = lines[len(lines)-logTailLines:]
	}

	return "serve log (last lines):\n" + strings.Join(lines, "\n")
}

func (i *Instance) cleanup() {
	i.stop(StopGraceful)

	if i.docker != nil {
		i.cleanupDocker()
	}

	if i.hc != nil {
		i.hc.CloseIdleConnections()
	}

	checkLog(i.tb, i.log.String(), i.cfg.logGap)

	if i.tb.Failed() {
		if races := raceReports(i.log.String()); races != "" {
			i.tb.Log("serve data races:\n" + races)
		}

		i.tb.Log(i.tail())
	}
}

// logBuffer collects serve's stdout and stderr.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

func (l *logBuffer) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.Len()
}
