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
}

// Instance is one running cloudemu serve.
type Instance struct {
	URL        map[Cloud]string // from the endpoints file serve writes
	Home       string           // run dir: endpoints.json and admin-token, as ~/.cloudemu
	AzureCA    string           // PEM the Azure listener presents
	StateFile  string
	AdminToken string

	tb       testing.TB
	hc       *http.Client
	cfg      options
	bin      string
	ports    map[Cloud]string
	certFile string
	keyFile  string
	log      logBuffer
	proc     *process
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

// WithStateFile sets the --state-file path.
func WithStateFile(path string) Option {
	return func(o *options) { o.stateFile = path }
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
	readyTimeout       = 60 * time.Second
	gracefulTimeout    = 20 * time.Second
	exitTimeout        = 30 * time.Second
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
// for flag and start-up errors.
func StartExpectExit(tb testing.TB, opts ...Option) Exit {
	tb.Helper()

	inst := newInstance(tb, opts)
	if err := inst.spawn(); err != nil {
		tb.Fatalf("servetest: start serve: %v", err)
	}

	select {
	case <-inst.proc.done:
	case <-time.After(exitTimeout):
		tb.Fatalf("servetest: serve still running after %s, want it to exit", exitTimeout)
	}

	return inst.exit()
}

func newInstance(tb testing.TB, opts []Option) *Instance {
	tb.Helper()

	cfg := options{clouds: []Cloud{AWS, Azure, GCP}}
	for _, opt := range opts {
		opt(&cfg)
	}

	admit(tb, cfg.leg, cfg.inTestJob)

	if os.Getenv(envImage) != "" {
		tb.Fatalf("servetest: %s is set, but this harness only runs the binary so far", envImage)
	}

	base := tb.TempDir()
	inst := &Instance{
		Home: filepath.Join(base, ".cloudemu"),
		tb:   tb,
		cfg:  cfg,
		bin:  binary(tb),
	}

	if err := os.MkdirAll(inst.Home, dirMode); err != nil {
		tb.Fatalf("servetest: %v", err)
	}

	if cfg.strategy != "" {
		inst.StateFile = cfg.stateFile
		if inst.StateFile == "" {
			inst.StateFile = filepath.Join(base, "state.json")
		}
	}

	inst.allocatePorts()
	inst.writeAzureCert()
	tb.Cleanup(inst.cleanup)

	return inst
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
		i.tb.Fatalf("servetest: WaitSaved needs WithPersist")
	}

	var (
		last   time.Time
		stable int
	)

	for deadline := time.Now().Add(saveTimeout); time.Now().Before(deadline); {
		fi, err := os.Stat(i.StateFile)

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
			return
		}

		time.Sleep(settleInterval)
	}

	i.tb.Fatalf("servetest: state file %s not saved after %s within %s",
		i.StateFile, since.Format(time.RFC3339Nano), saveTimeout)
}

// Log returns everything serve wrote so far, across restarts.
func (i *Instance) Log() string { return i.log.String() }

func (i *Instance) args() []string {
	args := []string{
		"serve",
		"--host", serveHost,
		"--providers", strings.Join(i.providers(), ","),
		"--endpoints-file", filepath.Join(i.Home, endpointsFileName),
		"--admin-token-file", filepath.Join(i.Home, adminTokenFileName),
		"--quiet",
		"--k8s-port", i.ports[K8s],
	}

	for _, c := range []Cloud{AWS, Azure, GCP, OCI, GCPGRPC} {
		if p, ok := i.ports[c]; ok {
			args = append(args, "--"+portFlag(c), p)
		}
	}

	if i.certFile != "" {
		args = append(args, "--tls-cert", i.certFile, "--tls-key", i.keyFile)
	}

	if i.cfg.strategy != "" {
		args = append(args, "--persist", "--state-file", i.StateFile, "--persist-strategy", i.cfg.strategy)
	}

	if i.cfg.enforceAuth {
		args = append(args, "--enforce-auth")
	}

	return append(args, i.cfg.flags...)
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

	cmd := exec.Command(i.bin, i.args()...) //nolint:gosec,noctx // the harness runs its own build; the process outlives any request context
	cmd.Env = i.env()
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
			if strings.Contains(i.runLog(), "address already in use") {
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
	if err := dialAll(i.tb.Context(), urls); err != nil {
		return err
	}

	i.URL = urls

	if i.cfg.enforceAuth {
		b, err := os.ReadFile(filepath.Join(i.Home, adminTokenFileName))
		if err != nil {
			return fmt.Errorf("read admin token: %w", err)
		}

		i.AdminToken = strings.TrimSpace(string(b))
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

	pgid := -i.proc.cmd.Process.Pid

	if how == StopGraceful {
		_ = syscall.Kill(pgid, syscall.SIGTERM)

		select {
		case <-i.proc.done:
			return
		case <-time.After(gracefulTimeout):
			_, _ = i.log.Write([]byte("--- servetest: no exit after SIGTERM, sending SIGKILL ---\n"))
		}
	}

	_ = syscall.Kill(pgid, syscall.SIGKILL)

	<-i.proc.done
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

	if i.hc != nil {
		i.hc.CloseIdleConnections()
	}

	checkLog(i.tb, i.log.String(), i.cfg.logGap)

	if i.tb.Failed() {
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
