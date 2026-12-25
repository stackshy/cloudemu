//go:build unix

package servetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

	_, err := dockerCmd(ctx, "volume", "create", "--label", dockerLabel+"="+dockerRunID(), d.volume)

	return err
}

// dockerArgs is the docker run command line of one container.
func (i *Instance) dockerArgs(name string) []string {
	d := i.docker
	args := []string{"run", "--pull", "never", "--name", name, "--label", dockerLabel + "=" + dockerRunID()}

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
