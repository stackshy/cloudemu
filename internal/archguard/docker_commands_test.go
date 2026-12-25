package archguard

import (
	"fmt"
	"go/ast"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// dockerCommandsRow is the row that runs servetest.DockerCommandsFile.
const dockerCommandsRow = "TestDockerDocumentedCommands"

// TestGuardDocumentedDockerCommands keeps every docker run command the docs
// show for the cloudemu image under test. Each command in README.md or
// docs/**/*.md for ghcr.io/stackshy/cloudemu or cloudemu/cloudemu (any tag)
// is a line of servetest.DockerCommandsFile, a command for the plain image a
// "both" line, and TestDockerDocumentedCommands in cmd/cloudemu runs that
// table on the plain and the engines image.
func TestGuardDocumentedDockerCommands(t *testing.T) {
	s := repo(t)

	table, err := servetest.DockerCommands()
	if err != nil {
		t.Fatal(err)
	}

	docs, err := dockerDocFiles(s.root)
	if err != nil {
		t.Fatal(err)
	}

	for _, rel := range docs {
		b, err := os.ReadFile(filepath.Join(s.root, rel))
		if err != nil {
			t.Fatal(err)
		}

		for _, p := range checkDocumentedDockerRuns(rel, string(b), table) {
			t.Error(p)
		}
	}

	if !rowRunsDockerCommands(t, s) {
		t.Errorf("no test %s in cmd/cloudemu calls servetest.DockerCommands and servetest.StartDockerCommand", dockerCommandsRow)
	}
}

// dockerDocFiles are README.md and every Markdown file under docs/.
func dockerDocFiles(root string) ([]string, error) {
	out := []string{"README.md"}

	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".md") {
			return err
		}

		rel, err := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))

		return err
	})

	slices.Sort(out)

	return out, err
}

// checkDocumentedDockerRuns reports every cloudemu docker run command of a
// document that the table does not run.
func checkDocumentedDockerRuns(rel, src string, table []servetest.DockerCommand) []string {
	var out []string

	for _, r := range documentedDockerRuns(src) {
		c, ok := servetest.ParseDockerRun(r.command)
		if !ok || dockerCommandCovered(c, table) {
			continue
		}

		out = append(out, fmt.Sprintf("%s:%d: %q is not tested: add the line %q to %s",
			rel, r.line, r.command, c.Line(), servetest.DockerCommandsFile))
	}

	return out
}

// dockerCommandCovered reports whether a table line runs the documented
// command on every image it needs: a "both" line runs on both images.
func dockerCommandCovered(doc servetest.DockerCommand, table []servetest.DockerCommand) bool {
	for _, c := range table {
		if slices.Equal(c.Options, doc.Options) && slices.Equal(c.Args, doc.Args) &&
			(c.Images == doc.Images || c.Images == servetest.ImagesBoth) {
			return true
		}
	}

	return false
}

// documentedRun is one docker run command of a document, at its first line.
type documentedRun struct {
	line    int
	command string
}

// documentedDockerRuns finds the docker run commands of a Markdown text. In a
// code span a command ends at the closing backtick; elsewhere at the end of
// the line, joined with the lines a trailing backslash continues, without
// shell comments.
func documentedDockerRuns(src string) []documentedRun {
	const marker = "docker run"

	lines := strings.Split(src, "\n")

	var out []documentedRun

	for i := 0; i < len(lines); i++ {
		line := lines[i]

		for from := 0; ; {
			k := strings.Index(line[from:], marker)
			if k < 0 {
				break
			}

			k += from

			if strings.Count(line[:k], "`")%2 == 0 {
				cmd, last := shellCommand(lines, i, k)
				out = append(out, documentedRun{line: i + 1, command: cmd})
				i = last

				break
			}

			end := strings.IndexByte(line[k:], '`')
			if end < 0 {
				end = len(line) - k
			}

			out = append(out, documentedRun{line: i + 1, command: line[k : k+end]})
			from = k + end
		}
	}

	return out
}

// shellCommand returns the command that starts at lines[i][k:] with the
// lines a trailing backslash continues, and the index of its last line.
func shellCommand(lines []string, i, k int) (string, int) {
	var parts []string

	for part := lines[i][k:]; ; part = lines[i] {
		part = strings.TrimSpace(withoutComment(part))
		cont := strings.HasSuffix(part, `\`)
		parts = append(parts, strings.TrimSpace(strings.TrimSuffix(part, `\`)))

		if !cont || i+1 == len(lines) {
			return strings.Join(parts, " "), i
		}

		i++
	}
}

// withoutComment cuts a shell comment: a # at the start or after a blank.
func withoutComment(s string) string {
	for j := range len(s) {
		if s[j] == '#' && (j == 0 || s[j-1] == ' ' || s[j-1] == '\t') {
			return s[:j]
		}
	}

	return s
}

// rowRunsDockerCommands reports whether a test function named
// dockerCommandsRow in cmd/cloudemu reads the table and starts its commands.
func rowRunsDockerCommands(t *testing.T, s *source) bool {
	t.Helper()

	for _, rel := range s.files {
		if !strings.HasPrefix(rel, "cmd/cloudemu/") || !strings.HasSuffix(rel, "_test.go") {
			continue
		}

		f, err := s.parse(rel)
		if err != nil {
			t.Fatal(err)
		}

		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == dockerCommandsRow && fn.Body != nil &&
				callsSelector(fn.Body, "servetest", "DockerCommands") && callsSelector(fn.Body, "servetest", "StartDockerCommand") {
				return true
			}
		}
	}

	return false
}

func callsSelector(n ast.Node, pkg, name string) bool {
	found := false

	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && isSelector(call.Fun, pkg, name) {
			found = true
		}

		return !found
	})

	return found
}

// TestDocumentedDockerCommandsCatches proves the guard reports a documented
// command the table lacks, a plain-image command with only an engines line and
// a changed flag, and reads continued lines, comments and code spans.
func TestDocumentedDockerCommandsCatches(t *testing.T) {
	table := []servetest.DockerCommand{
		{Images: servetest.ImagesBoth},
		{Images: servetest.ImagesBoth, Args: strings.Fields("serve --host 0.0.0.0 --providers aws,azure,gcp,oci")},
		{Images: servetest.ImagesEngines, Args: strings.Fields("--host 0.0.0.0 --cache=redis")},
	}

	for name, tc := range map[string]struct {
		doc  string
		want string // "" means the document passes
	}{
		"readme-block": {"```sh\ndocker run --rm -p 4566:4566 -p 4568:4568 cloudemu/cloudemu\n```\n", ""},
		"code-span":    {"1. Run the server: `docker run -p 4566:4566 cloudemu/cloudemu`.\n", ""},
		"continued": {"```sh\ndocker run --rm -p 4566:4566 \\\n  cloudemu/cloudemu   # Apple Silicon: add --platform\n```\n" +
			"docker run --rm -p 4571:4571 ghcr.io/stackshy/cloudemu:latest \\\n  serve --host 0.0.0.0 \\\n  --providers aws,azure,gcp,oci\n", ""},
		"engines-tag":  {"docker run --rm -p 4566-4570:4566-4570 ghcr.io/stackshy/cloudemu:engines \\\n  --host 0.0.0.0 --cache=redis\n", ""},
		"engines-both": {"docker run ghcr.io/stackshy/cloudemu:engines\n", ""},
		"prose":        {"add `--platform linux/amd64` to `docker run` if the image does not start; the next docker run restores it\n", ""},
		"other-image":  {"docker run --rm --network container:x postgres:17-alpine psql -c 'SELECT 1'\n", ""},
		"missing": {"intro\n```sh\ndocker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest \\\n" +
			"  serve --host 0.0.0.0 --persist --state-file /data/state.json\n```\n",
			"doc.md:3: \"docker run -p 4566:4566 -v cloudemu-data:/data ghcr.io/stackshy/cloudemu:latest serve --host 0.0.0.0 " +
				"--persist --state-file /data/state.json\" is not tested: add the line \"both\\t-v cloudemu-data:/data\\t" +
				"serve --host 0.0.0.0 --persist --state-file /data/state.json\""},
		"plain-needs-both": {"`docker run cloudemu/cloudemu --host 0.0.0.0 --cache=redis`\n", "add the line \"both\\t-\\t--host 0.0.0.0 --cache=redis\""},
		"changed-flag":     {"docker run cloudemu/cloudemu serve --host 0.0.0.0 --providers aws,oci\n", "doc.md:1:"},
		"second-span":      {"`docker run cloudemu/cloudemu` or `docker run cloudemu/cloudemu serve --quiet`\n", "serve --quiet"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(checkDocumentedDockerRuns("doc.md", tc.doc, table), "\n")

			switch {
			case tc.want == "" && got != "":
				t.Fatalf("problems = %q, want none", got)
			case tc.want != "" && !strings.Contains(got, tc.want):
				t.Fatalf("problems = %q, want one with %q", got, tc.want)
			}
		})
	}
}

// TestDocumentedDockerCommandsTableComplete proves a line removed from the
// real table fails the guard on the real docs.
func TestDocumentedDockerCommandsTableComplete(t *testing.T) {
	s := repo(t)

	table, err := servetest.DockerCommands()
	if err != nil {
		t.Fatal(err)
	}

	docs, err := dockerDocFiles(s.root)
	if err != nil {
		t.Fatal(err)
	}

	var src strings.Builder

	for _, rel := range docs {
		b, err := os.ReadFile(filepath.Join(s.root, rel))
		if err != nil {
			t.Fatal(err)
		}

		src.Write(b)
		src.WriteString("\n")
	}

	for i, c := range table {
		without := slices.Delete(slices.Clone(table), i, i+1)
		if !dockerCommandDocumented(src.String(), c) {
			continue // a line the docs imply, such as the README's OCI serve flags
		}

		if p := checkDocumentedDockerRuns("docs", src.String(), without); len(p) == 0 {
			t.Errorf("removing %q from the table does not fail the guard", c.Line())
		}
	}
}

// dockerCommandDocumented reports whether a document shows the command.
func dockerCommandDocumented(src string, c servetest.DockerCommand) bool {
	for _, r := range documentedDockerRuns(src) {
		if doc, ok := servetest.ParseDockerRun(r.command); ok && dockerCommandCovered(doc, []servetest.DockerCommand{c}) {
			return true
		}
	}

	return false
}
