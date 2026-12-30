package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pullRepo is a clone in which pull request 7 changes b.txt, development got a
// change of a.txt after the run of the pull request, and the merge of both is
// checked out, as the queue does.
type pullRepo struct {
	dir                      string
	start, onto, head, merge string
}

func gitDo(t *testing.T, dir string, args ...string) string {
	t.Helper()

	id := []string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}

	out, err := git(t.Context(), dir, append(id, args...)...)
	if err != nil {
		t.Fatal(err)
	}

	return strings.TrimSpace(out)
}

func newPullRepo(t *testing.T) pullRepo {
	t.Helper()

	origin, clone := t.TempDir(), t.TempDir()
	commit := func(files map[string]string) string {
		for name, text := range files {
			if err := os.WriteFile(filepath.Join(origin, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}

			gitDo(t, origin, "add", name)
		}

		gitDo(t, origin, "commit", "-q", "-m", "c")

		return gitDo(t, origin, "rev-parse", "HEAD")
	}

	gitDo(t, origin, "init", "-q", "-b", development)
	start := commit(map[string]string{"a.txt": "1", "b.txt": "1"})
	gitDo(t, origin, "checkout", "-q", "-b", "fix")
	head := commit(map[string]string{"b.txt": "2"})
	gitDo(t, origin, "update-ref", "refs/pull/7/head", head)
	gitDo(t, origin, "checkout", "-q", development)
	commit(map[string]string{"a.txt": "2"})
	gitDo(t, origin, "merge", "-q", "--squash", "fix")
	merge := commit(nil)

	gitDo(t, clone, "clone", "-q", origin, ".")

	return pullRepo{dir: clone, start: start, onto: gitDo(t, clone, "rev-parse", "HEAD~1"), head: head, merge: merge}
}

// pullRun is a green run of the pull request on its head, tested onto a commit.
func pullRun(head, onto string) fakeRun {
	jobs := fullRun()
	i := slices.IndexFunc(jobs, func(j ciJob) bool { return j.Name == changesJob })

	step := fmt.Sprintf(`{"steps":[{"name":%q,"conclusion":"success"}]}`, ontoStep+onto)
	if err := json.Unmarshal([]byte(step), &jobs[i]); err != nil {
		panic(err)
	}

	r := knownRun(pullRunID, pullEvent, "fix", jobs)
	r.SHA = head

	return r
}

// TestSincePull: only a green run of the pull request on the same head, whose merge
// has exactly the files of the queue, lets the queue leave work out, and what landed
// after that run is what it has to look at.
func TestSincePull(t *testing.T) {
	r := newPullRepo(t)
	good := func() fakeRun { return pullRun(r.head, r.start) }
	with := func(change func(x *fakeRun)) []fakeRun {
		x := good()
		change(&x)

		return []fakeRun{x}
	}

	for name, tc := range map[string]struct {
		runs   []fakeRun
		number string
		base   string
		down   string
		landed []string // nil: no answer
		err    error
	}{
		"green":            {runs: []fakeRun{good()}, landed: []string{"a.txt"}},
		"nothing-landed":   {runs: []fakeRun{pullRun(r.head, r.onto)}, landed: []string{}},
		"of-a-fork":        {runs: with(func(x *fakeRun) { x.Repo.Name = "x/r" }), landed: []string{"a.txt"}},
		"no-run":           {err: errNoGreen},
		"red":              {runs: with(func(x *fakeRun) { x.Conclusion = "failure" }), err: errNoGreen},
		"newest-red":       {runs: append(with(func(x *fakeRun) { x.ID, x.Number, x.Conclusion = 9, 9, "cancelled" }), good()), err: errNoGreen},
		"gate-left-out":    {runs: with(func(x *fakeRun) { x.jobs = set(x.jobs, testJob, skipped) }), err: errNoGreen},
		"other-head":       {runs: with(func(x *fakeRun) { x.SHA = r.start }), err: errNoGreen},
		"no-step":          {runs: with(func(x *fakeRun) { x.jobs = fullRun() }), err: errNoOnto},
		"step-of-no-place": {runs: []fakeRun{pullRun(r.head, "development")}, err: errNoOnto},
		"other-history":    {runs: []fakeRun{pullRun(r.head, r.head)}, err: errGit},
		"other-pull":       {runs: []fakeRun{good()}, number: "8", err: errGit},
		"other-files":      {runs: []fakeRun{good()}, base: r.start, err: errChanged},
		"api-down":         {runs: []fakeRun{good()}, down: "workflows", err: errDown},
	} {
		t.Run(name, func(t *testing.T) {
			polls := 0
			h := history{repo: "o/r", self: ownRunID, sleep: func(time.Duration) { polls++ }, get: answers(t, tc.runs, tc.down, &polls)}

			number, base := "7", r.onto
			if tc.number != "" {
				number = tc.number
			}

			if tc.base != "" {
				base = tc.base
			}

			got, err := h.since(t.Context(), r.dir, number, base, r.merge)

			switch {
			case tc.err == errGit || tc.err == errDown:
				if err == nil {
					t.Fatal("an answer, want none")
				}
			case !errors.Is(err, tc.err):
				t.Fatalf("err = %v, want %v", err, tc.err)
			}

			if tc.err != nil {
				return
			}

			files := []string{}
			for _, c := range got.landed {
				files = append(files, c.file)
			}

			if !slices.Equal(files, tc.landed) {
				t.Errorf("landed %v, want %v", files, tc.landed)
			}
		})
	}
}

var (
	errGit  = errors.New("git fails")
	errDown = errors.New("the API is down")
)

// TestPushAfterAPull: a pull request merged by hand has no run of the queue. Its
// own green run on the head counts as it does in the queue: the commit has its
// files, the run says which commit of development it was tested on, and what landed
// since is looked at. A pull request that changes what decides is no proof of itself.
func TestPushAfterAPull(t *testing.T) {
	r := newPullRepo(t)
	green := func(onto string) []fakeRun { return []fakeRun{pullRun(r.head, onto)} }
	unnamed := pullRun(r.head, r.start)
	unnamed.jobs = fullRun()

	for name, tc := range map[string]struct {
		subject string
		runs    []fakeRun
		edits   string
		shared  bool     // the plan of the change runs everything
		landed  []string // nil: everything runs
		why     string
	}{
		"nothing-landed": {runs: green(r.onto), landed: []string{}, why: "Run 8 of the pull request tested its head"},
		"old-base":       {runs: green(r.start), landed: []string{"a.txt"}, why: "tested its head"},
		"other-history":  {runs: green(r.head), why: "does not count"},
		"no-step":        {runs: []fakeRun{unnamed}, why: errNoOnto.Error()},
		"no-number":      {subject: "fix: x", runs: green(r.onto), why: "names no pull request"},
		"other-number":   {subject: "fix: x (#8)", runs: green(r.onto), why: "does not count"},
		"no-run":         {why: "no run of pull request 7"},
		"red":            {runs: []fakeRun{func() fakeRun { x := pullRun(r.head, r.onto); x.Conclusion = "failure"; return x }()}, why: "does not count"},
		"faked-ci":       {runs: green(r.onto), edits: ".github/workflows/ci.yml", why: "ci.yml can change any job"},
		"faked-choice":   {runs: green(r.onto), edits: "internal/ciselect/queue.go", why: "queue.go can change any job"},
		"shared":         {runs: green(r.onto), shared: true, why: "not known"},
	} {
		t.Run(name, func(t *testing.T) {
			var landed []string

			polls := 0
			h := history{repo: "o/r", self: ownRunID, sleep: func(time.Duration) { polls++ }, get: answers(t, tc.runs, "", &polls)}

			got := h.answer(t.Context(), &place{
				event: pushEvent, ref: "refs/heads/" + development, head: r.merge, subject: cmp.Or(tc.subject, "fix: x (#7)"), root: r.dir,
				pushed: func(ctx context.Context) ([]string, []change, error) {
					commits, changes, err := pushedCommits(ctx, r.dir, r.onto, r.merge)
					if tc.edits != "" {
						changes = append(changes, change{file: tc.edits})
					}

					return commits, changes, err
				},
				plan: func(_ context.Context, base, head string, since *sincePull) (plan, error) {
					if tc.shared {
						return all("x"), nil
					}

					landed = []string{}
					for _, c := range since.landed {
						landed = append(landed, c.file)
					}

					return plan{Code: true, Tests: []string{guards, "providers/aws/sns"}, Legs: []string{"aws"}, Proven: since.run}, nil
				},
			})
			if (len(got.outputs) > 0) != (tc.landed != nil) || !strings.Contains(got.why, tc.why) || !slices.Equal(landed, tc.landed) {
				t.Fatalf("leaves out %v because %q after %v, want %v after %v", got.outputs, got.why, landed, tc.why, tc.landed)
			}

			if text := strings.Join(got.outputs, "\n"); tc.landed != nil && (!strings.Contains(text, "root=true") || !strings.Contains(text, "providers/aws/sns") ||
				!strings.Contains(text, "lint=true") || !strings.HasSuffix(text, "binary=true")) {
				t.Errorf("the push must run the plan and the jobs that save caches, got\n%s", text)
			}
		})
	}

	// A push that does not say what was there before, or after another history.
	for _, before := range []string{"", "0000000000000000000000000000000000000000", r.head} {
		if commits, _, err := pushedCommits(t.Context(), r.dir, before, r.merge); err == nil {
			t.Errorf("a push after %q has the commits %v, want an error", before, commits)
		}
	}
}

// TestQueueRunsAll: after a change of what can change any job the queue gives no
// answer, so every leg runs. The pull request itself gets a sample of the slow legs.
func TestQueueRunsAll(t *testing.T) {
	for event, want := range map[string]bool{queueEvent: false, pullEvent: true} {
		output := filepath.Join(t.TempDir(), "output")

		t.Setenv("GITHUB_EVENT_NAME", event)
		t.Setenv("GITHUB_OUTPUT", output)
		t.Setenv("GITHUB_STEP_SUMMARY", "")

		p := all("go.mod")
		if err := p.print(io.Discard, 1); err != nil {
			t.Fatal(err)
		}

		if _, err := os.Stat(output); (err == nil) != want {
			t.Errorf("%s leaves an answer: %v, want %v", event, err == nil, want)
		}
	}
}

// TestProve holds what the queue repeats of a pull request after its green run.
func TestProve(t *testing.T) {
	graphs, contrib := repoGraphs(t)

	const sns, memstore = "providers/aws/sns/sns.go", "internal/memstore/memstore.go"

	for name, tc := range map[string]struct {
		pull, landed []string
		tests, left  []string
		legs         []string
		contrib      []string
		lint         bool // Go code landed
		race, whole  bool // whole: the plan of the pull request
	}{
		"nothing-landed": {pull: []string{sns}, left: []string{"providers/aws/sns", "server/aws"}},
		"a-page":         {pull: []string{sns}, landed: []string{"docs/features.md"}, left: []string{"providers/aws/sns", "server/aws"}},
		"other-cloud":    {pull: []string{sns}, lint: true, landed: []string{"providers/gcp/gcs/gcs.go"}, tests: []string{"persist"}, left: []string{"providers/aws/sns"}, legs: []string{"other"}},
		"other-service": {pull: []string{sns}, lint: true, landed: []string{"providers/aws/acm/acm.go"}, tests: []string{"server/aws"}, left: []string{"providers/aws/sns"},
			legs: []string{"aws", "aws-state", "other"}},
		"same-service": {pull: []string{sns}, lint: true, landed: []string{"providers/aws/sns/topic.go"}, tests: []string{"providers/aws/sns"}, legs: []string{"aws", "aws-state", "other"}, race: true},
		"shared-landed": {pull: []string{sns}, lint: true, landed: []string{memstore}, tests: []string{"providers/aws/sns", "server/aws"}, left: []string{"providers/gcp/gcs"},
			legs: []string{"aws", "aws-state", "other"}, race: true},
		"shared-pull": {pull: []string{memstore}, lint: true, landed: []string{"providers/gcp/gcs/gcs.go"}, tests: []string{"providers/gcp/gcs"}, left: []string{"providers/aws/sns"},
			legs: []string{"gcp", "other"}, race: true},
		"module-pull":  {pull: []string{"contrib/testcontainers/module.go"}, lint: true, landed: []string{sns}, contrib: []string{testcontainers}, race: true},
		"module-alone": {pull: []string{"contrib/testcontainers/module.go"}},
		"go-mod":       {pull: []string{"go.mod"}, landed: []string{sns}, whole: true},
		"go-mod-lands": {pull: []string{sns}, landed: []string{"go.mod"}, whole: true},
		"lost-package": {pull: []string{sns}, landed: []string{"somewhere/gone.go"}, whole: true},
	} {
		t.Run(name, func(t *testing.T) {
			changes := func(files []string) (out []change) {
				for _, f := range files {
					out = append(out, change{file: f, edited: true})
				}

				return out
			}

			p, since := choose(changes(tc.pull), graphs, contrib), sincePull{run: "Run 8", landed: changes(tc.landed)}
			before := p.outputs()
			landed := choose(since.landed, graphs, contrib)
			p.prove(&since, &landed)

			if got := p.Proven == ""; got != tc.whole || got && p.outputs() != before {
				t.Fatalf("the whole plan stays: %v, want %v\n%s", got, tc.whole, p.outputs())
			}

			if tc.whole {
				return
			}

			for _, want := range append([]string{guards}, tc.tests...) {
				if !slices.Contains(p.Tests, want) {
					t.Errorf("%s is not tested again: %v", want, p.Tests)
				}
			}

			for _, not := range tc.left {
				if slices.Contains(p.Tests, not) {
					t.Errorf("%s is tested again", not)
				}
			}

			if !slices.Equal(p.Legs, tc.legs) || !slices.Equal(p.Contrib, tc.contrib) || p.Race != tc.race {
				t.Errorf("legs %v, modules %v and race %v, want %v, %v and %v", p.Legs, p.Contrib, p.Race, tc.legs, tc.contrib, tc.race)
			}

			if got := p.outputs(); !strings.Contains(got, "binary=true\n") || !strings.Contains(got, fmt.Sprintf("program=%t\n", tc.lint)) || !strings.Contains(p.summary(1), since.run) {
				t.Errorf("Build has to run, and Lint: %v, got\n%s", tc.lint, got)
			}
		})
	}
}

// TestQueuedPull: a run whose branch names no pull request repeats everything.
func TestQueuedPull(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "o/r")

	var out strings.Builder

	for _, ref := range []string{"", "refs/heads/development", "refs/heads/gh-readonly-queue/master/pr-7-abc"} {
		t.Setenv("GITHUB_REF", ref)

		if got := queuedPull(context.Background(), &out, ".", "a", "b"); got != nil || !strings.Contains(out.String(), errNoPull.Error()) {
			t.Errorf("ref %q gives %+v and says %q", ref, got, out.String())
		}
	}
}
