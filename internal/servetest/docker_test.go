//go:build unix

package servetest

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// requireImage skips a Docker-only self-test in binary mode.
func requireImage(t *testing.T) string {
	t.Helper()

	img := os.Getenv(envImage)
	if img == "" {
		skipf(t, markerOtherMode, "runs only in Docker mode (%s)", envImage)
	}

	return img
}

// hasPair reports whether args holds flag directly followed by value.
func hasPair(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}

	return false
}

func dockerTestInstance(t *testing.T, cfg options) (*Instance, string) {
	t.Helper()

	base := t.TempDir()
	inst := &Instance{
		Home:     filepath.Join(base, ".cloudemu"),
		tb:       t,
		cfg:      cfg,
		ports:    map[Cloud]string{AWS: "50001", Azure: "50002", K8s: "50003"},
		certFile: filepath.Join(base, "azure-cert.pem"),
		keyFile:  filepath.Join(base, "azure-key.pem"),
		docker:   &dockerMode{image: "cloudemu:servetest", prefix: "servetest-x"},
	}

	if cfg.volume {
		inst.docker.volume = "servetest-x-data"
	}

	inst.setStateFile(base)

	return inst, base
}

func TestDockerArgsBindMount(t *testing.T) {
	inst, base := dockerTestInstance(t, options{clouds: []Cloud{AWS, Azure, K8s}, strategy: "on-request"})
	outside := filepath.Join(filepath.Dir(base), "outside")
	inst.cfg.flags = []string{"--init-dir", filepath.Join(base, "seed"), "--vcr-cassette=" + filepath.Join(base, "c.json"),
		"--storage-dir", outside, "--region", "us-west-2"}

	args := inst.dockerArgs("servetest-x-1")
	uidGid := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())

	for _, p := range [][2]string{
		{"--pull", "never"},
		{"--name", "servetest-x-1"},
		{"--label", dockerLabel + "=" + dockerRunID()},
		{"--user", uidGid},
		{"-p", "127.0.0.1:50001:50001"},
		{"-p", "127.0.0.1:50002:50002"},
		{"-p", "127.0.0.1:50003:50003"},
		{"-v", base + ":" + containerRunDir},
		{"cloudemu:servetest", "serve"},
		{"--host", "0.0.0.0"},
		{"--advertise-host", "127.0.0.1"},
		{"--endpoints-file", "/run/cloudemu/.cloudemu/endpoints.json"},
		{"--admin-token-file", "/run/cloudemu/.cloudemu/admin-token"},
		{"--azure-cert-file", "/run/cloudemu/.cloudemu/azure-cert.pem"},
		{"--tls-cert", "/run/cloudemu/azure-cert.pem"},
		{"--tls-key", "/run/cloudemu/azure-key.pem"},
		{"--state-file", "/run/cloudemu/state.json"},
		{"--init-dir", "/run/cloudemu/seed"},
		{"--storage-dir", outside},
		{"--region", "us-west-2"},
	} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("docker args miss %s %s:\n%v", p[0], p[1], args)
		}
	}

	if !slices.Contains(args, "--vcr-cassette=/run/cloudemu/c.json") {
		t.Errorf("docker args miss the mapped --vcr-cassette=: %v", args)
	}

	if inst.StateFile != filepath.Join(base, "state.json") {
		t.Errorf("StateFile = %q, want the host path", inst.StateFile)
	}

	if slices.Contains(args, "-e") || slices.Contains(args, "--rm") {
		t.Errorf("docker args = %v, want no -e (no token) and no --rm (cleanup removes containers)", args)
	}
}

func TestDockerArgsOutsideStateFile(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "state.json")
	inst, base := dockerTestInstance(t, options{clouds: []Cloud{AWS}, strategy: "scheduled", stateFile: outside})

	args := inst.dockerArgs("servetest-x-3")

	for _, p := range [][2]string{
		{"-v", base + ":" + containerRunDir},
		{"-v", filepath.Dir(outside) + ":" + filepath.Dir(outside)},
		{"--state-file", outside},
	} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("docker args miss %s %s:\n%v", p[0], p[1], args)
		}
	}

	inside, _ := dockerTestInstance(t, options{clouds: []Cloud{AWS}, strategy: "scheduled"})
	if dir := inside.outsideStateDir(); dir != "" {
		t.Errorf("outsideStateDir = %q for a state file in the temp dir, want none", dir)
	}
}

func TestDockerArgsVolume(t *testing.T) {
	inst, base := dockerTestInstance(t, options{clouds: []Cloud{AWS}, strategy: "scheduled", volume: true,
		enforceAuth: true, adminToken: "servetest-admin-token"})

	args := inst.dockerArgs("servetest-x-2")

	for _, p := range [][2]string{
		{"-v", "servetest-x-data:" + containerDataDir},
		{"-v", base + ":" + containerRunDir},
		{"--state-file", containerStateFile},
		{"-e", envAdminToken},
	} {
		if !hasPair(args, p[0], p[1]) {
			t.Errorf("docker args miss %s %s:\n%v", p[0], p[1], args)
		}
	}

	if slices.Contains(args, "--user") {
		t.Errorf("a named-volume container keeps the image user: %v", args)
	}

	if inst.StateFile != "" {
		t.Errorf("StateFile = %q, want empty: the file lives in the named volume", inst.StateFile)
	}

	if strings.Contains(strings.Join(args, " "), "servetest-admin-token") {
		t.Error("the admin token is on the docker command line")
	}

	if !slices.Contains(inst.dockerEnv(), envAdminToken+"=servetest-admin-token") {
		t.Error("the docker client's environment misses the admin token")
	}
}

func TestDockerLoopbackURLs(t *testing.T) {
	urls := map[Cloud]string{
		AWS:     "http://0.0.0.0:50001",
		Azure:   "https://0.0.0.0:50002",
		GCPGRPC: "0.0.0.0:50004",
		K8s:     "https://127.0.0.1:50003",
	}

	loopbackURLs(urls)

	want := map[Cloud]string{
		AWS:     "http://127.0.0.1:50001",
		Azure:   "https://127.0.0.1:50002",
		GCPGRPC: "127.0.0.1:50004",
		K8s:     "https://127.0.0.1:50003",
	}
	if fmt.Sprint(urls) != fmt.Sprint(want) {
		t.Fatalf("urls = %v, want %v", urls, want)
	}
}

func TestDockerPortTaken(t *testing.T) {
	for log, want := range map[string]bool{
		"docker: Error response from daemon: ... Bind for 127.0.0.1:50001 failed: port is already allocated": true,
		"listen tcp4 127.0.0.1:50001: bind: address already in use":                                          true,
		"flag provided but not defined: -no-such-flag":                                                       false,
	} {
		if portTaken(log) != want {
			t.Errorf("portTaken(%q) = %v, want %v", log, !want, want)
		}
	}
}

func TestDockerVolumeSkipsInBinaryMode(t *testing.T) {
	t.Setenv(envImage, "")
	t.Setenv(envLeg, "")
	t.Setenv(envServe, "")

	f := runFake(t, func(tb testing.TB) { Start(tb, WithLeg(LegAWS), InTestJob(), WithVolume()) })
	if !strings.HasPrefix(f.skipped, markerOtherMode+": ") {
		t.Fatalf("skip = %q, want the %s marker", f.skipped, markerOtherMode)
	}
}

// TestDockerLabelsAndCleanup runs an instance with a named volume, restarts
// it, and checks that every container and the volume carry this run's label
// and that cleanup removes them, and only them.
func TestDockerLabelsAndCleanup(t *testing.T) {
	img := requireImage(t)
	ctx := context.Background()

	decoy := "servetest-decoy-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	other := dockerLabel + "=servetest-other-run"

	mustDocker(t, "volume", "create", "--label", other, decoy)
	mustDocker(t, "create", "--label", other, "--name", decoy, img)
	t.Cleanup(func() {
		_, _ = dockerCmd(ctx, "rm", "-f", "-v", decoy)
		_, _ = dockerCmd(ctx, "volume", "rm", "-f", decoy)
	})

	var prefix, volume string

	t.Run("instance", func(t *testing.T) {
		inst := Start(t, WithLeg(LegOther), InTestJob(), WithProviders(AWS), WithVolume())
		prefix, volume = inst.docker.prefix, inst.docker.volume
		first := inst.docker.current

		if got := dockerOut(t, "inspect", "-f", `{{index .Config.Labels "`+dockerLabel+`"}}`, first); got != dockerRunID() {
			t.Errorf("container %s label = %q, want %q", first, got, dockerRunID())
		}

		imageUser := dockerOut(t, "image", "inspect", "-f", "{{.Config.User}}", img)
		if got := dockerOut(t, "inspect", "-f", "{{.Config.User}}", first); got != imageUser {
			t.Errorf("named-volume container runs as %q, want the image user %q", got, imageUser)
		}

		if got := dockerOut(t, "volume", "inspect", "-f", `{{index .Labels "`+dockerLabel+`"}}`, volume); got != dockerRunID() {
			t.Errorf("volume %s label = %q, want %q", volume, got, dockerRunID())
		}

		inst.Restart(StopCrash)

		if inst.docker.current == first {
			t.Fatal("restart reused the container; want a new docker run")
		}

		if got := dockerOut(t, "ps", "-a", "-q", "--filter", "name=^"+first+"$"); got != "" {
			t.Errorf("container %s still exists after the restart", first)
		}

		if code, _, err := inst.Admin().Health(t.Context()); err != nil || code != http.StatusOK {
			t.Fatalf("health after restart = %d, %v", code, err)
		}
	})

	if got := dockerOut(t, "ps", "-a", "-q", "--filter", "label="+dockerLabel+"="+dockerRunID(), "--filter", "name="+prefix+"-"); got != "" {
		t.Errorf("containers of the instance left after cleanup: %s", got)
	}

	if got := dockerOut(t, "volume", "ls", "-q", "--filter", "name=^"+volume+"$"); got != "" {
		t.Errorf("volume %s left after cleanup", volume)
	}

	if got := dockerOut(t, "ps", "-a", "-q", "--filter", "name=^"+decoy+"$"); got == "" {
		t.Error("cleanup removed a container of another run")
	}

	if got := dockerOut(t, "volume", "ls", "-q", "--filter", "name=^"+decoy+"$"); got == "" {
		t.Error("cleanup removed a volume of another run")
	}
}

// TestDockerHostUserOwnsBindMounts checks that a bind-mount container runs as
// the host user, so the state file it writes is the host user's to read.
func TestDockerHostUserOwnsBindMounts(t *testing.T) {
	requireImage(t)

	inst := Start(t, WithLeg(LegAWS), InTestJob(), WithProviders(AWS), WithPersist("on-request"))

	want := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
	if got := dockerOut(t, "inspect", "-f", "{{.Config.User}}", inst.docker.current); got != want {
		t.Fatalf("container user = %q, want the host user %s", got, want)
	}

	since := time.Now()
	if code := do(t, inst.HTTPClient(), http.MethodPut, inst.URL[AWS]+"/hostuser-bucket", nil); code != http.StatusOK {
		t.Fatalf("create bucket = %d, want 200", code)
	}

	inst.WaitSaved(since)

	saved, err := persisttest.ReadState(inst.StateFile)
	if err != nil {
		t.Fatalf("read the state as the host user: %v", err)
	}

	if !strings.Contains(string(saved.Providers["aws@us-east-1"]["s3"]), "hostuser-bucket") {
		t.Fatal("the saved state misses the bucket")
	}

	if runtime.GOOS != "linux" {
		return
	}

	fi, err := os.Stat(inst.StateFile)
	if err != nil {
		t.Fatal(err)
	}

	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		t.Fatalf("state file owner = %v, want uid %d", fi.Sys(), os.Getuid())
	}
}

func mustDocker(t *testing.T, args ...string) {
	t.Helper()

	if _, err := dockerCmd(context.Background(), args...); err != nil {
		t.Fatal(err)
	}
}

func dockerOut(t *testing.T, args ...string) string {
	t.Helper()

	out, err := dockerCmd(context.Background(), args...)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSpace(string(out))
}
