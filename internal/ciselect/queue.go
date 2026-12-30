package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// ontoStep is the step of a pull request run that names the commit of
// development it tested the change on.
const ontoStep = "tested onto "

var (
	errNoPull  = errors.New("the commit names no pull request")
	errChanged = errors.New("the commit is not its head merged onto the commit before")
	errNoOnto  = errors.New("its run does not name the commit it tested the change on")

	queuedAs  = regexp.MustCompile(`^refs/heads/` + queueBranch + `pr-(\d+)-`)
	mergedAs  = regexp.MustCompile(`\(#(\d+)\)$`)
	commitish = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// sincePull is the green run of the pull request, and what landed on development
// between that run and this one.
type sincePull struct {
	run    string
	landed []change
}

// queuedPull finds the green run of the pull request that head, a commit of the
// merge queue, merges onto base. In doubt it is nil, and the queue runs what the
// pull request did.
func queuedPull(ctx context.Context, out io.Writer, root, base, head string) *sincePull {
	since, err := func() (*sincePull, error) {
		m := queuedAs.FindStringSubmatch(os.Getenv("GITHUB_REF"))
		if m == nil {
			return nil, errNoPull
		}

		h, err := newHistory()
		if err != nil {
			return nil, err
		}

		return h.since(ctx, root, m[1], base, head)
	}()
	if err != nil {
		fmt.Fprintf(out, "The queue runs again all that the pull request did: %v.\n\n", err)
	}

	return since
}

// since is the green run of a pull request and what landed after it.
func (h *history) since(ctx context.Context, root, number, base, head string) (*sincePull, error) {
	run, jobs, err := h.pulled(ctx, root, number, base, head)
	if err != nil {
		return nil, err
	}

	onto := testedOnto(jobs)
	if onto == "" {
		return nil, errNoOnto
	}

	if _, err = git(ctx, root, "merge-base", "--is-ancestor", onto, base); err != nil {
		return nil, err
	}

	landed, err := changed(ctx, root, onto, base)
	if err != nil {
		return nil, err
	}

	return &sincePull{run: fmt.Sprintf("Run %d of the pull request", run), landed: landed}, nil
}

// pulled returns the newest run of the pull request when it was green on the
// head that commit merges onto base: the files of commit are those of that merge.
func (h *history) pulled(ctx context.Context, root, number, base, commit string) (int64, []ciJob, error) {
	if _, err := git(ctx, root, "fetch", "--quiet", "--no-tags", "origin", "refs/pull/"+number+"/head"); err != nil {
		return 0, nil, err
	}

	rev := func(name string) (string, error) {
		id, err := git(ctx, root, "rev-parse", "--verify", "--quiet", name)

		return strings.TrimSpace(id), err
	}

	head, err := rev("FETCH_HEAD")
	if err != nil {
		return 0, nil, err
	}

	files, err := rev(commit + "^{tree}")
	if err != nil {
		return 0, nil, err
	}

	merged, err := git(ctx, root, "merge-tree", "--write-tree", base, head)
	if err != nil || strings.TrimSpace(merged) != files {
		return 0, nil, errors.Join(errChanged, err)
	}

	runs, err := h.pullRuns(ctx, head)
	if err != nil {
		return 0, nil, err
	}

	if len(runs) == 0 {
		return 0, nil, fmt.Errorf("%w: no run of pull request %s on %.9s", errNoGreen, number, head)
	}

	jobs, no := h.gated(ctx, runs[0])
	if no != "" {
		return 0, nil, fmt.Errorf("%w: run %d: %s", errNoGreen, runs[0], no)
	}

	return runs[0], jobs, nil
}

// testedOnto is the commit of development a run of a pull request names, "" when
// it names none.
func testedOnto(jobs []ciJob) string {
	for _, j := range jobs {
		if j.Name != changesJob {
			continue
		}

		for _, st := range j.Steps {
			if id, ok := strings.CutPrefix(st.Name, ontoStep); ok && st.Conclusion == success && commitish.MatchString(id) {
				return id
			}
		}
	}

	return ""
}

// prove leaves out what the run of the pull request did and nothing that landed
// after it can break. landed is the plan of that. A change that can break anything
// keeps its whole plan, whichever of the two it is.
func (p *plan) prove(since *sincePull, landed *plan) {
	if p.Why != "" || landed.Why != "" {
		return
	}

	p.Proven = since.run

	if len(since.landed) == 0 {
		landed = &plan{}
	}

	hit := func(list, by []string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return !slices.Contains(by, s) })
	}

	p.Tests = hit(p.Tests, append([]string{guards}, landed.Tests...))
	p.Legs = hit(p.Legs, landed.Legs)
	p.Raced = hit(p.Raced, landed.Tests)
	p.Subset = p.Subset && landed.Code
	p.Relint = slices.ContainsFunc(since.landed, func(c change) bool { return strings.HasSuffix(c.file, ".go") })

	// What landed in the root module can break any contrib module.
	if !landed.Code {
		p.Contrib, p.Terraform, p.ImageLegs, p.Compat, p.Release, p.Compile = nil, nil, nil, false, false, false
	}

	p.Race = p.Subset || len(p.Raced) > 0 || len(p.Contrib) > 0
}
