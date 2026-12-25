//go:build unix

package servetest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParseDockerRun(t *testing.T) {
	for name, tc := range map[string]struct {
		command string
		want    string // the table line; "" means not a cloudemu command
	}{
		"readme":     {"docker run --rm -p 4566:4566 -p 4568:4568 -p 4569:4569 -p 4570:4570 cloudemu/cloudemu", "both\t-\t-"},
		"no-rm":      {"docker run -p 4566:4566 cloudemu/cloudemu", "both\t-\t-"},
		"engines":    {"docker run --rm -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:engines --host 0.0.0.0 --cache=redis", "engines\t-\t--host 0.0.0.0 --cache=redis"},
		"versioned":  {"docker run ghcr.io/stackshy/cloudemu:v2.12.0-engines", "engines\t-\t-"},
		"latest":     {"docker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest serve --persist", "both\t-v cloudemu-data:/data\tserve --persist"},
		"dropped":    {"docker run -d -it --name x --platform=linux/amd64 --publish=4566:4566 -P cloudemu/cloudemu", "both\t-\t-"},
		"kept":       {"docker run -e CLOUDEMU_CACHE=redis --user 10001 ghcr.io/stackshy/cloudemu", "both\t-e CLOUDEMU_CACHE=redis --user 10001\t-"},
		"other":      {"docker run --rm postgres:17-alpine psql", ""},
		"bare":       {"docker run", ""},
		"not-docker": {"podman run cloudemu/cloudemu", ""},
		"prefix":     {"docker run cloudemu/cloudemu-extra", ""},
	} {
		t.Run(name, func(t *testing.T) {
			c, ok := ParseDockerRun(tc.command)

			switch {
			case tc.want == "" && ok:
				t.Fatalf("ParseDockerRun(%q) = %q, want no cloudemu command", tc.command, c.Line())
			case tc.want != "" && (!ok || c.Line() != tc.want):
				t.Fatalf("ParseDockerRun(%q) = %q, %v, want %q", tc.command, c.Line(), ok, tc.want)
			}
		})
	}
}

func TestDockerCommandLine(t *testing.T) {
	for line, want := range map[string]error{
		"both\t-\t-":                        nil,
		"engines\t-e A=B\t--host 0.0.0.0":   nil,
		"plain\t-\t-":                       ErrBadDockerCommand,
		"both\t-":                           ErrBadDockerCommand,
		"both\t\t-":                         ErrBadDockerCommand,
		"both\t-\tserve  --host 0.0.0.0":    ErrBadDockerCommand,
		"both\t-\t-\textra":                 ErrBadDockerCommand,
		"engines\t-\t--host 0.0.0.0 --x=y ": ErrBadDockerCommand,
	} {
		if _, err := parseDockerCommandLine(line); !errors.Is(err, want) {
			t.Errorf("parseDockerCommandLine(%q) = %v, want %v", line, err, want)
		}
	}
}

// TestDockerCommandsTable reads the real table: it parses, every line runs on
// the engines image and every "both" line on the plain image too.
func TestDockerCommandsTable(t *testing.T) {
	cmds, err := DockerCommands()
	if err != nil {
		t.Fatal(err)
	}

	if len(cmds) == 0 {
		t.Fatalf("%s has no command", DockerCommandsFile)
	}

	for _, c := range cmds {
		kinds := strings.Join(c.ImageKinds(), ",")
		if want := map[string]string{ImagesBoth: "plain,engines", ImagesEngines: "engines"}[c.Images]; kinds != want {
			t.Errorf("%q runs on %s, want %s", c.Line(), kinds, want)
		}
	}
}

func TestDockerListeners(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"defaults":    {nil, "map[aws:4566 azure:4568 gcp:4569 kubernetes:4570]"},
		"readme-oci":  {strings.Fields("serve --host 0.0.0.0 --providers aws,azure,gcp,oci"), "map[aws:4566 azure:4568 gcp:4569 kubernetes:4570 oci:4571]"},
		"engines":     {strings.Fields("--host 0.0.0.0 --functions=subprocess --cache=redis"), "map[aws:4566 azure:4568 gcp:4569 kubernetes:4570]"},
		"ports":       {strings.Fields("serve --providers=aws,gcp --aws-port 5000 -gcp-port=5001 --k8s-port= --gcp-grpc-port 5002"), "map[aws:5000 gcp:5001 gcp_grpc:5002]"},
		"grpc-no-gcp": {strings.Fields("serve --providers oci --gcp-grpc-port 5002"), "map[kubernetes:4570 oci:4571]"},
		"other-flags": {strings.Fields("serve --persist --state-file /data/state.json --admin=false"), "map[aws:4566 azure:4568 gcp:4569 kubernetes:4570]"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := dockerListeners(tc.args)
			if err != nil || fmt.Sprint(got) != tc.want {
				t.Fatalf("dockerListeners(%q) = %v, %v, want %s", tc.args, got, err, tc.want)
			}
		})
	}

	if _, err := dockerListeners([]string{"serve", "--providers"}); !errors.Is(err, ErrBadServeArgs) {
		t.Fatalf("a flag with no value: err = %v, want %v", err, ErrBadServeArgs)
	}
}

func TestDockerListenerURLs(t *testing.T) {
	got := listenerURLs(map[Cloud]string{AWS: "4566", Azure: "4568", K8s: "4570", OCI: "4571", GCPGRPC: "5002"},
		map[string]string{"4566": "50001", "4568": "50002", "4570": "50003", "4571": "50004", "5002": "50005"})

	want := "map[aws:http://127.0.0.1:50001 azure:https://127.0.0.1:50002 gcp_grpc:127.0.0.1:50005 " +
		"kubernetes:https://127.0.0.1:50003 oci:http://127.0.0.1:50004]"
	if fmt.Sprint(got) != want {
		t.Fatalf("listenerURLs = %v, want %s", got, want)
	}
}

func TestDockerCommandSkipsInBinaryMode(t *testing.T) {
	t.Setenv(envImage, "")
	t.Setenv(envLeg, "")
	t.Setenv(envServe, "")

	f := runFake(t, func(tb testing.TB) { StartDockerCommand(tb, LegOther, ImagePlain, DockerCommand{Images: ImagesBoth}) })
	if !strings.HasPrefix(f.skipped, markerOtherMode+": ") {
		t.Fatalf("skip = %q, want the %s marker", f.skipped, markerOtherMode)
	}
}

func TestDockerCommandNeedsEnginesImage(t *testing.T) {
	t.Setenv(envImage, "cloudemu:servetest")
	t.Setenv(envEnginesImage, "")
	t.Setenv(envLeg, "")
	t.Setenv(envServe, "")

	f := runFake(t, func(tb testing.TB) { StartDockerCommand(tb, LegOther, ImageEngines, DockerCommand{Images: ImagesBoth}) })
	if !strings.HasPrefix(f.skipped, markerToolMissing+": ") {
		t.Fatalf("skip = %q, want the %s marker", f.skipped, markerToolMissing)
	}
}
