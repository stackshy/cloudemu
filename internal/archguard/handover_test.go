package archguard

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const handoverScript = ".github/scripts/handover.sh"

// rabbitPR is an open pull request as the query of handover.sh returns it.
type rabbitPR struct {
	number                                                int
	author                                                string
	draft, conflict, queued, red, unreviewed, open, label bool
	foreign                                               bool     // the CodeRabbit check is of another app
	asked                                                 string   // a maintainer with a review request
	sentBack                                              string   // when the label was removed
	rerun                                                 bool     // the red check ran again and passed
	many                                                  bool     // more checks than one page
	cut                                                   bool     // more removed labels than one page
	reviews                                               []string // <login> <state>, the oldest first
	long                                                  bool     // so many later reviews that the page has none of these
}

func (p rabbitPR) json() map[string]any {
	type m = map[string]any

	nodes := func(list ...any) m { return m{"nodes": append([]any{}, list...)} }
	app, summary, test, mergeable := "coderabbitai", "Result: Success - Review completed\nRun ID: 1", "SUCCESS", "MERGEABLE"

	if p.foreign {
		app = "github-actions"
	}

	if p.unreviewed {
		summary = "Result: Success - Review skipped"
	}

	if p.red {
		test = "FAILURE"
	}

	if p.conflict {
		mergeable = "CONFLICTING"
	}

	if p.queued {
		mergeable = "UNKNOWN"
	}

	labels, requests, reviews, opinions := nodes(m{"name": "aws"}), nodes(m{"requestedReviewer": m{}}), []any{}, []any{}
	if p.label {
		labels = nodes(m{"name": "human-review"})
	}

	if p.asked != "" {
		requests = nodes(m{"requestedReviewer": m{}}, m{"requestedReviewer": m{"login": p.asked}})
	}

	for _, o := range p.reviews {
		who, state, _ := strings.Cut(o, " ")
		review := m{"state": state, "author": m{"login": who}}
		reviews = append(reviews, review)

		if state != "COMMENTED" {
			opinions = append(opinions, review)
		}
	}

	thread := func(login string, resolved bool) m {
		return m{"isResolved": resolved, "comments": nodes(m{"author": m{"login": login}})}
	}
	threads := nodes(thread("coderabbitai", !p.open), thread("somebody", false))
	threads["pageInfo"] = m{"hasNextPage": false}

	run := func(name, conclusion, summary, app, started string) m {
		return m{"name": name, "conclusion": conclusion, "summary": summary, "startedAt": "2026-12-31T" + started + "Z",
			"checkSuite": m{"app": m{"slug": app}, "workflowRun": nil}}
	}
	checks := nodes(run("CodeRabbit", "SUCCESS", summary, app, "10:00:00"), run("Test", test, "", "github-actions", "10:00:00"), m{})
	checks["pageInfo"] = m{"hasNextPage": p.many}

	if p.rerun {
		checks["nodes"] = append(checks["nodes"].([]any), run("Test", "SUCCESS", "", "github-actions", "11:00:00"))
	}

	removed := nodes(m{"createdAt": "2026-12-31T23:00:00Z", "label": m{"name": "aws"}})
	if p.sentBack != "" {
		removed = nodes(m{"createdAt": "2026-12-31T" + p.sentBack + "Z", "label": m{"name": "human-review"}})
	}

	removed["pageInfo"] = m{"hasPreviousPage": p.cut}

	if p.long {
		reviews = []any{m{"author": m{"login": "coderabbitai"}}}
	}

	return m{
		"headRefOid": "c1", "timelineItems": removed,
		"number": p.number, "author": m{"login": p.author}, "isDraft": p.draft, "mergeable": mergeable,
		"labels": labels, "reviewRequests": requests, "reviews": m{"nodes": reviews}, "latestOpinionatedReviews": m{"nodes": opinions}, "reviewThreads": threads,
		"commits": nodes(m{"commit": m{"statusCheckRollup": m{"contexts": checks}}}),
	}
}

// TestHandoverScript runs the script of handover.yml with a fake gh and wants each
// pull request CodeRabbit is done with at the one maintainer with the fewest.
func TestHandoverScript(t *testing.T) {
	t.Parallel()

	const nitin, gajendra, satyam, arunesh = "NitinKumar004", "thzgajendra", "Satyam-Trivedi-ZS", "arunesh-j"

	busy := func(n int, who string) rabbitPR {
		return rabbitPR{number: n, author: "ada", label: true, asked: who}
	}

	for name, tc := range map[string]struct {
		prs   []rabbitPR
		want  []string // the lines the script prints
		asks  bool     // it asks the maintainer for a review
		head  string   // the newest commit when it is handed over, c1 without one
		fails string   // a call that fails

	}{
		"done":           {prs: []rabbitPR{{number: 7, author: "ada"}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"comments-open":  {prs: []rabbitPR{{number: 7, author: "ada", open: true}}},
		"not-reviewed":   {prs: []rabbitPR{{number: 7, author: "ada", unreviewed: true}}},
		"not-by-the-app": {prs: []rabbitPR{{number: 7, author: "ada", foreign: true}}},
		"in-merge-queue": {prs: []rabbitPR{{number: 7, author: "ada", queued: true}}},
		"red":            {prs: []rabbitPR{{number: 7, author: "ada", red: true}}},
		"conflict":       {prs: []rabbitPR{{number: 7, author: "ada", conflict: true}}},
		"red-then-green": {prs: []rabbitPR{{number: 7, author: "ada", red: true, rerun: true}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"many-checks":    {prs: []rabbitPR{{number: 7, author: "ada", many: true}}},
		"many-removals":  {prs: []rabbitPR{{number: 7, author: "ada", cut: true}}},
		"sent-back":      {prs: []rabbitPR{{number: 7, author: "ada", sentBack: "10:30:00"}}},
		"reviewed-again": {prs: []rabbitPR{{number: 7, author: "ada", sentBack: "09:30:00"}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"author-answers": {prs: []rabbitPR{{number: 7, author: nitin, reviews: []string{nitin + " COMMENTED"}, label: true}}, want: []string{"#7 of " + nitin + " goes to " + gajendra}, asks: true},
		"new-commit":     {prs: []rabbitPR{{number: 7, author: "ada"}}, head: "c2"},
		"call-fails":     {prs: []rabbitPR{{number: 7, author: "ada"}, {number: 8, author: "ada"}}, fails: "pulls/7/requested_reviewers", want: []string{"#7 of ada goes to " + nitin, "#8 of ada goes to " + gajendra}, asks: true},
		"draft":          {prs: []rabbitPR{{number: 7, author: "ada", draft: true, label: true}}},
		"handed-over":    {prs: []rabbitPR{busy(7, satyam)}},
		"label-by-hand":  {prs: []rabbitPR{{number: 7, author: "ada", open: true, red: true, label: true}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"not-your-own":   {prs: []rabbitPR{{number: 7, author: nitin}}, want: []string{"#7 of " + nitin + " goes to " + gajendra}, asks: true},
		"fewest":         {prs: []rabbitPR{busy(1, nitin), busy(2, gajendra), busy(3, arunesh), {number: 7, author: "ada"}}, want: []string{"#7 of ada goes to " + satyam}, asks: true},
		"who-looked":     {prs: []rabbitPR{busy(1, arunesh), {number: 7, author: "ada", reviews: []string{arunesh + " CHANGES_REQUESTED"}}}, want: []string{"#7 of ada goes to " + arunesh}, asks: true},
		"who-commented":  {prs: []rabbitPR{busy(1, arunesh), {number: 7, author: "ada", reviews: []string{arunesh + " COMMENTED"}}}, want: []string{"#7 of ada goes to " + arunesh}, asks: true},
		"who-took-over":  {prs: []rabbitPR{{number: 1, author: "ada", label: true, asked: gajendra, reviews: []string{nitin + " CHANGES_REQUESTED"}}, {number: 7, author: "ada"}}, want: []string{"#7 of ada goes to " + gajendra}, asks: true},
		"long-ago":        {prs: []rabbitPR{{number: 7, author: "ada", label: true, long: true, reviews: []string{satyam + " CHANGES_REQUESTED"}}}},
		"after-review":   {prs: []rabbitPR{{number: 7, author: "ada", label: true, reviews: []string{satyam + " COMMENTED"}}}},
		"who-approved":   {prs: []rabbitPR{{number: 7, author: "ada", reviews: []string{"bob APPROVED", satyam + " APPROVED"}}}, want: []string{"#7 of ada goes to " + satyam}},
		"next-run":       {prs: []rabbitPR{busy(1, arunesh), {number: 7, author: "ada", asked: arunesh}}, want: []string{"#7 of ada goes to " + arunesh}, asks: true},
		"one-each": {prs: []rabbitPR{{number: 9, author: "ada"}, {number: 8, author: "ada"}, {number: 7, author: "ada"}, {number: 6, author: "ada"}, {number: 5, author: "ada"}},
			want: []string{"#5 of ada goes to " + nitin, "#6 of ada goes to " + gajendra, "#7 of ada goes to " + satyam, "#8 of ada goes to " + arunesh, "#9 of ada goes to " + nitin}, asks: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Each pull request on a page of its own, as gh --paginate prints them.
			var pages strings.Builder

			for _, p := range tc.prs {
				b, err := json.Marshal(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequests": map[string]any{"nodes": []any{p.json()}}}}})
				if err != nil {
					t.Fatal(err)
				}

				pages.Write(b)
			}

			r := stepRun{
				script: "bash " + shellQuote(filepath.Join(repo(t).root, filepath.FromSlash(handoverScript))), dir: t.TempDir(),
				env: map[string]string{"REPO": "stackshy/cloudemu"},
				tools: map[string]string{"gh": `case "$*" in *graphql*) printf %s ` + shellQuote(pages.String()) + ` ;; *head.sha) echo ` + cmp.Or(tc.head, "c1") +
					` ;; *` + cmp.Or(tc.fails, "no-such-call") + `*) exit 1 ;; esac`},
			}.run(t)
			if (r.code != 0) != (tc.fails != "") {
				t.Fatalf("exit %d: %s", r.code, r.output)
			}

			var got []string

			for _, line := range strings.Split(r.output, "\n") {
				if strings.Contains(line, " goes to ") {
					got = append(got, line)
				}
			}

			if !slices.Equal(got, tc.want) {
				t.Fatalf("handed over %q, want %q", got, tc.want)
			}

			// Every write goes to the right pull request and names the right person, the label last.
			var calls, want []string

			for _, call := range r.calls {
				if api, ok := strings.CutPrefix(call, "gh api repos/stackshy/cloudemu/"); ok && !strings.Contains(call, " --jq ") {
					calls = append(calls, strings.Split(api, " reviews this")[0])
				}
			}

			for _, line := range tc.want {
				number, rest, _ := strings.Cut(strings.TrimPrefix(line, "#"), " of ")
				_, who, _ := strings.Cut(rest, " goes to ")
				if ask := "pulls/" + number + "/requested_reviewers"; tc.asks {
					want = append(want, ask+" -f reviewers[]="+who+" --silent")

					if ask == tc.fails {
						continue
					}
				}

				want = append(want, "issues/"+number+"/comments --silent -f body=CodeRabbit is done here. @"+who,
					"issues/"+number+"/labels -f labels[]=human-review --silent")
			}

			if !slices.Equal(calls, want) {
				t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(calls, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// TestHandoverRunsOnlyOurCode: a workflow after CI may write, also when that CI was
// of a fork, so it checks out development and runs only our script.
func TestHandoverRunsOnlyOurCode(t *testing.T) {
	t.Parallel()

	for _, job := range allWorkflows(t)["handover.yml"].Jobs {
		for _, st := range job.Steps {
			ours := strings.HasPrefix(st.Uses, "actions/checkout@") && st.With["ref"] == "development" && st.With["repository"] == nil
			if !ours && (st.Uses != "" || strings.TrimSpace(st.Run) != handoverScript) {
				t.Errorf("step %q %v runs %q: want only our script on development", st.Uses, st.With, st.Run)
			}
		}
	}
}

// TestHandoverLabel: the label the script sets is the one that stops CodeRabbit.
func TestHandoverLabel(t *testing.T) {
	t.Parallel()

	for file, line := range map[string]string{".coderabbit.yaml": `labels: ["!human-review"]`, handoverScript: `label="human-review"`} {
		b, err := os.ReadFile(filepath.Join(repo(t).root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}

		if !strings.Contains(string(b), line) {
			t.Errorf("%s has no line %s", file, line)
		}
	}
}
