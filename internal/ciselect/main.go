// Command ciselect prints what CI has to run for a pull request and in the merge
// queue: the packages to test and the legs of the other jobs that the change can
// break. In the queue it leaves out what the green run of the pull request did
// and nothing that landed later can break.
//
//	go run ./internal/ciselect -base <commit> -head <commit>
//	go run ./internal/ciselect -missed <run>
//	go run ./internal/ciselect -tested <commit>
//
// It works on the import graph go list reports, tests and embedded files
// included, of both commits, so a deleted file or import counts too. In doubt
// everything runs. The answer goes to $GITHUB_OUTPUT and, for people, to
// $GITHUB_STEP_SUMMARY and the log.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Each Test shard gets up to shardPackages packages, each Race shard up to
// racePackages. maxShards is the matrix of a full run, raceShards the most a
// change gets that is not wide.
const (
	shardPackages = 60
	maxShards     = 8
	racePackages  = 10
	raceShards    = 4
	outputMode    = 0o600
)

var (
	errEmpty = errors.New("the change selects no test package: the selection is broken")
	errUsage = errors.New("usage: ciselect -base <commit> -head <commit>, -missed <run>, or -tested <commit>")
)

// platformName matches a file that Go builds for one platform by its name.
var platformName = regexp.MustCompile(`_(windows|linux|darwin|amd64|arm64)\.go$`)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "ciselect:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ciselect", flag.ContinueOnError)
	base := fs.String("base", "", "the commit the pull request starts from")
	head := fs.String("head", "", "the head of the pull request, checked out here")
	tested := fs.String("tested", "", "the commit of a push or the head of a release: leave out what a green run already did")
	missed := fs.String("missed", "", "a red run of development: name what the merged pull requests had left out")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() > 0 || !oneOf(*missed != "", *tested != "", *base != "" && *head != "") {
		return errUsage
	}

	if *tested != "" {
		return reportTested(ctx, out, *tested)
	}

	root, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}

	root = strings.TrimSpace(root)

	if *missed != "" {
		return reportMissed(ctx, out, root, *missed)
	}

	var since *sincePull
	if os.Getenv("GITHUB_EVENT_NAME") == queueEvent {
		since = queuedPull(ctx, out, root, *base, *head)
	}

	p, total, err := planFor(ctx, root, *base, *head, since)
	if err != nil {
		return err
	}

	return p.print(out, total)
}

// print writes the plan to the log, the summary of the run and its outputs.
func (p *plan) print(out io.Writer, total int) error {
	if p.Why == "" && len(p.Tests) == 0 {
		return errEmpty
	}

	text := p.summary(total)
	fmt.Fprintln(out, text)

	if err := appendTo(os.Getenv("GITHUB_STEP_SUMMARY"), "### What this run checks\n\n"+text+"\n"); err != nil {
		return err
	}

	return appendTo(os.Getenv("GITHUB_OUTPUT"), p.outputs())
}

// oneOf reports whether exactly one is true.
func oneOf(modes ...bool) bool {
	n := 0

	for _, m := range modes {
		if m {
			n++
		}
	}

	return n == 1
}

// planFor returns the plan of base...head and how many packages have tests. since
// is what the merge queue knows about the run of the pull request, nil for nothing.
func planFor(ctx context.Context, root, base, head string, since *sincePull) (plan, int, error) {
	start, err := git(ctx, root, "merge-base", base, head)
	if err != nil {
		return plan{}, 0, err
	}

	start = strings.TrimSpace(start)

	changes, err := changed(ctx, root, start, head)
	if err != nil {
		return plan{}, 0, err
	}

	// Some answers need no graph: then the slow part is left out.
	if p, ok := chooseByName(changes); ok {
		return p, 0, nil
	}

	old, remove, err := checkout(ctx, root, start)
	if err != nil {
		return plan{}, 0, err
	}
	defer remove()

	graphs, contrib, err := load(ctx, old, root)
	if err != nil {
		return all(err.Error()), 0, nil //nolint:nilerr // code that does not list runs everything, and Build shows why
	}

	p := choose(changes, graphs, contrib)
	p.SkipTests = skipMutations(changes)

	s, err := readServices(root, graphs[1])
	if err != nil {
		// Without them the plan is that of a shared change, which is more.
		fmt.Fprintln(os.Stderr, "ciselect:", err)

		return p, len(graphs[1].tests), nil
	}

	p.narrow(changes, graphs, s)
	p.fixturesOnly(changes, s)

	if since != nil {
		landed := choose(since.landed, graphs, contrib)
		p.prove(since, &landed)
	}

	return p, len(graphs[1].tests), nil
}

// mutationTests are the packages of the root module with tests that prove a
// guard on broken copies of what it guards.
func mutationTests() []string { return []string{serveDir, guards} }

// skipMutations is the -skip pattern of those tests, for a change of neither
// the guards nor the CI: they take longer than the guards, and only such a
// change can break them.
func skipMutations(changes []change) string {
	if slices.ContainsFunc(changes, func(c change) bool {
		return everything(c.file) || under(c.file, ".github") ||
			slices.ContainsFunc(append(mutationTests(), harness), func(dir string) bool { return under(c.file, dir) })
	}) {
		return ""
	}

	return "Catches$"
}

// checkout puts a commit into a directory of its own.
func checkout(ctx context.Context, root, commit string) (dir string, remove func(), err error) {
	tmp, err := os.MkdirTemp("", "ciselect")
	if err != nil {
		return "", nil, err
	}

	dir = filepath.Join(tmp, "tree")
	remove = func() {
		_, _ = git(ctx, root, "worktree", "remove", "--force", dir)
		_ = os.RemoveAll(tmp)
	}

	if _, err := git(ctx, root, "worktree", "add", "--detach", dir, commit); err != nil {
		remove()

		return "", nil, err
	}

	return dir, remove, nil
}

// load lists the root module and the contrib modules at the base and the head.
func load(ctx context.Context, roots ...string) ([]*graph, map[string][]*graph, error) {
	var graphs []*graph

	contrib := map[string][]*graph{}

	for _, root := range roots {
		g, err := loadGraph(ctx, root, ".")
		if err != nil {
			return nil, nil, err
		}

		graphs = append(graphs, g)

		for _, m := range contribModules() {
			g, err := loadGraph(ctx, root, "contrib/"+m)
			if err != nil {
				return nil, nil, err
			}

			contrib[m] = append(contrib[m], g)
		}
	}

	return graphs, contrib, nil
}

// changed lists the files that differ, a renamed one under both names.
func changed(ctx context.Context, root, base, head string) ([]change, error) {
	raw, err := git(ctx, root, "diff", "--no-renames", "--raw", "-z", base, head)
	if err != nil {
		return nil, err
	}

	builds, err := platformFiles(ctx, root, base, head)
	if err != nil {
		return nil, err
	}

	var dirs []string

	// The base too: a deleted page may have been embedded.
	for _, commit := range []string{base, head} {
		var at []string

		at, err = embedders(ctx, root, commit)
		if err != nil {
			return nil, err
		}

		dirs = append(dirs, at...)
	}

	var out []change

	// Each file is two fields: ":<old mode> <mode> <old id> <id> <status>", the name.
	fields := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		f := fields[i+1]
		docker := path.Ext(f) == markdown && (dockerDoc(ctx, root, base, f) || dockerDoc(ctx, root, head, f))
		embed := slices.ContainsFunc(dirs, func(d string) bool { return under(f, d) })
		out = append(out, change{file: f, docker: docker, edited: edited(fields[i]), embed: embed, platform: builds[f]})
	}

	return out, nil
}

// edited reports an ordinary file that was added or changed.
func edited(entry string) bool {
	const ordinary, absent = "100644", "000000"

	f := strings.Fields(strings.TrimPrefix(entry, ":"))
	if len(f) != 5 || f[1] != ordinary {
		return false
	}

	return f[4] == "M" && f[0] == ordinary || f[4] == "A" && f[0] == absent
}

// embedders are the directories with a Go file that embeds files, at a commit.
// go list knows only the files of one platform, so this reads the source.
func embedders(ctx context.Context, root, commit string) ([]string, error) {
	names, err := git(ctx, root, "grep", "-l", "-z", "-F", "//go:embed", commit, "--", "*.go")

	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil // no match
	}

	if err != nil {
		return nil, err
	}

	var out []string
	for _, f := range strings.Split(strings.TrimSuffix(names, "\x00"), "\x00") {
		out = append(out, path.Dir(strings.TrimPrefix(f, commit+":")))
	}

	return sorted(out), nil
}

// platformFiles are the files of code at the commits that not every platform
// builds: by a build line, or by a name such as lock_windows.go.
func platformFiles(ctx context.Context, root string, commits ...string) (map[string]bool, error) {
	out := map[string]bool{}

	for _, commit := range commits {
		names, err := git(ctx, root, "ls-tree", "-r", "-z", "--name-only", commit)
		if err != nil {
			return nil, err
		}

		for f := range strings.SplitSeq(names, "\x00") {
			if platformName.MatchString(f) {
				out[f] = true
			}
		}

		lines, err := git(ctx, root, "grep", "-l", "-z", "^//go:build", commit, "--", "*.go")

		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			continue // no match
		}

		if err != nil {
			return nil, err
		}

		for f := range strings.SplitSeq(strings.TrimSuffix(lines, "\x00"), "\x00") {
			if f = strings.TrimPrefix(f, commit+":"); !ownTest(f) {
				out[f] = true
			}
		}
	}

	return out, nil
}

// dockerDoc reports whether file shows a docker run line at a commit.
func dockerDoc(ctx context.Context, root, commit, file string) bool {
	text, err := git(ctx, root, "show", commit+":"+file)

	return err == nil && strings.Contains(text, "docker run")
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			err = fmt.Errorf("%w: %s", err, exit.Stderr)
		}

		return "", fmt.Errorf("git %s: %w", args[0], err)
	}

	return string(out), nil
}

// outputs are the lines ci.yml reads. An empty tests with everything=true means
// every package.
func (p *plan) outputs() string {
	full := p.Why != ""

	var b strings.Builder

	fmt.Fprintf(&b, "everything=%t\nroot=%t\ncode=%t\n", full, p.Code, p.Code || len(p.Contrib) > 0)

	if full {
		p.Tests = nil
	}

	fmt.Fprintf(&b, "tests=%s\n", strings.Join(paths(p.Tests), " "))
	fmt.Fprintf(&b, "realuser=%t\n", len(p.Legs) > 0)

	// No cloud is an answer too: an empty line would mean all of them.
	if !full {
		fmt.Fprintf(&b, "clouds=%s\n", cmp.Or(strings.Join(p.Clouds, " "), "none"))
	}

	shards := maxShards
	if !full {
		shards = min(maxShards, max(1, (len(p.Tests)+shardPackages-1)/shardPackages))
	}

	fmt.Fprintf(&b, "shards=%s\n", asJSON(numbers(shards)))

	// More directories than the classifier gives few shards keep its answer, as
	// does the fixed list.
	if p.Race && !p.Subset && len(p.Raced) <= raceShards*racePackages {
		fmt.Fprintf(&b, "race_shards=%s\n", asJSON(numbers(max(1, (len(p.Raced)+racePackages-1)/racePackages))))
	}

	fmt.Fprintf(&b, "race=%t\nrace_subset=%t\n", p.Race, p.Subset)
	fmt.Fprintf(&b, "program=%t\nbinary=%t\n", !p.Text && p.Proven == "", p.binary())
	fmt.Fprintf(&b, "release=%t\ncompat=%t\n", p.Release, p.Compat)
	fmt.Fprintf(&b, "legs=%s\n", asJSON(orEmpty(p.Legs)))
	fmt.Fprintf(&b, "image=%t\nimage_legs=%s\n", len(p.ImageLegs) > 0, asJSON(orEmpty(p.ImageLegs)))
	fmt.Fprintf(&b, "terraform_legs=%s\n", asJSON(orEmpty(p.Terraform)))
	fmt.Fprintf(&b, "skip_tests=%s\nskip_rows=%s\nskip_fixtures=%s\n", p.SkipTests, p.SkipRows, p.SkipFixtures)

	for _, m := range contribModules() {
		fmt.Fprintf(&b, "contrib_%s=%t\n", m, slices.Contains(p.Contrib, m))
	}

	return b.String()
}

// numbers are the shards 1 to n.
func numbers(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i + 1
	}

	return out
}

func paths(dirs []string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, "./"+strings.TrimPrefix(d, "."))
	}

	return out
}

func orEmpty(l []string) []string {
	if l == nil {
		return []string{}
	}

	return l
}

func asJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	return string(b)
}

func appendTo(name, text string) error {
	if name == "" {
		return nil
	}

	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, outputMode) //nolint:gosec // the file GitHub names
	if err != nil {
		return err
	}

	_, err = f.WriteString(text)

	return errors.Join(err, f.Close())
}
