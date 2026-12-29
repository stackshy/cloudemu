package archguard

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	dataDir         = "/data"
	distrolessUser  = "65532" // the nonroot user of gcr.io/distroless/*:nonroot
	rootUser        = "0"
	dockerfileGuard = "Dockerfile"
)

// dockerInstruction is one Dockerfile instruction with its continuation
// lines joined.
type dockerInstruction struct {
	line int
	cmd  string // upper case
	args []string
}

var distrolessNonroot = regexp.MustCompile(`distroless/[^:\s]+:nonroot\b`)

// TestGuardDockerfileDataDir keeps the documented Docker setup working: a
// named volume at /data needs /data in the image, owned by the user the image
// runs as (the last USER of the runtime stage, or 65532 for a distroless
// nonroot base with no USER), through COPY --chown or install -d -o. No VOLUME
// instruction may exist: it leaves an anonymous volume behind every run.
func TestGuardDockerfileDataDir(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repo(t).root, dockerfileGuard))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range checkDockerfileDataDir(string(b)) {
		t.Errorf("%s: %s", dockerfileGuard, p)
	}
}

func checkDockerfileDataDir(src string) []string {
	ins := parseDockerfile(src)

	var out []string

	runtime := 0

	for i, in := range ins {
		switch in.cmd {
		case "VOLUME":
			out = append(out, lineMsg(in, "VOLUME leaves an anonymous volume behind every docker run without -v; remove it"))
		case "FROM":
			runtime = i
		}
	}

	if len(ins) == 0 || ins[runtime].cmd != "FROM" {
		return append(out, "no FROM instruction")
	}

	stage := ins[runtime:]
	user := runtimeUser(stage)

	for _, in := range stage {
		if owner, ok := dataOwner(in); ok {
			if owner == user {
				return out
			}

			return append(out, lineMsg(in, "/data is owned by "+owner+", but the image runs as "+user))
		}
	}

	return append(out, "the runtime stage does not create /data owned by its user "+user+
		" (COPY --chown="+user+" ... /data, or RUN install -d -o "+user+" /data)")
}

// runtimeUser is the uid the runtime stage runs as.
func runtimeUser(stage []dockerInstruction) string {
	user := rootUser
	if len(stage[0].args) > 0 && distrolessNonroot.MatchString(strings.Join(stage[0].args, " ")) {
		user = distrolessUser
	}

	for _, in := range stage {
		if in.cmd == "USER" && len(in.args) > 0 {
			user = normalUser(in.args[0])
		}
	}

	return user
}

// normalUser drops the group and maps the names the bases define to uids.
func normalUser(u string) string {
	u, _, _ = strings.Cut(u, ":")

	switch u {
	case "root":
		return rootUser
	case "nonroot":
		return distrolessUser
	default:
		return u
	}
}

// dataOwner returns who an instruction makes the owner of /data.
func dataOwner(in dockerInstruction) (string, bool) {
	switch in.cmd {
	case "COPY", "ADD":
		if len(in.args) == 0 || !isDataDir(in.args[len(in.args)-1]) {
			return "", false
		}

		for _, a := range in.args {
			if v, ok := strings.CutPrefix(a, "--chown="); ok {
				return normalUser(v), true
			}
		}

		return rootUser, true
	case "RUN":
		return installOwner(in.args)
	default:
		return "", false
	}
}

// installOwner finds "install -d ... -o <user> ... /data" in a RUN line.
func installOwner(args []string) (string, bool) {
	start := slices.Index(args, "install")
	if start < 0 {
		return "", false
	}

	var owner string

	dir, data := false, false

	for i := start + 1; i < len(args) && args[i] != "&&" && args[i] != ";"; i++ {
		switch a := args[i]; {
		case a == "-d":
			dir = true
		case a == "-o" && i+1 < len(args):
			owner = normalUser(args[i+1])
			i++
		case isDataDir(a):
			data = true
		}
	}

	if !dir || !data {
		return "", false
	}

	if owner == "" {
		owner = rootUser
	}

	return owner, true
}

func isDataDir(p string) bool { return strings.TrimSuffix(p, "/") == dataDir }

func lineMsg(in dockerInstruction, msg string) string {
	return "line " + strconv.Itoa(in.line) + ": " + msg
}

// parseDockerfile splits src into instructions. Comments are dropped and a
// trailing backslash continues an instruction on the next line.
func parseDockerfile(src string) []dockerInstruction {
	var (
		out     []dockerInstruction
		current strings.Builder
		start   int
	)

	for n, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || (trimmed == "" && current.Len() == 0) {
			continue
		}

		if current.Len() == 0 {
			start = n + 1
		}

		cont := strings.HasSuffix(trimmed, `\`)
		current.WriteString(strings.TrimSuffix(trimmed, `\`))
		current.WriteString(" ")

		if cont {
			continue
		}

		if fields := strings.Fields(current.String()); len(fields) > 0 {
			out = append(out, dockerInstruction{line: start, cmd: strings.ToUpper(fields[0]), args: fields[1:]})
		}

		current.Reset()
	}

	return out
}

// TestDockerfileDataDirCatches proves the guard fails on each broken form and
// passes the two ways of owning /data.
func TestDockerfileDataDirCatches(t *testing.T) {
	const build = "FROM golang:1.25 AS build\nRUN mkdir -p /out/data\n"

	for name, tc := range map[string]struct {
		src  string
		want string // "" means the Dockerfile passes
	}{
		"copy-chown-distroless": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build --chown=65532:65532 /out/data /data\n", ""},
		"copy-chown-name": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build --chown=nonroot:nonroot /out/data /data/\n", ""},
		"install-user": {"FROM debian:12\nRUN useradd -u 10001 app \\\n    && install -d -o 10001 -g 10001 -m 0755 /data\nUSER 10001\n", ""},
		"no-data": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build /out/cloudemu /usr/local/bin/cloudemu\n", "does not create /data"},
		"root-owned": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build /out/data /data\n", "owned by 0, but the image runs as 65532"},
		"other-user": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build --chown=65532 /out/data /data\nUSER 1000\n", "the image runs as 1000"},
		"volume": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"COPY --from=build --chown=65532:65532 /out/data /data\nVOLUME /data\n", "line 5: VOLUME"},
		"build-stage-only": {"FROM debian:12 AS build\nRUN install -d -o 65532 /data\nFROM gcr.io/distroless/static-debian12:nonroot\n",
			"does not create /data"},
		"commented": {build + "FROM gcr.io/distroless/static-debian12:nonroot\n" +
			"# COPY --from=build --chown=65532:65532 /out/data /data\n", "does not create /data"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(checkDockerfileDataDir(tc.src), "\n")

			switch {
			case tc.want == "" && got != "":
				t.Fatalf("problems = %q, want none", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Fatalf("problems = %q, want one with %q", got, tc.want)
			}
		})
	}
}
