package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A run that is still open gets a few minutes: the queue lands a commit when its
// required checks are green, a moment before the run itself ends.
const (
	testedPoll = 30 * time.Second
	testedEnds = 5 * time.Minute
	testedCall = 30 * time.Second

	// cachesAge is how long the caches of development serve before a push that has
	// nothing else to do saves them again. A queue lands a commit every few
	// minutes, and only the last of them has a cache anybody restores.
	cachesAge = 2 * time.Hour
)

// The names in ci.yml that this file looks for. releaseStep runs only on a pull
// request to master whose merge has exactly the files of its head.
const (
	changesJob  = "Detect changes"
	releaseStep = "a release that tests the files of its head"
	queueBranch = "gh-readonly-queue/development/"
	development = "development"

	realUserGate  = "Real-user (Docker)"
	terraformGate = "Contrib (terraform)"

	// cacheLeg runs in each run that saves the caches of development.
	cacheLeg = "Go cache (gobuild)"

	noQueueRun = "no run of the merge queue on this commit"
)

const (
	pushEvent  = "push"
	pullEvent  = "pull_request"
	queueEvent = "merge_group"
	nightEvent = "schedule"
	completed  = "completed"
	success    = "success"
	skipped    = "skipped"

	// treeShards is how many Race shards the whole tree takes in ci.yml.
	treeShards = 10
)

// fullJobs are the jobs of a run that left nothing out. It also has shards of Race
// and platforms of Release builds (someOf), whose number is that of ci.yml.
// TestFullJobs keeps them equal to the jobs of ci.yml.
func fullJobs() []string {
	out := []string{
		changesJob, buildJob, "Docker image", "Engines image", "Checks", compatJob, compileJob, "Format", "Lint",
		"Contrib (dockerengine)", "Contrib (realengine)", "Contrib (server)", "Contrib (testcontainers)",
	}

	for _, leg := range realUserLegs() {
		out = append(out, "Real-user ("+leg+")", "Real-user image ("+leg+")")
	}

	for _, leg := range terraformLegs() {
		out = append(out, "Terraform ("+leg+")")
	}

	for i := range maxShards {
		out = append(out, fmt.Sprintf("%s (%d/%d)", testJob, i+1, maxShards))
	}

	return append(out, releaseGates()...)
}

// someOf are the matrix jobs a full run has some of.
func someOf() []string { return []string{raceJob, "Release builds"} }

func releaseGates() []string { return []string{testJob, realUserGate, terraformGate} }

// notInFull are the jobs a full run may skip: they save caches, repeat rows at
// night or explain a red run.
func notInFull() []string {
	return []string{"Go cache", "Real-user nightly", "Missed by the selection"}
}

// ciRun is a run of ci.yml.
type ciRun struct {
	ID         int64     `json:"id"`
	Number     int64     `json:"run_number"`
	SHA        string    `json:"head_sha"`
	Branch     string    `json:"head_branch"`
	Event      string    `json:"event"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	Created    time.Time `json:"created_at"`
	Repo       *struct {
		Name string `json:"full_name"`
	} `json:"head_repository"`
}

type ciJob struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Steps      []struct {
		Name       string `json:"name"`
		Conclusion string `json:"conclusion"`
	} `json:"steps"`
}

// history asks GitHub what already ran on a commit of this repository. Whatever
// is not a clear yes is a no, and then everything runs.
type history struct {
	get    api // paths below repos/<owner>/<name>/actions/
	repo   string
	self   int64 // the run that asks
	sleep  func(time.Duration)
	waited time.Duration
}

var (
	errOtherFiles = errors.New("the files are not those of its head")
	errNoGreen    = errors.New("no green run")
	errStillRuns  = fmt.Errorf("it did not end in %s", testedEnds)
)

// place is where this run stands.
type place struct {
	event, ref, base string
	head             string // the head of the pull request, the commit of a push
	subject          string // the first line of the message of a pushed commit
	root             string // the checkout
	// pushed returns the commits of a push, the newest first, and what they change.
	pushed func(ctx context.Context) ([]string, []change, error)
	// plan is planFor on the pushed commit.
	plan func(ctx context.Context, base, head string, since *sincePull) (plan, error)
	rev  func(rev string) (string, error) // git rev-parse
}

// reuse is the answer: outputs that leave jobs out, none to run everything.
type reuse struct {
	outputs []string
	same    bool // a release whose merge has the files of its head
	why     string
}

// newHistory asks GitHub about the repository of this run.
func newHistory() (*history, error) {
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" {
		return nil, errRepo
	}

	get := ghAPI("repos/" + repo + "/actions/")
	// Without its own number the run finds itself unfinished, and everything runs.
	self, _ := strconv.ParseInt(os.Getenv("GITHUB_RUN_ID"), 10, 64)

	return &history{repo: repo, self: self, sleep: time.Sleep, get: func(ctx context.Context, path string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, testedCall)
		defer cancel()

		return get(ctx, path)
	}}, nil
}

// reportTested answers what a push, a release or the full run of the afternoon
// need not repeat, because a run was green on the same files.
func reportTested(ctx context.Context, out io.Writer, head, before string) error {
	h, err := newHistory()
	if err != nil {
		return err
	}

	// Without a subject the push names no pull request, and everything runs.
	subject, _ := git(ctx, ".", "log", "-1", "--format=%s", head)

	root, err := git(ctx, ".", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}

	root = strings.TrimSpace(root)

	r := h.answer(ctx, &place{
		event: os.Getenv("GITHUB_EVENT_NAME"), ref: os.Getenv("GITHUB_REF"), base: os.Getenv("GITHUB_BASE_REF"), head: head,
		subject: strings.TrimSpace(subject), root: root,
		pushed: func(ctx context.Context) ([]string, []change, error) {
			return pushedCommits(ctx, root, before, head)
		},
		plan: func(ctx context.Context, base, head string, since *sincePull) (plan, error) {
			p, _, err := planFor(ctx, root, base, head, since)

			return p, err
		},
		rev: func(rev string) (string, error) {
			out, err := git(ctx, ".", "rev-parse", "--verify", "--quiet", rev)

			return strings.TrimSpace(out), err
		},
	})

	text := "Everything runs here: " + r.why + "."
	if len(r.outputs) > 0 {
		text = "Left out here what is already proven: " + r.why + "."
	}

	fmt.Fprintln(out, text)

	if err := appendTo(os.Getenv("GITHUB_STEP_SUMMARY"), "### Already tested\n\n"+text+"\n"); err != nil {
		return err
	}

	lines := append([]string{fmt.Sprintf("same=%t", r.same)}, r.outputs...)

	return appendTo(os.Getenv("GITHUB_OUTPUT"), strings.Join(lines, "\n")+"\n")
}

// leaveOut is the outputs that skip every job that skips on one, but those of on.
func leaveOut(on ...string) []string {
	names := []string{"root", "race", "program", "binary", "release", "compat", "contrib_compile", "realuser", "image", "image_build", "lint"}
	out := make([]string, 0, len(names)+len(contribModules()))

	add := func(n string) { out = append(out, fmt.Sprintf("%s=%t", n, slices.Contains(on, n))) }

	for _, n := range names {
		add(n)
	}

	for _, m := range contribModules() {
		add("contrib_" + m)
	}

	return out
}

func (h *history) answer(ctx context.Context, p *place) reuse {
	switch {
	case p.event == pushEvent && p.ref == "refs/heads/"+development:
		return h.landed(ctx, p)
	case p.event == nightEvent && p.ref == "refs/heads/"+development:
		return h.repeated(ctx, p.head)
	case p.event == pullEvent && p.base == "master":
		return h.release(ctx, p)
	case p.event == pushEvent && p.ref == "refs/heads/master":
		return h.released(ctx, p)
	}

	return reuse{why: "this is no push and no release"}
}

// pushedCommits returns the commits a push added to a branch, the newest first,
// and the files they change.
func pushedCommits(ctx context.Context, root, before, head string) ([]string, []change, error) {
	if _, err := git(ctx, root, "merge-base", "--is-ancestor", before, head); err != nil {
		return nil, nil, err
	}

	list, err := git(ctx, root, "rev-list", "--first-parent", before+".."+head)
	if err != nil {
		return nil, nil, err
	}

	changes, err := changed(ctx, root, before, head)

	return strings.Fields(list), changes, err
}

// landed is a push to development. After a green run of the queue on each of its
// commits only the guards run and, unless a run did it a short time ago, the jobs
// that save a cache of development: Go cache, Lint, the image builds, one Terraform
// leg and the module with the embedded Postgres.
// After a merge by hand the green run of the pull request counts as it does in the
// queue. The rest is left to the full run. A change of what decides here, or of
// anything else that can change any job, was judged by itself, so everything runs.
func (h *history) landed(ctx context.Context, p *place) reuse {
	commits, changes, err := p.pushed(ctx)
	if err != nil || len(commits) == 0 {
		return reuse{why: fmt.Sprintf("the commits of the push are not known: %v", err)}
	}

	if i := slices.IndexFunc(changes, func(c change) bool { return everything(c.file) }); i >= 0 {
		return reuse{why: changes[i].file + " can change any job, so the run that tested it is no proof"}
	}

	queued := 0

	for _, commit := range commits {
		runs, err := h.runs(ctx, commit, queueEvent)
		if err != nil {
			return reuse{why: fmt.Sprintf("the API does not answer: %v", err)}
		}

		if len(runs) == 0 {
			continue
		}

		if _, no := h.gated(ctx, runs[0]); no != "" {
			return reuse{why: fmt.Sprintf("run %d: %s", runs[0], no)}
		}

		queued++
	}

	switch {
	case queued == len(commits):
		done := plan{Code: true, Tests: []string{guards}, SkipTests: provingTests, Proven: "The merge queue"}

		return reuse{outputs: done.landing(h.cached(ctx)), why: "the merge queue tested this commit"}
	case len(commits) > 1:
		return reuse{why: fmt.Sprintf("%s for each of the %d", noQueueRun, len(commits))}
	}

	return h.byHand(ctx, p)
}

// byHand is the push of a pull request that was merged without the queue.
func (h *history) byHand(ctx context.Context, p *place) reuse {
	m := mergedAs.FindStringSubmatch(p.subject)
	if m == nil {
		return reuse{why: noQueueRun + ", and it names no pull request"}
	}

	base := p.head + "~1"

	since, err := h.since(ctx, p.root, m[1], base, p.head)
	if err != nil {
		return reuse{why: fmt.Sprintf("%s, and pull request %s does not count: %v", noQueueRun, m[1], err)}
	}

	left, err := p.plan(ctx, base, p.head, since)
	if err != nil || left.Why != "" {
		return reuse{why: fmt.Sprintf("what the change can break is not known: %s%v", left.Why, err)}
	}

	return reuse{outputs: left.landing(h.cached(ctx)), why: since.run + " tested its head"}
}

// cached reports whether a run of development before this one saves the caches or
// did so in the last cachesAge. In doubt they are saved again.
func (h *history) cached(ctx context.Context) bool {
	var own ciRun
	if err := h.read(ctx, fmt.Sprintf("runs/%d", h.self), &own); err != nil || own.Created.IsZero() {
		return false
	}

	return slices.ContainsFunc([]string{pushEvent, nightEvent}, func(event string) bool {
		var list struct {
			Runs []ciRun `json:"workflow_runs"`
		}

		if err := h.read(ctx, "workflows/ci.yml/runs?branch="+development+"&event="+event+"&per_page=30", &list); err != nil {
			return false
		}

		return slices.ContainsFunc(list.Runs, func(r ciRun) bool { return r.Event == event && h.savesCaches(ctx, &r, own.Created) })
	})
}

// savesCaches reports whether r fills the caches for a run created at the time. The
// id of a run grows, so of two pushes at the same time the first one does.
func (h *history) savesCaches(ctx context.Context, r *ciRun, at time.Time) bool {
	if !r.ours(h.repo) || r.ID >= h.self || at.Sub(r.Created) >= cachesAge {
		return false
	}

	jobs, err := h.jobs(ctx, r.ID)

	return err == nil && slices.ContainsFunc(jobs, func(j ciJob) bool {
		return j.Name == cacheLeg && (j.Status != completed || j.Conclusion == success)
	})
}

// landing is the outputs of a push that runs the plan and, unless they are cached,
// the jobs that save a cache of development. The guards run on each one, a page
// alone included. A later line counts over one before it.
func (p *plan) landing(cached bool) []string {
	// Build only makes the binary of the legs and compiles what has to run again.
	build := len(p.Legs) > 0 || len(p.ImageLegs) > 0 || len(p.Terraform) > 0 || p.Code && len(p.Tests) > 1

	out := []string{strings.TrimSpace(p.outputs()), "root=true"}

	if cached {
		out = append(out, "caches=false", fmt.Sprintf("lint=%t", p.lint()), fmt.Sprintf("image_build=%t", len(p.ImageLegs) > 0))
	} else {
		legs := p.Terraform
		if !slices.Contains(legs, gcp) {
			legs = append(slices.Clone(legs), gcp)
		}

		out = append(out, "lint=true", "image_build=true", "contrib_server=true", "contrib_terraform=true",
			"terraform_legs="+asJSON(legs), "skip_fixtures=")
	}

	return append(out, fmt.Sprintf("binary=%t", build))
}

// gated returns the jobs of a green run whose gates ran, or why it is not one.
func (h *history) gated(ctx context.Context, id int64) (jobs []ciJob, no string) {
	jobs, no = h.green(ctx, id)
	for _, gate := range releaseGates() {
		if no == "" && !passed(jobs, gate) {
			no = gate + " did not run"
		}
	}

	return jobs, no
}

// repeated is the full run of the afternoon on development: it has nothing to do when
// nothing landed since a run that left nothing out.
func (h *history) repeated(ctx context.Context, commit string) reuse {
	if ok, why := h.full(ctx, commit, queueEvent, pushEvent, nightEvent); !ok {
		return reuse{why: why}
	}

	return reuse{outputs: leaveOut(), why: "a run of this commit left nothing out and was green"}
}

// release is a pull request to master: the race detector over the whole tree is
// the one thing no run before it did.
func (h *history) release(ctx context.Context, p *place) reuse {
	if err := sameTree(p, "HEAD", p.head); err != nil {
		return reuse{why: err.Error()}
	}

	if ok, why := h.full(ctx, p.head, queueEvent, pushEvent, nightEvent); !ok {
		return reuse{same: true, why: why}
	}

	return reuse{same: true, outputs: leaveOut("race", "lint"), why: "a run of its head left nothing out and was green"}
}

// released is the merge of a release into master.
func (h *history) released(ctx context.Context, p *place) reuse {
	commit, err := p.rev(p.head + "^2")
	if err != nil {
		return reuse{why: "the commit is no merge of a pull request"}
	}

	if err := sameTree(p, p.head, commit); err != nil {
		return reuse{why: err.Error()}
	}

	if ok, why := h.full(ctx, commit, queueEvent, pushEvent, nightEvent); !ok {
		return reuse{why: why}
	}

	if ok, why := h.raced(ctx, commit); !ok {
		return reuse{why: why}
	}

	return reuse{outputs: leaveOut("lint"), why: "its head ran everything, and its pull request the whole tree with -race"}
}

// sameTree is an error unless both commits hold the same files.
func sameTree(p *place, a, b string) error {
	ta, err := p.rev(a + "^{tree}")
	if err != nil {
		return err
	}

	tb, err := p.rev(b + "^{tree}")
	if err != nil {
		return err
	}

	if ta == "" || ta != tb {
		return errOtherFiles
	}

	return nil
}

// full reports whether a run of one of the events left nothing out on the commit
// and was green. The newest run of each event counts, and one before it only if
// all after it were green and had left something out.
func (h *history) full(ctx context.Context, commit string, events ...string) (ok bool, why string) {
	why = noQueueRun

	for _, event := range events {
		runs, err := h.runs(ctx, commit, event)
		if err != nil {
			return false, fmt.Sprintf("the API does not answer: %v", err)
		}

		for _, id := range runs {
			jobs, no := h.green(ctx, id)
			if no != "" {
				why = fmt.Sprintf("run %d: %s", id, no)

				break
			}

			if no = notFull(jobs); no == "" {
				return true, ""
			}

			why = fmt.Sprintf("run %d: %s", id, no)
		}
	}

	return false, why
}

// raced reports whether the pull request of a release raced the whole tree on
// exactly the files of its head.
func (h *history) raced(ctx context.Context, commit string) (ok bool, why string) {
	runs, err := h.runs(ctx, commit, pullEvent)
	if err != nil {
		return false, fmt.Sprintf("the API does not answer: %v", err)
	}

	if len(runs) == 0 {
		return false, "no run of the pull request of the release"
	}

	id := runs[0]

	jobs, no := h.green(ctx, id)
	if no != "" {
		return false, fmt.Sprintf("run %d: %s", id, no)
	}

	want := releaseGates()
	for i := range treeShards {
		want = append(want, fmt.Sprintf("%s (%d/%d)", raceJob, i+1, treeShards))
	}

	for _, name := range want {
		if !passed(jobs, name) {
			return false, fmt.Sprintf("run %d: %s did not pass", id, name)
		}
	}

	if !slices.ContainsFunc(jobs, func(j ciJob) bool { return j.Name == changesJob && j.testsTheHead() }) {
		return false, fmt.Sprintf("run %d is no release, or tested other files than those of its head", id)
	}

	return true, ""
}

// runs returns the runs of ci.yml for the commit and the event, the newest first.
// A run of a fork or of another branch does not count, nor the one that asks.
func (h *history) runs(ctx context.Context, commit, event string) ([]int64, error) {
	return h.find(ctx, commit, event, func(r *ciRun) bool { return r.ours(h.repo) })
}

// pullRuns returns the runs of the pull request with the head commit, the newest
// first. That one may come from a fork: it ran the ci.yml of the pull request, and
// a change of that file runs everything it can again.
func (h *history) pullRuns(ctx context.Context, commit string) ([]int64, error) {
	return h.find(ctx, commit, pullEvent, func(*ciRun) bool { return true })
}

func (h *history) find(ctx context.Context, commit, event string, counts func(*ciRun) bool) ([]int64, error) {
	var list struct {
		Runs []ciRun `json:"workflow_runs"`
	}

	if err := h.read(ctx, "workflows/ci.yml/runs?per_page=100&event="+event+"&head_sha="+commit, &list); err != nil {
		return nil, err
	}

	var found []ciRun

	for i := range list.Runs {
		if r := &list.Runs[i]; r.SHA == commit && r.Event == event && counts(r) && r.ID != h.self {
			found = append(found, *r)
		}
	}

	slices.SortFunc(found, func(a, b ciRun) int { return cmp.Compare(b.Number, a.Number) })

	out := make([]int64, 0, len(found))
	for _, r := range found {
		out = append(out, r.ID)
	}

	return out, nil
}

// green returns the jobs of a run that ended green, or why it is not one.
func (h *history) green(ctx context.Context, id int64) (jobs []ciJob, no string) {
	conclusion, err := h.ended(ctx, id)
	if err != nil {
		return nil, err.Error()
	}

	if conclusion != success {
		return nil, "it ended with " + conclusion
	}

	jobs, err = h.jobs(ctx, id)
	if err != nil {
		return nil, fmt.Sprintf("the API does not answer: %v", err)
	}

	for i := range jobs {
		if j := &jobs[i]; j.Status != completed || j.Conclusion != success && j.Conclusion != skipped {
			return nil, fmt.Sprintf("%s ended with %q", j.Name, j.Conclusion)
		}
	}

	return jobs, ""
}

// ended waits for the end of a run and returns its conclusion.
func (h *history) ended(ctx context.Context, id int64) (string, error) {
	for {
		var r ciRun
		if err := h.read(ctx, fmt.Sprintf("runs/%d", id), &r); err != nil {
			return "", fmt.Errorf("the API does not answer: %w", err)
		}

		if r.Status == completed {
			return r.Conclusion, nil
		}

		if h.waited >= testedEnds {
			return "", errStillRuns
		}

		h.sleep(testedPoll)
		h.waited += testedPoll
	}
}

// ours reports a run of development, or of its merge queue, in the repository.
func (r *ciRun) ours(repo string) bool {
	branch := r.Branch == development
	if r.Event == queueEvent {
		branch = strings.HasPrefix(r.Branch, queueBranch)
	}

	return branch && r.Repo != nil && r.Repo.Name == repo
}

func (h *history) jobs(ctx context.Context, id int64) ([]ciJob, error) {
	var out []ciJob

	for page := 1; ; page++ {
		var list struct {
			Jobs []ciJob `json:"jobs"`
		}

		if err := h.read(ctx, fmt.Sprintf("runs/%d/jobs?per_page=%d&page=%d", id, jobsPage, page), &list); err != nil {
			return nil, err
		}

		out = append(out, list.Jobs...)

		if len(list.Jobs) < jobsPage {
			return out, nil
		}
	}
}

// notFull says what a green run left out, "" for nothing.
func notFull(jobs []ciJob) string {
	for i := range jobs {
		base, _, _ := strings.Cut(jobs[i].Name, " (")
		if jobs[i].Conclusion == skipped && !slices.Contains(notInFull(), base) {
			return jobs[i].Name + " was left out"
		}
	}

	for _, name := range fullJobs() {
		if !passed(jobs, name) {
			return name + " did not run"
		}
	}

	for _, name := range someOf() {
		if !slices.ContainsFunc(jobs, func(j ciJob) bool { return strings.HasPrefix(j.Name, name+" (") && j.Conclusion == success }) {
			return name + " did not run"
		}
	}

	return ""
}

func passed(jobs []ciJob, name string) bool {
	return slices.ContainsFunc(jobs, func(j ciJob) bool { return j.Name == name && j.Conclusion == success })
}

func (j *ciJob) testsTheHead() bool {
	for _, st := range j.Steps {
		if st.Name == releaseStep {
			return st.Conclusion == success
		}
	}

	return false
}

func (h *history) read(ctx context.Context, path string, v any) error {
	b, err := h.get(ctx, path)
	if err != nil {
		return err
	}

	return json.Unmarshal(b, v)
}
