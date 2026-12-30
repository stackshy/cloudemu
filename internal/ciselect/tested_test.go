package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	testedCommit = "abc123"
	queueRunID   = 7
	pushRunID    = 6
	pullRunID    = 8
	ownRunID     = 99
)

// fullRun is every job of a run that left nothing out, green.
func fullRun(more ...ciJob) []ciJob {
	out := make([]ciJob, 0, len(fullJobs()))
	for _, name := range append(fullJobs(), "Race (1/4)", "Release builds (linux/amd64)") {
		out = append(out, ciJob{Name: name, Status: completed, Conclusion: success})
	}

	for _, name := range notInFull() {
		out = append(out, ciJob{Name: name + " (x)", Status: completed, Conclusion: skipped})
	}

	return append(out, more...)
}

// releaseRun is the run of the pull request of a release that reused a full run.
func releaseRun(t *testing.T, step string) []ciJob {
	t.Helper()

	var changes ciJob
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"name":%q,"status":"completed","conclusion":"success","steps":[{"name":%q,"conclusion":%q}]}`,
		changesJob, releaseStep, step)), &changes); err != nil {
		t.Fatal(err)
	}

	out := []ciJob{changes, {Name: "Real-user (${{ matrix.leg }})", Status: completed, Conclusion: skipped}}
	for _, name := range releaseGates() {
		out = append(out, ciJob{Name: name, Status: completed, Conclusion: success})
	}

	for i := range treeShards {
		out = append(out, ciJob{Name: fmt.Sprintf("Race (%d/%d)", i+1, treeShards), Status: completed, Conclusion: success})
	}

	return out
}

// set returns jobs with another conclusion for one of them, "" to drop it.
func set(jobs []ciJob, name, conclusion string) []ciJob {
	out := slices.Clone(jobs)

	i := slices.IndexFunc(out, func(j ciJob) bool { return j.Name == name })
	if conclusion == "" {
		return slices.Delete(out, i, i+1)
	}

	out[i].Conclusion = conclusion

	return out
}

// fakeRun is a run GitHub knows, which ends after some polls.
type fakeRun struct {
	ciRun

	jobs []ciJob
	ends int
}

func knownRun(id int64, event, branch string, jobs []ciJob) fakeRun {
	r := fakeRun{jobs: jobs, ciRun: ciRun{ID: id, Number: id, SHA: testedCommit, Branch: branch, Event: event, Status: completed, Conclusion: success}}
	r.Repo = &struct {
		Name string `json:"full_name"`
	}{"o/r"}

	return r
}

func redRun(id int64, event, branch string) fakeRun {
	r := knownRun(id, event, branch, fullRun())
	r.Conclusion = "failure"

	return r
}

func answers(t *testing.T, runs []fakeRun, down string, polls *int) api {
	t.Helper()

	return func(_ context.Context, path string) ([]byte, error) {
		if down != "" && strings.Contains(path, down) {
			return nil, errors.New("HTTP 502")
		}

		if q, ok := strings.CutPrefix(path, "workflows/ci.yml/runs?"); ok {
			list := []ciRun{}

			for i := range runs {
				if strings.Contains(q, "event="+runs[i].Event+"&") {
					list = append(list, runs[i].ciRun)
				}
			}

			return json.Marshal(map[string]any{"workflow_runs": list})
		}

		for i := range runs {
			switch r := runs[i]; path {
			case fmt.Sprintf("runs/%d", r.ID):
				if *polls < r.ends {
					r.Status, r.Conclusion = "in_progress", ""
				}

				return json.Marshal(r.ciRun)
			case fmt.Sprintf("runs/%d/jobs?per_page=%d&page=1", r.ID, jobsPage):
				return json.Marshal(map[string]any{"jobs": r.jobs})
			}
		}

		return nil, fmt.Errorf("unexpected path %s", path)
	}
}

// TestTested: only a green run on this commit and in this repository lets a run
// leave its work out: for a push one of the merge queue (or of its pull request,
// TestPushAfterAPull), for a release and the run of the afternoon one that left
// nothing out. Anything else runs everything.
func TestTested(t *testing.T) {
	const queue = queueBranch + "pr-1-abc"

	push := place{event: pushEvent, ref: "refs/heads/development", head: testedCommit}
	daily := place{event: nightEvent, ref: "refs/heads/development", head: testedCommit}
	release := place{event: pullEvent, base: "master", head: testedCommit}
	merge := place{event: pushEvent, ref: "refs/heads/master", head: "merge"}

	full := knownRun(queueRunID, queueEvent, queue, fullRun())
	other := func(change func(r *fakeRun)) []fakeRun {
		r := knownRun(queueRunID, queueEvent, queue, fullRun())
		change(&r)

		return []fakeRun{r}
	}
	jobs := func(j []ciJob) []fakeRun { return other(func(r *fakeRun) { r.jobs = j }) }
	pulled := func(step string) fakeRun { return knownRun(pullRunID, pullEvent, development, releaseRun(t, step)) }

	for name, tc := range map[string]struct {
		at    place
		runs  []fakeRun
		down  string
		files string   // of the merge, "same" by default
		more  []string // other commits of the push
		edits string   // a file the push changes
		want  bool
		why   string
	}{
		"push":                {at: push, runs: []fakeRun{full}, want: true, why: "tested this commit"},
		"push-queue-ends":     {at: push, runs: other(func(r *fakeRun) { r.ends = 3 }), want: true, why: "tested this commit"},
		"push-queue-off":      {at: push, why: "no run of the merge queue"},
		"push-own-run":        {at: push, runs: []fakeRun{knownRun(pushRunID, pushEvent, development, fullRun())}, why: "no run of the merge queue"},
		"push-never-ends":     {at: push, runs: other(func(r *fakeRun) { r.ends = 1000 }), why: "did not end"},
		"push-red":            {at: push, runs: other(func(r *fakeRun) { r.Conclusion = "failure" }), why: "ended with failure"},
		"push-cancelled":      {at: push, runs: other(func(r *fakeRun) { r.Conclusion = "cancelled" }), why: "ended with cancelled"},
		"push-red-job":        {at: push, runs: jobs(set(fullRun(), "Lint", "failure")), why: `Lint ended with "failure"`},
		"daily-job-left-out":  {at: daily, runs: jobs(set(fullRun(), "Contrib (server)", skipped)), why: "Contrib (server) was left out"},
		"daily-leg-missing":   {at: daily, runs: jobs(set(fullRun(), "Terraform (azure-2)", "")), why: "Terraform (azure-2) did not run"},
		"push-gate-missing":   {at: push, runs: jobs(set(fullRun(), testJob, "")), why: "Test did not run"},
		"daily-race-missing":  {at: daily, runs: jobs(set(fullRun(), "Race (1/4)", "")), why: "Race did not run"},
		"daily-shard-missing": {at: daily, runs: jobs(set(fullRun(), "Test (8/8)", "")), why: "Test (8/8) did not run"},
		"daily-new-job-out":   {at: daily, runs: jobs(fullRun(ciJob{Name: "New check", Status: completed, Conclusion: skipped})), why: "New check was left out"},
		"push-other-commit":   {at: push, runs: other(func(r *fakeRun) { r.SHA = "def" }), why: "no run of the merge queue"},
		"push-other-branch":   {at: push, runs: other(func(r *fakeRun) { r.Branch = "gh-readonly-queue/master/pr-1" }), why: "no run of the merge queue"},
		"push-fork":           {at: push, runs: other(func(r *fakeRun) { r.Repo.Name = "x/r" }), why: "no run of the merge queue"},
		"push-no-repo":        {at: push, runs: other(func(r *fakeRun) { r.Repo = nil }), why: "no run of the merge queue"},
		"push-newest-red": {at: push, why: "run 9: it ended with failure", runs: append(other(func(r *fakeRun) {
			r.ID, r.Number, r.Conclusion = 9, 9, "failure"
		}), full)},
		"push-api-down":  {at: push, runs: []fakeRun{full}, down: "workflows", why: "does not answer"},
		"push-run-down":  {at: push, runs: []fakeRun{full}, down: "runs/7", why: "does not answer"},
		"push-jobs-down": {at: push, runs: []fakeRun{full}, down: "jobs", why: "does not answer"},
		"push-of-two":    {at: push, more: []string{"abd"}, why: "for each of the 2", runs: []fakeRun{full}},
		"push-ci":        {at: push, edits: ".github/workflows/ci.yml", why: "is no proof", runs: []fakeRun{full}},
		"push-selection": {at: push, edits: "internal/ciselect/tested.go", why: "is no proof", runs: []fakeRun{full}},
		"push-go-mod":    {at: push, edits: "contrib/server/go.mod", why: "is no proof", runs: []fakeRun{full}},
		"push-code":      {at: push, edits: "providers/aws/sns/sns.go", want: true, why: "tested this commit", runs: []fakeRun{full}},
		"other-push":     {at: place{event: pushEvent, ref: "refs/heads/fix", head: testedCommit}, runs: []fakeRun{full}, why: "no push and no release"},
		"queue":          {at: place{event: queueEvent, ref: "refs/heads/" + queue, head: testedCommit}, runs: []fakeRun{full}, why: "no push and no release"},
		"pull-request":   {at: place{event: pullEvent, base: development, head: testedCommit}, runs: []fakeRun{full}, why: "no push and no release"},
		"push-small": {at: push, want: true, why: "tested this commit",
			runs: jobs(set(set(fullRun(), "Contrib (server)", skipped), "Terraform (azure-2)", ""))},
		"daily":              {at: daily, runs: []fakeRun{full}, want: true, why: "left nothing out"},
		"daily-after-daily":  {at: daily, runs: []fakeRun{knownRun(pushRunID, nightEvent, development, fullRun())}, want: true, why: "left nothing out"},
		"daily-itself":       {at: daily, runs: []fakeRun{knownRun(ownRunID, nightEvent, development, fullRun())}, why: "no run of the merge queue"},
		"daily-other-branch": {at: place{event: nightEvent, ref: "refs/heads/fix", head: testedCommit}, runs: []fakeRun{full}, why: "no push and no release"},
		"daily-newest-red": {at: daily, why: "run 9: it ended with failure", runs: append([]fakeRun{knownRun(pushRunID, nightEvent, development, fullRun())},
			redRun(9, nightEvent, development))},
		"daily-after-reuse": {at: daily, want: true, why: "left nothing out", runs: []fakeRun{
			knownRun(9, nightEvent, development, set(fullRun(), "Lint", skipped)), knownRun(pushRunID, nightEvent, development, fullRun()),
		}},
		"release-of-daily": {at: release, runs: []fakeRun{knownRun(pushRunID, nightEvent, development, fullRun())}, want: true, why: "left nothing out"},
		"release":          {at: release, runs: []fakeRun{full}, want: true, why: "left nothing out"},
		"release-of-push":  {at: release, runs: []fakeRun{knownRun(pushRunID, pushEvent, development, fullRun())}, want: true, why: "left nothing out"},
		"release-push-reused": {at: release, why: "Race (1/4) was left out",
			runs: []fakeRun{knownRun(pushRunID, pushEvent, development, set(fullRun(), "Race (1/4)", skipped))}},
		"release-other-files": {at: release, runs: []fakeRun{full}, files: "other", why: "not those of its head"},
		"release-untested":    {at: release, why: "no run"},
		"merge":               {at: merge, runs: []fakeRun{full, pulled(success)}, want: true, why: "its head ran everything"},
		"merge-other-files":   {at: merge, runs: []fakeRun{full, pulled(success)}, files: "other", why: "not those of its head"},
		"merge-no-merge":      {at: place{event: pushEvent, ref: "refs/heads/master", head: "plain"}, runs: []fakeRun{full, pulled(success)}, why: "no merge"},
		"merge-not-raced":     {at: merge, runs: []fakeRun{full}, why: "no run of the pull request"},
		"merge-of-other":      {at: merge, runs: []fakeRun{full, pulled(skipped)}, why: "tested other files"},
		"merge-untested":      {at: merge, runs: []fakeRun{pulled(success)}, why: "no run of the merge queue"},
		"merge-race-short": {at: merge, why: "Race (10/10) did not pass",
			runs: []fakeRun{full, knownRun(pullRunID, pullEvent, development, set(releaseRun(t, success), "Race (10/10)", ""))}},
		"merge-race-skipped": {at: merge, why: "Race (3/10) did not pass",
			runs: []fakeRun{full, knownRun(pullRunID, pullEvent, development, set(releaseRun(t, success), "Race (3/10)", skipped))}},
	} {
		t.Run(name, func(t *testing.T) {
			polls := 0
			h := history{repo: "o/r", self: ownRunID, sleep: func(time.Duration) { polls++ }, get: answers(t, tc.runs, tc.down, &polls)}

			at := tc.at
			at.pushed = func(context.Context) ([]string, []change, error) {
				return append([]string{at.head}, tc.more...), []change{{file: cmp.Or(tc.edits, "docs/a.md")}}, nil
			}
			at.rev = func(rev string) (string, error) {
				switch {
				case rev == "merge^2":
					return testedCommit, nil
				case strings.HasSuffix(rev, "^2"):
					return "", errors.New("no such parent")
				case tc.files != "" && !strings.HasPrefix(rev, testedCommit):
					return tc.files, nil
				}

				return "tree", nil
			}

			got := h.answer(t.Context(), &at)
			if (len(got.outputs) > 0) != tc.want || !strings.Contains(got.why, tc.why) {
				t.Fatalf("leaves out %v because %q, want %v because %q", got.outputs, got.why, tc.want, tc.why)
			}

			if want := at.event == pullEvent && at.base == "master" && tc.files == ""; got.same != want {
				t.Errorf("same = %v, want %v", got.same, want)
			}
		})
	}
}

// TestFullJobs keeps fullJobs equal to the jobs of ci.yml: a new job that this
// file does not know could be missing from a run that counts as full.
func TestFullJobs(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}

	var want, got []string

	for _, m := range regexp.MustCompile(`(?m)^    name: (.+)$`).FindAllStringSubmatch(string(b), -1) {
		name, _, matrix := strings.Cut(m[1], " (${{")
		if !slices.Contains(notInFull(), name) {
			want = append(want, name+map[bool]string{true: " (*)"}[matrix])
		}
	}

	for _, name := range fullJobs() {
		base, _, legs := strings.Cut(name, " (")
		if legs && slices.Contains([]string{testJob, "Terraform", "Real-user image"}, base) || base == "Real-user" && name != realUserGate {
			name = base + " (*)"
		}

		got = append(got, name)
	}

	for _, name := range someOf() {
		got = append(got, name+" (*)")
	}

	if want, got = sorted(want), sorted(got); !slices.Equal(want, got) {
		t.Errorf("a full run has the jobs %q, ci.yml has %q", got, want)
	}

	if !strings.Contains(string(b), fmt.Sprintf(", %d]'", treeShards)) {
		t.Errorf("ci.yml does not race the whole tree in %d shards", treeShards)
	}

	if !strings.Contains(string(b), "name: "+releaseStep+"\n") {
		t.Errorf("ci.yml has no step %q", releaseStep)
	}
}

// TestLandingOfAPage: the push of a pull request that changed only a page runs the
// guards, and no Build.
func TestLandingOfAPage(t *testing.T) {
	p, ok := chooseByName([]change{{file: "docs/features.md", edited: true}})
	if !ok {
		t.Fatal("a page needs no graph")
	}

	got := map[string]string{}

	for line := range strings.Lines(strings.Join(p.landing(true), "\n")) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		got[k] = v
	}

	if got["root"] != "true" || got["binary"] != "false" || !slices.Contains(strings.Fields(got["tests"]), "./"+guards) {
		t.Errorf("root=%s, binary=%s and tests=%s, want the guards without Build", got["root"], got["binary"], got["tests"])
	}
}

// TestCached: a push saves the caches of development unless a run of it that
// started before this one, and not long ago, does so or did.
func TestCached(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	run := func(change func(r *fakeRun)) []fakeRun {
		r := knownRun(pushRunID, pushEvent, development, []ciJob{{Name: cacheLeg, Status: completed, Conclusion: success}})
		r.Created = now.Add(-time.Hour)
		change(&r)

		return []fakeRun{r}
	}
	own := knownRun(ownRunID, pushEvent, development, nil)
	own.Created = now

	leg := func(status, conclusion string) []fakeRun {
		return run(func(r *fakeRun) { r.jobs = []ciJob{{Name: cacheLeg, Status: status, Conclusion: conclusion}} })
	}

	for name, tc := range map[string]struct {
		runs []fakeRun
		down string
		lost bool // GitHub gives no time for this run
		want bool
	}{
		"saved":        {runs: run(func(*fakeRun) {}), want: true},
		"at-night":     {runs: run(func(r *fakeRun) { r.Event = nightEvent }), want: true},
		"red-run":      {runs: run(func(r *fakeRun) { r.Conclusion = "failure" }), want: true},
		"saving":       {runs: leg("in_progress", ""), want: true},
		"waiting":      {runs: leg("queued", ""), want: true},
		"left-out":     {runs: leg(completed, skipped)},
		"failed":       {runs: leg(completed, "failure")},
		"not-yet":      {runs: run(func(r *fakeRun) { r.jobs = nil })},
		"old":          {runs: run(func(r *fakeRun) { r.Created = now.Add(-cachesAge) })},
		"after-this":   {runs: run(func(r *fakeRun) { r.ID = ownRunID + 1 })},
		"itself":       {runs: run(func(r *fakeRun) { r.ID = ownRunID })},
		"other-branch": {runs: run(func(r *fakeRun) { r.Branch = "fix" })},
		"of-a-fork":    {runs: run(func(r *fakeRun) { r.Repo.Name = "x/r" })},
		"none":         {},
		"api-down":     {runs: run(func(*fakeRun) {}), down: "workflows"},
		"own-no-time":  {runs: run(func(*fakeRun) {}), lost: true},
		"own-run-down": {runs: run(func(*fakeRun) {}), down: "runs/99"},
		"jobs-down":    {runs: run(func(*fakeRun) {}), down: "jobs"},
	} {
		t.Run(name, func(t *testing.T) {
			own := own
			if tc.lost {
				own.Created = time.Time{}
			}

			polls := 0
			h := history{repo: "o/r", self: ownRunID, get: answers(t, append(tc.runs, own), tc.down, &polls)}

			got := h.cached(t.Context())
			if got != tc.want {
				t.Fatalf("cached = %v, want %v", got, tc.want)
			}

			p := plan{Code: true, Tests: []string{guards}, Proven: "The merge queue"}
			out := strings.Join(p.landing(got), "\n")

			for _, job := range []string{"lint", "image_build", "contrib_server", "contrib_terraform"} {
				if last := out[strings.LastIndex(out, job+"="):]; strings.HasPrefix(last, job+"=true") == tc.want {
					t.Errorf("cached: %v, and the outputs end with %q", got, last)
				}
			}

			if strings.Contains(out, "caches=false") != tc.want {
				t.Errorf("cached: %v, and the outputs are %q", got, out)
			}
		})
	}
}
