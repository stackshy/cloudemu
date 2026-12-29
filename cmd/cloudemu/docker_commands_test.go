//go:build unix

package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestDockerDocumentedCommands runs every docker run command the docs show for
// the cloudemu image (testdata/docker_commands.txt, which
// TestGuardDocumentedDockerCommands keeps complete) on the plain image and the
// engines image, with every listener port published, and checks from the host
// that each listener the command selects answers: AWS, GCP and OCI over HTTP,
// Azure and Kubernetes over HTTPS. A command that selects engines (an
// --<engine> flag or -e CLOUDEMU_<ENGINE>) must also show each of them real in
// the MODE banner, not fallen back to memory. A one-shot command (one that
// replaces the entrypoint) runs to its end instead. Before #2027 the engines
// image took "serve" as an argument and ignored every flag after it, so it
// listened on 127.0.0.1 inside the container and without OCI.
func TestDockerDocumentedCommands(t *testing.T) {
	cmds, err := servetest.DockerCommands()
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range cmds {
		for _, kind := range c.ImageKinds() {
			t.Run(kind+"/"+c.Name(), func(t *testing.T) {
				if c.OneShot() {
					runVolumeOwnerCommand(t, kind, c)

					return
				}

				ctr := servetest.StartDockerCommand(t, servetest.LegOther, kind, c)
				if len(ctr.URL) == 0 {
					t.Fatalf("%q selects no listener", c.Line())
				}

				errs := ctr.Answers(t.Context())
				for _, cloud := range slices.Sorted(maps.Keys(errs)) {
					t.Errorf("%s listener %s: %v", cloud, ctr.URL[cloud], errs[cloud])
				}

				wantEnginesReal(t, ctr, c)
			})
		}
	}
}

// engineNames are the engine selectors of the engines image: the flag
// --<name> and the variable CLOUDEMU_<NAME>, shown as <name> in its MODE
// banner (contrib/server/engines.go).
func engineNames() []string {
	return []string{"db", "cache", "functions", "compute", "containers", "storage"}
}

// selectedEngines returns the engines c selects and their values, from -e
// CLOUDEMU_<NAME>=<value> options and --<name>=<value> or --<name> <value>
// flags. "off" selects nothing.
func selectedEngines(c servetest.DockerCommand) map[string]string {
	out := map[string]string{}

	for i, o := range c.Options {
		if (o == "-e" || o == "--env") && i+1 < len(c.Options) {
			k, v, _ := strings.Cut(c.Options[i+1], "=")
			if name, ok := strings.CutPrefix(k, "CLOUDEMU_"); ok {
				out[strings.ToLower(name)] = v
			}
		}
	}

	for i, a := range c.Args {
		name, v, inline := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "--") || !slices.Contains(engineNames(), name) {
			continue
		}

		if !inline && i+1 < len(c.Args) {
			v = c.Args[i+1]
		}

		out[name] = v
	}

	for name, v := range out {
		if v == "off" || !slices.Contains(engineNames(), name) {
			delete(out, name)
		}
	}

	return out
}

// wantEnginesReal checks that the MODE banner shows every engine c selects as
// real: an engine the image cannot start falls back to memory with a warning,
// which the documentation of that command does not promise.
func wantEnginesReal(t *testing.T, ctr *servetest.Container, c servetest.DockerCommand) {
	t.Helper()

	engines := selectedEngines(c)
	if len(engines) == 0 {
		return
	}

	logs, err := ctr.Logs()
	if err != nil {
		t.Fatalf("docker logs: %v", err)
	}

	for _, name := range slices.Sorted(maps.Keys(engines)) {
		if !regexp.MustCompile(`(?m)^\s+` + name + `\s+real\b`).MatchString(logs) {
			t.Errorf("%s=%s: the MODE banner does not show %s real:\n%s", name, engines[name], name, logs)
		}
	}
}

// imageUser is the uid:gid the engines image runs its server as
// (contrib/server/Dockerfile).
const imageUser = "10001:10001"

// runVolumeOwnerCommand runs a documented one-shot command: the chown that
// gives a volume an older (root) image wrote to the image user. The row first
// leaves each named volume the command mounts as that image did, the
// directory and a state file owned by root; the command must exit 0 and leave
// both owned by the image user, so the server can save there again.
func runVolumeOwnerCommand(t *testing.T, kind string, c servetest.DockerCommand) {
	t.Helper()

	ctr := servetest.PrepareDockerCommand(t, servetest.LegOther, kind, c)
	mounts := namedVolumeMounts(c.Options)

	if len(mounts) == 0 {
		t.Fatalf("%q mounts no named volume: a one-shot row checks the volumes it repairs", c.Line())
	}

	for name, dir := range mounts {
		vol := ctr.Volume(name) + ":" + dir
		if out, err := ctr.Helper("--user", "0", "-v", vol, "--entrypoint", "sh", ctr.Image, "-c",
			"touch "+dir+"/state.json && chown -R 0:0 "+dir); err != nil {
			t.Fatalf("leave %s owned by root: %v: %s", dir, err, out)
		}
	}

	if exit := ctr.RunToExit(); exit.Code != 0 {
		t.Fatalf("%q exited %d: %s", c.Line(), exit.Code, exit.Output)
	}

	for name, dir := range mounts {
		out, err := ctr.Helper("-v", ctr.Volume(name)+":"+dir, "--entrypoint", "stat", ctr.Image, "-c", "%u:%g %n", dir, dir+"/state.json")
		if err != nil {
			t.Fatalf("stat %s: %v: %s", dir, err, out)
		}

		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if !strings.HasPrefix(line, imageUser+" ") {
				t.Errorf("after %q: %s, want owner %s", c.Line(), line, imageUser)
			}
		}
	}
}

// namedVolumeMounts returns the container path of each named volume a -v or
// --volume option mounts, by volume name. Bind mounts are left out.
func namedVolumeMounts(opts []string) map[string]string {
	out := map[string]string{}

	for i, o := range opts {
		name, spec, inline := strings.Cut(o, "=")
		if name != "-v" && name != "--volume" {
			continue
		}

		if !inline {
			if i+1 == len(opts) {
				continue
			}

			spec = opts[i+1]
		}

		src, dst, ok := strings.Cut(spec, ":")
		if ok && src != "" && !strings.ContainsAny(src, "/~$") && !strings.HasPrefix(src, ".") {
			dst, _, _ = strings.Cut(dst, ":")
			out[src] = dst
		}
	}

	return out
}
