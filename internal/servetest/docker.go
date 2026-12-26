//go:build unix

package servetest

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Docker mode runs serve as a container of CLOUDEMU_IMAGE, the way a user runs
// the image: every listener published on 127.0.0.1 with the same port inside
// and outside, serve bound to 0.0.0.0 and advertising 127.0.0.1. The
// instance's temp dir (run dir, certificates, state file) is bind-mounted at
// /run/cloudemu, so serve writes the endpoints file the host verbs read.
// Bind-mount instances run as the host user, because the image user writes
// state files 0600 that a Linux runner user could not read back; WithVolume
// instances keep the image user and a named volume at /data, the path B7 is
// about. A restart removes the container and runs a new one with the same
// ports, flags and volume.
const (
	dockerLabel        = "cloudemu.servetest"
	labelFlag          = "--label"
	containerRunDir    = "/run/cloudemu"
	containerDataDir   = "/data"
	containerStateFile = containerDataDir + "/state.json"
	dockerBindHost     = "0.0.0.0"
	dockerStopSeconds  = "20"
	dockerTimeout      = 60 * time.Second
	sharedDirMode      = 0o755
	sharedFileMode     = 0o644
	imageUserDirMode   = 0o777
	envAdminToken      = "CLOUDEMU_ADMIN_TOKEN" //nolint:gosec // an env var name, not a credential
)

// ErrDocker means a docker command failed.
var ErrDocker = errors.New("servetest: docker")

// dockerMode is the container side of an Instance.
type dockerMode struct {
	image   string
	prefix  string   // container and volume name prefix of this instance
	volume  string   // named volume at /data, "" for bind-mount instances
	current string   // the container of the current or last run
	live    []string // containers created and not yet removed
	runs    int
}

// dockerRun holds the label value of this test process, so cleanup and a
// manual `docker ps --filter label=cloudemu.servetest=<id>` find exactly the
// containers and volumes it made.
//
//nolint:gochecknoglobals // one id per test process, shared by every instance
var dockerRun struct {
	once sync.Once
	id   string
	seq  atomic.Int64
}

// dockerRunID returns the label value of this test process.
func dockerRunID() string {
	dockerRun.once.Do(func() {
		dockerRun.id = strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	})

	return dockerRun.id
}

// newDockerMode prepares the Docker side of an instance: a name prefix, the
// named volume when the instance asks for one, and modes on the bind-mounted
// dir that let the container user read the certificates and write the run dir.
func (i *Instance) newDockerMode(image string) error {
	d := &dockerMode{
		image:  image,
		prefix: "servetest-" + dockerRunID() + "-" + strconv.FormatInt(dockerRun.seq.Add(1), 10),
	}
	i.docker = d

	base := filepath.Dir(i.Home)
	if err := os.Chmod(base, sharedDirMode); err != nil {
		return err
	}

	if !i.cfg.volume {
		return nil
	}

	// The image user is not the owner of the run dir; it writes the endpoints
	// file there.
	if err := os.Chmod(i.Home, imageUserDirMode); err != nil {
		return err
	}

	d.volume = d.prefix + "-data"

	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	_, err := dockerCmd(ctx, "volume", "create", labelFlag, runLabel(), d.volume)

	return err
}

// dockerArgs is the docker run command line of one container.
func (i *Instance) dockerArgs(name string) []string {
	d := i.docker

	args := append([]string{dockerRunVerb}, runFlags(name)...)

	if d.volume == "" {
		args = append(args, "--user", strconv.Itoa(os.Getuid())+":"+strconv.Itoa(os.Getgid()))
	} else {
		args = append(args, "-v", d.volume+":"+containerDataDir)
	}

	for _, c := range listenerOrder() {
		if p, ok := i.ports[c]; ok {
			args = append(args, "-p", serveHost+":"+p+":"+p)
		}
	}

	args = append(args, "-v", filepath.Dir(i.Home)+":"+containerRunDir)

	if dir := i.outsideStateDir(); dir != "" {
		args = append(args, "-v", dir+":"+dir)
	}

	if i.cfg.adminToken != "" {
		args = append(args, "-e", envAdminToken) // value from the docker client's environment, off the command line
	}

	return append(append(args, d.image), i.args()...)
}

// outsideStateDir is the directory of a host state file outside the
// instance's temp dir, which the container sees at the same path; "" when
// the state file is in the temp dir, in a named volume or not set.
func (i *Instance) outsideStateDir() string {
	if i.StateFile == "" || i.servePath(i.StateFile) != i.StateFile {
		return ""
	}

	return filepath.Dir(i.StateFile)
}

// servePath maps a host path under the instance's temp dir to the path serve
// sees in the container. Other paths pass unchanged.
func (i *Instance) servePath(p string) string {
	if i.docker == nil || !filepath.IsAbs(p) {
		return p
	}

	rel, err := filepath.Rel(filepath.Dir(i.Home), p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}

	return path.Join(containerRunDir, filepath.ToSlash(rel))
}

// serveFlag maps the path in a flag value (--x /path or --x=/path).
func (i *Instance) serveFlag(arg string) string {
	if name, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(name, "-") {
		return name + "=" + i.servePath(value)
	}

	return i.servePath(arg)
}

// dockerCommand starts one container in the foreground: the docker client
// streams serve's output and exits with serve's exit code.
func (i *Instance) dockerCommand() *exec.Cmd {
	d := i.docker
	d.runs++
	d.current = d.prefix + "-" + strconv.Itoa(d.runs)
	d.live = append(d.live, d.current)

	// The container outlives any request context, so no CommandContext.
	cmd := exec.Command("docker", i.dockerArgs(d.current)...) //nolint:gosec,noctx // fixed docker command
	cmd.Env = i.dockerEnv()

	return cmd
}

// stopContainer stops the current container (docker stop, or docker kill -s
// KILL for a crash), waits for the docker client to exit and removes the
// container with its anonymous volumes. A named volume stays.
func (i *Instance) stopContainer(how StopMode) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	name := i.docker.current

	var err error
	if how == StopGraceful {
		_, err = dockerCmd(ctx, "stop", "-t", dockerStopSeconds, name)
	} else {
		_, err = dockerCmd(ctx, "kill", "-s", "KILL", name)
	}

	if err != nil {
		_, _ = fmt.Fprintf(&i.log, "--- servetest: %v ---\n", err)
	}

	select {
	case <-i.proc.done:
	case <-time.After(exitTimeout):
		_, _ = i.log.Write([]byte("--- servetest: docker client still running, killing it ---\n"))
		killGroup(i.proc)
		<-i.proc.done
	}

	i.removeContainers(ctx, name)
}

// removeContainers removes the named containers and their anonymous volumes.
func (i *Instance) removeContainers(ctx context.Context, names ...string) {
	for _, name := range names {
		if _, err := dockerCmd(ctx, "rm", "-f", "-v", name); err != nil && !strings.Contains(err.Error(), "No such container") {
			i.tb.Errorf("servetest: %v", err)

			continue
		}

		i.docker.live = removeName(i.docker.live, name)
	}
}

// cleanupDocker removes every container and the named volume of the instance.
func (i *Instance) cleanupDocker() {
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	i.removeContainers(ctx, i.docker.live...)

	if i.docker.volume == "" {
		return
	}

	if _, err := dockerCmd(ctx, "volume", "rm", "-f", i.docker.volume); err != nil {
		i.tb.Errorf("servetest: %v", err)
	}
}

// containerPID returns the host PID of the current container's serve process.
func (i *Instance) containerPID(ctx context.Context) (int, error) {
	out, err := dockerCmd(ctx, "inspect", "-f", "{{.State.Pid}}", i.docker.current)
	if err != nil {
		return 0, err
	}

	return strconv.Atoi(strings.TrimSpace(string(out)))
}

// containerFile returns the trimmed content of a file in the current container.
// The image user of a named-volume instance writes its admin token 0600, so on
// Linux only the Docker daemon can read it for the host user.
func (i *Instance) containerFile(name string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	out, err := dockerCmd(ctx, "cp", i.docker.current+":"+name, "-")
	if err != nil {
		return "", err
	}

	tr := tar.NewReader(bytes.NewReader(out))
	if _, err = tr.Next(); err != nil {
		return "", fmt.Errorf("%w cp %s: %w", ErrDocker, name, err)
	}

	b, err := io.ReadAll(tr)

	return strings.TrimSpace(string(b)), err
}

// dockerEnv is the environment of the docker client that runs the container:
// the client's own settings plus the admin token, which the container takes
// by name. No cloud setting reaches the container; it gets only what -e names.
func (i *Instance) dockerEnv() []string {
	env := dockerClientEnv()
	if i.cfg.adminToken != "" {
		env = append(env, envAdminToken+"="+i.cfg.adminToken)
	}

	return env
}

// dockerClientEnv is what the docker client needs to reach the daemon.
func dockerClientEnv() []string {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}

	for _, k := range []string{"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "XDG_RUNTIME_DIR"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}

	return env
}

// dockerCmd runs one docker client command and returns its output.
func dockerCmd(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = dockerClientEnv()

	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%w %s: %w: %s", ErrDocker, strings.Join(args, " "), err, bytes.TrimSpace(out))
	}

	return out, nil
}

// loopbackURLs rewrites the bind-all host serve writes under Docker to the
// published 127.0.0.1 address.
func loopbackURLs(urls map[Cloud]string) {
	for c, raw := range urls {
		raw = strings.Replace(raw, "://"+dockerBindHost+":", "://"+serveHost+":", 1)
		if rest, ok := strings.CutPrefix(raw, dockerBindHost+":"); ok {
			raw = serveHost + ":" + rest
		}

		urls[c] = raw
	}
}

// portTaken reports whether a failed start says one of its ports was taken.
func portTaken(log string) bool {
	return strings.Contains(log, "address already in use") || strings.Contains(log, "port is already allocated")
}

func removeName(names []string, name string) []string {
	out := names[:0]

	for _, n := range names {
		if n != name {
			out = append(out, n)
		}
	}

	return out
}

// envEnginesImage names the contrib/server (:engines) image for rows that run
// a command on both images.
// runLabel tags every container and volume this run creates, so cleanup finds them.
func runLabel() string { return dockerLabel + "=" + dockerRunID() }

// runFlags are the docker run flags every container gets: the image must be
// local, and the name and label let cleanup find the container.
func runFlags(name string) []string {
	return append(noPull(), dockerName, name, labelFlag, runLabel())
}

// noPull keeps docker run on the local image: a row tests the image CI built.
func noPull() []string { return []string{"--pull", "never"} }

const envEnginesImage = "CLOUDEMU_ENGINES_IMAGE"

// answerTimeout bounds one request of Answers.
const answerTimeout = 5 * time.Second

// Serve flags dockerListeners reads.
const (
	flagProviders   = "providers"
	flagK8sPort     = "k8s-port"
	flagGCPGRPCPort = "gcp-grpc-port"
)

// ErrNoAnswer means a listener of a documented command did not answer.
var ErrNoAnswer = errors.New("servetest: listener did not answer")

// ErrBadServeArgs means a documented command's serve flags cannot be read.
var ErrBadServeArgs = errors.New("servetest: bad serve flags")

// Container is a documented docker run command on an image.
type Container struct {
	// URL is the host address of every listener the command selects, keyed
	// like the endpoints file: http(s)://127.0.0.1:<port>, host:port for gRPC.
	URL map[Cloud]string
	// Image is the image the command runs on.
	Image string

	tb      testing.TB
	name    string
	cmd     DockerCommand
	options []string          // the command's options with the test's volumes
	volumes map[string]string // documented volume name -> volume of this test
}

// PrepareDockerCommand gets c ready to run on an image without starting it:
// each named volume of c is replaced by a new labeled volume of this test.
// kind is ImagePlain (CLOUDEMU_IMAGE) or ImageEngines
// (CLOUDEMU_ENGINES_IMAGE). In binary mode the test skips with
// servetest-skip(other-mode); an engines run without CLOUDEMU_ENGINES_IMAGE
// skips with servetest-skip(tool-missing), which fails a Real-user leg. The
// test's cleanup scans the log and removes the container and its volumes.
func PrepareDockerCommand(tb testing.TB, leg Leg, kind string, c DockerCommand) *Container {
	tb.Helper()

	admit(tb, leg, false)

	ctr := &Container{
		Image: dockerImage(tb, kind),
		tb:    tb,
		name:  "servetest-" + dockerRunID() + "-" + strconv.FormatInt(dockerRun.seq.Add(1), 10),
		cmd:   c,
	}
	tb.Cleanup(ctr.cleanup)

	ctr.options = ctr.volumeOptions(c.Options)

	return ctr
}

// StartDockerCommand runs c on an image the way a user runs it: docker run
// with c's options and command, every listener port published on 127.0.0.1
// and each named volume replaced by one of this test (PrepareDockerCommand).
func StartDockerCommand(tb testing.TB, leg Leg, kind string, c DockerCommand) *Container {
	tb.Helper()

	ctr := PrepareDockerCommand(tb, leg, kind, c)

	listeners, err := dockerListeners(c.Args)
	if err != nil {
		tb.Fatalf("servetest: %v", err)
	}

	for attempt := 1; ; attempt++ {
		ports, published := publishAll(tb, listeners)

		args := append(append([]string{dockerRunVerb, dockerDetach}, runFlags(ctr.name)...), published...)
		args = append(append(append(args, ctr.options...), ctr.Image), c.Args...)

		out, err := dockerBounded(args...)
		if err == nil {
			ctr.URL = listenerURLs(listeners, ports)

			return ctr
		}

		if attempt == startAttempts || !portTaken(string(out)) {
			tb.Fatalf("servetest: %v", err)
		}

		if _, err := dockerBounded("rm", "-f", "-v", ctr.name); err != nil && !strings.Contains(err.Error(), "No such container") {
			tb.Fatalf("servetest: %v", err)
		}
	}
}

// RunToExit runs a prepared one-shot command (DockerCommand.OneShot) in the
// foreground, as a user's docker run of it does, and returns how it ended.
func (ctr *Container) RunToExit() Exit {
	ctr.tb.Helper()

	args := append(append([]string{dockerRunVerb}, runFlags(ctr.name)...), ctr.options...)
	args = append(append(args, ctr.Image), ctr.cmd.Args...)

	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = dockerClientEnv()

	out, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError

	switch {
	case err == nil:
		return Exit{Output: string(out)}
	case errors.As(err, &exitErr):
		return Exit{Code: exitErr.ExitCode(), Output: string(out)}
	default:
		ctr.tb.Fatalf("servetest: docker %s: %v", strings.Join(args, " "), err)

		return Exit{}
	}
}

// Volume returns the volume of this test that stands for the documented
// named volume name, or "" when the command mounts no such volume.
func (ctr *Container) Volume(name string) string { return ctr.volumes[name] }

// Helper runs one more container to completion with the test's label and
// removes it, for a row's own setup or check around a documented command, and
// returns its output. Its name is the container's with a sequence number.
func (ctr *Container) Helper(args ...string) (string, error) {
	name := ctr.name + "-helper-" + strconv.FormatInt(dockerRun.seq.Add(1), 10)
	out, err := dockerBounded(append(append([]string{dockerRunVerb}, runFlags(name)...), args...)...)

	if _, rmErr := dockerBounded("rm", "-f", "-v", name); rmErr != nil && err == nil {
		err = rmErr
	}

	return string(out), err
}

// Logs returns what the container wrote so far.
func (ctr *Container) Logs() (string, error) {
	out, err := dockerBounded("logs", ctr.name)

	return string(out), err
}

// Answers waits until every listener answers an HTTP request from the host:
// plain HTTP for AWS, GCP and OCI, HTTPS verified against the chain the
// listener presents for Azure and Kubernetes, a TCP connection for gRPC. It
// returns the error of each listener that did not answer within the start
// timeout or before the container exited.
func (ctr *Container) Answers(ctx context.Context) map[Cloud]error {
	pending := map[Cloud]error{}
	for c := range ctr.URL {
		pending[c] = ErrNoAnswer
	}

	deadline := time.Now().Add(readyTimeout)

	for {
		for c := range pending {
			if err := answer(ctx, c, ctr.URL[c]); err != nil {
				pending[c] = err

				continue
			}

			delete(pending, c)
		}

		switch {
		case len(pending) == 0:
			return nil
		case !ctr.running():
			return wrapAll(pending, "before the container exited")
		case time.Now().After(deadline):
			return wrapAll(pending, "within "+readyTimeout.String())
		}

		time.Sleep(settleInterval)
	}
}

func wrapAll(errs map[Cloud]error, when string) map[Cloud]error {
	for c, err := range errs {
		errs[c] = fmt.Errorf("%w %s: %w", ErrNoAnswer, when, err)
	}

	return errs
}

// answer makes one request to the listener at raw.
func answer(ctx context.Context, c Cloud, raw string) error {
	ctx, cancel := context.WithTimeout(ctx, answerTimeout)
	defer cancel()

	if c == GCPGRPC {
		return dialAll(ctx, map[Cloud]string{c: raw})
	}

	tr := &http.Transport{Proxy: nil}
	defer tr.CloseIdleConnections()

	if strings.HasPrefix(raw, "https://") {
		ca, err := presentedCA(ctx, raw)
		if err != nil {
			return err
		}

		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(ca)
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw+"/", http.NoBody)
	if err != nil {
		return err
	}

	resp, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		return err
	}

	return resp.Body.Close()
}

// running reports whether the container is still running.
func (ctr *Container) running() bool {
	out, err := dockerBounded("inspect", "-f", "{{.State.Running}}", ctr.name)

	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// volumeOptions replaces the named volume of each -v or --volume option with
// a new labeled volume of this test, so a documented volume name never
// touches one the developer has.
func (ctr *Container) volumeOptions(opts []string) []string {
	out := slices.Clone(opts)

	for i := 0; i < len(out); i++ {
		at, spec := volumeSpec(out, i)
		if at < 0 {
			continue
		}

		i = at

		src, rest, ok := strings.Cut(spec, ":")
		if !ok || src == "" || strings.ContainsAny(src, "/~$") || strings.HasPrefix(src, ".") {
			continue // a bind mount
		}

		vol := ctr.name + "-" + src
		if _, err := dockerBounded("volume", "create", labelFlag, runLabel(), vol); err != nil {
			ctr.tb.Fatalf("servetest: %v", err)
		}

		if ctr.volumes == nil {
			ctr.volumes = map[string]string{}
		}

		ctr.volumes[src] = vol
		out[at] = strings.Replace(out[at], spec, vol+":"+rest, 1)
	}

	return out
}

// volumeSpec returns the index of the word that holds the value of a -v or
// --volume option at opts[i] (i itself for --volume=x, i+1 for -v x) and the
// value, or -1 when opts[i] is not one.
func volumeSpec(opts []string, i int) (at int, spec string) {
	name, value, inline := strings.Cut(opts[i], "=")
	if name != dockerVolumeShort && name != dockerVolume {
		return -1, ""
	}

	switch {
	case inline:
		return i, value
	case i+1 < len(opts):
		return i + 1, opts[i+1]
	default:
		return -1, ""
	}
}

// cleanup scans the container's log, prints its tail when the test failed,
// and removes the container and its volumes.
func (ctr *Container) cleanup() {
	if log, err := dockerBounded("logs", ctr.name); err == nil {
		checkLog(ctr.tb, string(log), nil)

		if ctr.tb.Failed() {
			ctr.tb.Logf("docker logs %s:\n%s", ctr.name, log)
		}
	}

	if _, err := dockerBounded("rm", "-f", "-v", ctr.name); err != nil && !strings.Contains(err.Error(), "No such container") {
		ctr.tb.Errorf("servetest: %v", err)
	}

	for _, v := range ctr.volumes {
		if _, err := dockerBounded("volume", "rm", "-f", v); err != nil {
			ctr.tb.Errorf("servetest: %v", err)
		}
	}
}

// dockerBounded runs one docker client command within dockerTimeout.
func dockerBounded(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dockerTimeout)
	defer cancel()

	return dockerCmd(ctx, args...)
}

// dockerImage returns the image of kind, skipping in binary mode and when the
// engines image is not set.
func dockerImage(tb testing.TB, kind string) string {
	tb.Helper()

	plain := os.Getenv(envImage)
	if plain == "" {
		skipf(tb, markerOtherMode, "runs only in Docker mode (%s)", envImage)
	}

	switch kind {
	case ImagePlain:
		return plain
	case ImageEngines:
		engines := os.Getenv(envEnginesImage)
		if engines == "" {
			skipf(tb, markerToolMissing, "%s is not set (docker build -f contrib/server/Dockerfile .)", envEnginesImage)
		}

		return engines
	default:
		tb.Fatalf("servetest: image kind %q, want %s or %s", kind, ImagePlain, ImageEngines)

		return ""
	}
}

// dockerListeners returns the container port of every listener a container
// command starts, from serve's defaults and the command's flags: the
// --providers set (default aws,azure,gcp), Kubernetes unless --k8s-port is
// empty, and gRPC when --gcp-grpc-port is set. A leading "serve" is the plain
// image's verb; the engines image accepts it too.
func dockerListeners(args []string) (map[Cloud]string, error) {
	flags, err := serveFlags(args)
	if err != nil {
		return nil, err
	}

	out := map[Cloud]string{}

	for _, p := range strings.Split(flags[flagProviders], ",") {
		if c := Cloud(strings.TrimSpace(p)); slices.Contains([]Cloud{AWS, Azure, GCP, OCI}, c) {
			out[c] = flags[string(c)+"-port"]
		}
	}

	if flags[flagK8sPort] != "" {
		out[K8s] = flags[flagK8sPort]
	}

	if _, ok := out[GCP]; ok && flags[flagGCPGRPCPort] != "" {
		out[GCPGRPC] = flags[flagGCPGRPCPort]
	}

	return out, nil
}

// serveFlags returns the listener flags of a serve command line with serve's
// defaults for the ones it does not set. Other flags are skipped.
func serveFlags(args []string) (map[string]string, error) {
	flags := map[string]string{
		flagProviders: "aws,azure,gcp", "aws-port": "4566", "azure-port": "4568", "gcp-port": "4569",
		"oci-port": "4571", flagK8sPort: "4570", flagGCPGRPCPort: "",
	}

	if len(args) > 0 && args[0] == serveVerb {
		args = args[1:]
	}

	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		if _, ok := flags[name]; !ok || !strings.HasPrefix(args[i], "-") {
			continue
		}

		if !inline {
			if i+1 == len(args) {
				return nil, fmt.Errorf("%w: %s has no value", ErrBadServeArgs, args[i])
			}

			i++
			value = args[i]
		}

		flags[name] = value
	}

	return flags, nil
}

// wordsPerPublish is -p and its value.
const wordsPerPublish = 2

// imagePorts are the listener ports both images expose by default.
func imagePorts() []string { return []string{"4566", "4568", "4569", "4570", "4571"} }

// publishAll picks a host port on 127.0.0.1 for every port the image exposes
// and every port the command's listeners use. It returns the host port of
// each container port, and the -p options.
func publishAll(tb testing.TB, listeners map[Cloud]string) (host map[string]string, args []string) {
	tb.Helper()

	container := imagePorts()
	for _, p := range listeners {
		if !slices.Contains(container, p) {
			container = append(container, p)
		}
	}

	slices.Sort(container)

	host = map[string]string{}
	used := map[string]bool{}
	args = make([]string, 0, wordsPerPublish*len(container))

	for _, p := range container {
		h := Port(tb)
		for used[h] {
			h = Port(tb)
		}

		used[h] = true
		host[p] = h
		args = append(args, "-p", serveHost+":"+h+":"+p)
	}

	return host, args
}

// listenerURLs is the host address of each listener.
func listenerURLs(listeners map[Cloud]string, host map[string]string) map[Cloud]string {
	out := map[Cloud]string{}

	for c, p := range listeners {
		addr := net.JoinHostPort(serveHost, host[p])

		switch c {
		case Azure, K8s:
			out[c] = "https://" + addr
		case GCPGRPC:
			out[c] = addr
		case AWS, GCP, OCI:
			out[c] = "http://" + addr
		}
	}

	return out
}
