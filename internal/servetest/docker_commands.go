package servetest

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// DockerCommandsFile is the table of the docker run commands the
// documentation shows for the cloudemu image. TestDockerDocumentedCommands
// runs every line on the images it names, and TestGuardDocumentedDockerCommands
// fails when a Markdown file of the repository shows a command the table lacks.
const DockerCommandsFile = "cmd/cloudemu/testdata/docker_commands.txt"

// The images a table line runs on.
const (
	ImagesBoth    = "both"    // the plain image and the engines image
	ImagesEngines = "engines" // the engines image only: engine flags the plain image refuses
)

// The image kinds a command runs on: the root Dockerfile's image and the
// contrib/server one.
const (
	ImagePlain   = "plain"
	ImageEngines = "engines"
)

// ErrBadDockerCommand means a line of DockerCommandsFile breaks its format.
var ErrBadDockerCommand = errors.New("servetest: bad docker command line")

const dockerCommandFields = 3

// Words of a docker run command line.
const (
	dockerRunVerb     = "run"
	dockerDetach      = "-d"
	dockerName        = "--name"
	dockerVolume      = "--volume"
	dockerVolumeShort = "-v"
	dockerEntrypoint  = "--entrypoint"
	serveVerb         = "serve" // the plain image's command; the engines image accepts it too
)

// DockerCommand is one docker run command for the cloudemu image without the
// options the row sets itself: published ports, --rm, -d, -i, -t, --name and
// --platform.
type DockerCommand struct {
	Images  string   // ImagesBoth or ImagesEngines
	Options []string // the docker run options kept, such as -v cloudemu-data:/data or -e K=V
	Args    []string // the container command after the image
}

// Line is the command as a line of DockerCommandsFile:
// images<TAB>options<TAB>command, "-" for no options or no command.
func (c DockerCommand) Line() string {
	return c.Images + "\t" + joinOrDash(c.Options) + "\t" + joinOrDash(c.Args)
}

// Name is the command for a subtest name.
func (c DockerCommand) Name() string {
	if words := append(slices.Clone(c.Options), c.Args...); len(words) > 0 {
		return strings.Join(words, " ")
	}

	return "no arguments"
}

// ImageKinds returns the images the command runs on, plain first.
func (c DockerCommand) ImageKinds() []string {
	if c.Images == ImagesEngines {
		return []string{ImageEngines}
	}

	return []string{ImagePlain, ImageEngines}
}

// ServeArgs returns the arguments of a DockerCommand that runs serve with flags,
// on both images.
func ServeArgs(flags ...string) []string { return append([]string{serveVerb}, flags...) }

// OneShot reports whether c replaces the image's entrypoint
// (--entrypoint): a command that runs and exits, such as the documented chown
// of a volume an older image wrote, not a server whose listeners answer.
func (c DockerCommand) OneShot() bool {
	for _, o := range c.Options {
		if name, _, _ := strings.Cut(o, "="); name == dockerEntrypoint {
			return true
		}
	}

	return false
}

// DockerCommands reads DockerCommandsFile. Lines are sorted and unique; a
// line starting with # is a comment.
func DockerCommands() ([]DockerCommand, error) {
	root, err := RepoRoot()
	if err != nil {
		return nil, err
	}

	f, err := os.Open(filepath.Join(root, DockerCommandsFile))
	if err != nil {
		return nil, err
	}

	defer f.Close()

	var (
		out  []DockerCommand
		prev string
	)

	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		c, err := parseDockerCommandLine(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", DockerCommandsFile, n, err)
		}

		if c.Line() <= prev {
			return nil, fmt.Errorf("%s:%d: %w: lines must be sorted and unique", DockerCommandsFile, n, ErrBadDockerCommand)
		}

		prev = c.Line()
		out = append(out, c)
	}

	return out, sc.Err()
}

func parseDockerCommandLine(line string) (DockerCommand, error) {
	f := strings.Split(line, "\t")
	if len(f) != dockerCommandFields {
		return DockerCommand{}, fmt.Errorf("%w: want images<TAB>options<TAB>command, got %q", ErrBadDockerCommand, line)
	}

	c := DockerCommand{Images: f[0], Options: fieldsOrNone(f[1]), Args: fieldsOrNone(f[2])}

	switch {
	case c.Images != ImagesBoth && c.Images != ImagesEngines:
		return DockerCommand{}, fmt.Errorf("%w: images %q, want %s or %s", ErrBadDockerCommand, c.Images, ImagesBoth, ImagesEngines)
	case c.Line() != line:
		return DockerCommand{}, fmt.Errorf("%w: write %q (single spaces, - for none)", ErrBadDockerCommand, c.Line())
	}

	return c, nil
}

// cloudemuImage matches the cloudemu image on Docker Hub and on GitHub, any tag.
var cloudemuImage = regexp.MustCompile(`^(?:ghcr\.io/stackshy/cloudemu|cloudemu/cloudemu)(?::([A-Za-z0-9._-]+))?$`)

// ParseDockerRun reads one docker run command as the documentation shows it:
// continuation lines joined, the shell comment removed. It reports false when
// no word is the cloudemu image. A command for the :engines tag (or a
// versioned -engines tag) runs on the engines image only; any other tag needs
// both images.
func ParseDockerRun(command string) (DockerCommand, bool) {
	words := strings.Fields(command)
	if len(words) < 2 || words[0] != "docker" || words[1] != dockerRunVerb {
		return DockerCommand{}, false
	}

	for i := 2; i < len(words); i++ {
		m := cloudemuImage.FindStringSubmatch(words[i])
		if m == nil {
			continue
		}

		c := DockerCommand{Images: ImagesBoth, Options: keptOptions(words[2:i]), Args: slices.Clone(words[i+1:])}
		if m[1] == ImageEngines || strings.HasSuffix(m[1], "-"+ImageEngines) {
			c.Images = ImagesEngines
		}

		return c, true
	}

	return DockerCommand{}, false
}

// keptOptions drops the docker run options the row sets itself.
func keptOptions(opts []string) []string {
	var out []string

	for i := 0; i < len(opts); i++ {
		name, _, inline := strings.Cut(opts[i], "=")

		switch {
		case slices.Contains(droppedFlags(), name):
		case slices.Contains(droppedValueFlags(), name):
			if !inline {
				i++ // the value is the next word
			}
		default:
			out = append(out, opts[i])
		}
	}

	return out
}

// droppedFlags are docker run flags without a value the row sets itself.
func droppedFlags() []string {
	return []string{"--rm", dockerDetach, "--detach", "-i", "--interactive", "-t", "--tty", "-it", "-ti", "-P", "--publish-all"}
}

// droppedValueFlags are docker run flags with a value the row sets itself.
func droppedValueFlags() []string {
	return []string{"-p", "--publish", dockerName, "--platform"}
}

func joinOrDash(words []string) string {
	if len(words) == 0 {
		return noValue
	}

	return strings.Join(words, " ")
}

func fieldsOrNone(s string) []string {
	if s == noValue {
		return nil
	}

	return strings.Fields(s)
}
