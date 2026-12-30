package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

const (
	// maxMerges is how many merges a report looks at, the newest first: about
	// those of a busy day.
	maxMerges = 45
	// maxGreen is how many green runs of an event it looks at for a full one.
	maxGreen = 50
)

// The jobs whose logs name packages, and one a small change may leave out.
const (
	testJob   = "Test"
	raceJob   = "Race"
	compatJob = "Compat matrix"
	// compileJob compiles the contrib modules without their tests.
	compileJob = "Contrib compile"
	lintJob    = "Lint"

	releaseJob   = "Release builds"
	realUserJob  = "Real-user"
	imageLegJob  = "Real-user image"
	terraformJob = "Terraform"
	contribJob   = "Contrib"
)

// buildJob is the job whose binary the real-user and Terraform legs run.
const buildJob = "Build"

// jobsPage is the page size of the job list.
const jobsPage = 100

var (
	errAPI  = errors.New("gh api failed")
	errRepo = errors.New("GITHUB_REPOSITORY is not set")
)

// job is a job of a run, as the GitHub API gives it.
type job struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion"`
}

// red is a job that failed, with the packages its log names.
type red struct {
	name     string
	packages []string
}

// merge is a commit of development and what its pull request had to run.
type merge struct {
	commit, subject string
	plan            plan
}

// api returns the answer of a GitHub API path.
type api func(ctx context.Context, path string) ([]byte, error)

// reportMissed names, for a red full run of development, the merged pull
// requests whose selection had left out what is red.
func reportMissed(ctx context.Context, out io.Writer, root, run string) error {
	repo := os.Getenv("GITHUB_REPOSITORY")
	if repo == "" {
		return errRepo
	}

	get := ghAPI("repos/" + repo + "/actions/")

	reds, err := redJobs(ctx, get, run)
	if err != nil {
		return err
	}

	merges, note, err := mergesSinceGreen(ctx, get, root)
	if err != nil {
		return err
	}

	text := missedText(reds, merges) + note
	fmt.Fprintln(out, text)

	return appendTo(os.Getenv("GITHUB_STEP_SUMMARY"), "### What the pull requests had left out\n\n"+text+"\n")
}

func ghAPI(prefix string) api {
	return func(ctx context.Context, path string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "gh", "api", prefix+path) //nolint:gosec // a fixed API path

		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", errAPI, path, err)
		}

		return out, nil
	}
}

// redJobs lists the failed jobs of a run. The gates only repeat them.
func redJobs(ctx context.Context, get api, run string) ([]red, error) {
	var out []red

	for page := 1; ; page++ {
		b, err := get(ctx, fmt.Sprintf("runs/%s/jobs?per_page=%d&page=%d", run, jobsPage, page))
		if err != nil {
			return nil, err
		}

		var list struct {
			Jobs []job `json:"jobs"`
		}

		if err := json.Unmarshal(b, &list); err != nil {
			return nil, err
		}

		for _, j := range list.Jobs {
			if !failed(j) {
				continue
			}

			r := red{name: j.Name}

			if namesPackages(j.Name) {
				// Without a log the report says that it can't tell.
				if log, err := get(ctx, fmt.Sprintf("jobs/%d/logs", j.ID)); err == nil {
					r.packages = failedPackages(string(log))
				}
			}

			out = append(out, r)
		}

		if len(list.Jobs) < jobsPage {
			return out, nil
		}
	}
}

// namesPackages reports a shard of go test, whose log names what failed.
func namesPackages(name string) bool {
	return strings.HasPrefix(name, testJob+" (") || strings.HasPrefix(name, raceJob+" (")
}

func failed(j job) bool {
	switch j.Name {
	case testJob, "Real-user (Docker)", "Contrib (terraform)":
		return false
	}

	switch j.Conclusion {
	case "failure", "timed_out", "cancelled": //nolint:misspell // the word of the GitHub API
		return true
	}

	return false
}

// failLine is the line go test ends a failed package with. The contrib modules
// people install have no v2 in their path.
var failLine = regexp.MustCompile(`(?m)\bFAIL\s+github\.com/stackshy/cloudemu(?:/v2)?(/\S*)?\s`)

func failedPackages(log string) []string {
	var out []string

	for _, m := range failLine.FindAllStringSubmatch(log, -1) {
		if dir := strings.TrimPrefix(m[1], "/"); dir != "" {
			out = append(out, dir)
		} else {
			out = append(out, ".")
		}
	}

	return sorted(out)
}

// mergesSinceGreen are the commits of HEAD since the last green run that left
// nothing out, each with the plan of its pull request, and a note when it does
// not list them all.
func mergesSinceGreen(ctx context.Context, get api, root string) ([]merge, string, error) {
	green, err := lastFull(ctx, get)
	if err != nil {
		return nil, "", err
	}

	span, note := "HEAD~1..HEAD", "\nNo earlier green run of development was found: only the last merge was looked at.\n"

	if green != "" {
		if _, err = git(ctx, root, "merge-base", "--is-ancestor", green, "HEAD"); err == nil {
			span, note = green+"..HEAD", ""
		}
	}

	log, err := git(ctx, root, "log", "--first-parent", "--format=%H %s", span)
	if err != nil {
		return nil, "", err
	}

	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) > maxMerges {
		note = fmt.Sprintf("\nOnly the last %d of %d merges since the last green run were looked at.\n", maxMerges, len(lines))
		lines = lines[:maxMerges]
	}

	var out []merge

	for _, line := range lines {
		commit, subject, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}

		p, err := planOf(ctx, root, commit)
		if err != nil {
			return nil, "", err
		}

		out = append(out, merge{commit: commit, subject: subject, plan: p})
	}

	return out, note, nil
}

// lastFull is the commit of the newest green run of development that left nothing
// out, "" for none. The run after a small change is green without its other tests.
func lastFull(ctx context.Context, get api) (string, error) {
	h := history{get: get}

	var green []ciRun

	for _, event := range []string{pushEvent, nightEvent} {
		var list struct {
			Runs []ciRun `json:"workflow_runs"`
		}

		path := fmt.Sprintf("workflows/ci.yml/runs?branch=%s&event=%s&status=%s&per_page=%d", development, event, success, maxGreen)
		if err := h.read(ctx, path, &list); err != nil {
			return "", err
		}

		green = append(green, list.Runs...)
	}

	slices.SortFunc(green, func(a, b ciRun) int { return cmp.Compare(b.Number, a.Number) })

	for i := range green {
		jobs, err := h.jobs(ctx, green[i].ID)
		if err != nil {
			return "", err
		}

		if notFull(jobs) == "" {
			return green[i].SHA, nil
		}
	}

	return "", nil
}

// planOf is the plan of the pull request that commit merged.
func planOf(ctx context.Context, root, commit string) (plan, error) {
	dir, remove, err := checkout(ctx, root, commit)
	if err != nil {
		return plan{}, err
	}
	defer remove()

	p, _, err := planFor(ctx, dir, commit+"~1", commit, nil)

	return p, err
}

// missedText lists the merges that had left out something red.
func missedText(reds []red, merges []merge) string {
	var (
		b     strings.Builder
		known []red
	)

	for _, r := range reds {
		if namesPackages(r.name) && len(r.packages) == 0 {
			fmt.Fprintf(&b, "- %s: its log names no failed package, so it can't be told which merge had left it out\n", r.name)
		} else {
			known = append(known, r)
		}
	}

	found := map[string]bool{}

	for i := range merges {
		m := &merges[i]

		if left := m.plan.allLeftOut(known); len(left) > 0 {
			fmt.Fprintf(&b, "- %.9s %s had left out: %s\n", m.commit, m.subject, strings.Join(left, ", "))

			for _, what := range left {
				found[what] = true
			}
		}
	}

	var rest []string
	for _, r := range known {
		rest = append(rest, r.parts()...)
	}

	rest = slices.DeleteFunc(sorted(rest), func(what string) bool { return found[what] })
	if len(rest) > 0 {
		fmt.Fprintf(&b, "- Red, and left out by no merge since the last green run: %s\n", strings.Join(rest, ", "))
	}

	return b.String()
}

func sorted(l []string) []string {
	slices.Sort(l)

	return slices.Compact(l)
}

// allLeftOut returns what the pull request of the plan did not run of reds.
func (p *plan) allLeftOut(reds []red) []string {
	left := make([]string, 0, len(reds))
	for _, r := range reds {
		left = append(left, p.leftOut(r)...)
	}

	return sorted(left)
}

// parts names what is red: the packages, or the job when its log names none.
func (r *red) parts() []string {
	if len(r.packages) == 0 {
		return []string{r.name}
	}

	kind, _, _ := strings.Cut(r.name, " ")

	out := make([]string, 0, len(r.packages))
	for _, p := range r.packages {
		out = append(out, kind+" "+p)
	}

	return out
}

// leftOut returns the parts of a red job the pull request of the plan did not
// run. A job every code change runs is never left out.
func (p *plan) leftOut(r red) []string {
	if p.Text {
		if name, _, _ := strings.Cut(r.name, " ("); slices.Contains(p.textLeavesOut(), name) {
			return r.parts()
		}
	}

	kind, rest, _ := strings.Cut(r.name, " (")
	name := strings.TrimSuffix(rest, ")")

	if kind == testJob || kind == raceJob {
		switch {
		case p.Why != "":
			return nil
		case p.Code:
			return p.packagesLeftOut(kind, r)
		}
	}

	if !p.leavesOutLeg(kind, name) {
		return nil
	}

	return r.parts()
}

// leavesOutLeg reports whether the pull request of the plan ran the leg of a job
// not at all, or not with all its rows.
func (p *plan) leavesOutLeg(kind, name string) bool {
	out := !p.Code

	switch kind {
	case releaseJob:
		out = !p.Release
	case compatJob:
		out = !p.Compat
	case compileJob:
		out = !p.Compile
	case contribJob:
		out = !slices.Contains(p.Contrib, name)
	case terraformJob:
		out = !slices.Contains(p.Terraform, name) || p.SkipFixtures != ""
	case realUserJob:
		out = !slices.Contains(p.Legs, name) || p.SkipRows != ""
	case imageLegJob:
		out = !slices.Contains(p.ImageLegs, name)
	}

	return out
}

// packagesLeftOut are the red packages a code change did not test. Race also ran
// its fixed lists when the change was one of raceCore.
func (p *plan) packagesLeftOut(kind string, r red) []string {
	var out []string

	for i, what := range r.parts() {
		dir := r.packages[i]
		ran := slices.Contains(p.Tests, dir)

		if kind == raceJob {
			ran = p.Subset || slices.Contains(p.Raced, dir)
		}

		if !ran {
			out = append(out, what)
		}
	}

	return out
}
