package archguard

import (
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
	number                                        int
	author                                        string
	draft, conflict, red, unreviewed, open, label bool
	foreign                                       bool     // the CodeRabbit check is of another app
	assigned                                      string   // a maintainer
	opinions                                      []string // <login> <state>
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

	labels, assignees, opinions := nodes(m{"name": "aws"}), nodes(), []any{}
	if p.label {
		labels = nodes(m{"name": "human-review"})
	}

	if p.assigned != "" {
		assignees = nodes(m{"login": p.assigned})
	}

	for _, o := range p.opinions {
		who, state, _ := strings.Cut(o, " ")
		opinions = append(opinions, m{"state": state, "author": m{"login": who}})
	}

	thread := func(login string, resolved bool) m {
		return m{"isResolved": resolved, "comments": nodes(m{"author": m{"login": login}})}
	}
	threads := nodes(thread("coderabbitai", !p.open), thread("somebody", false))
	threads["pageInfo"] = m{"hasNextPage": false}

	return m{
		"number": p.number, "author": m{"login": p.author}, "isDraft": p.draft, "mergeable": mergeable,
		"labels": labels, "assignees": assignees, "latestOpinionatedReviews": m{"nodes": opinions}, "reviewThreads": threads,
		"commits": nodes(m{"commit": m{"statusCheckRollup": m{"contexts": nodes(
			m{"name": "CodeRabbit", "conclusion": "SUCCESS", "summary": summary, "checkSuite": m{"app": m{"slug": app}}},
			m{"name": "Test", "conclusion": test, "summary": nil, "checkSuite": m{"app": m{"slug": "github-actions"}}},
			m{},
		)}}}),
	}
}

// TestHandoverScript runs the script of handover.yml with a fake gh and wants each
// pull request CodeRabbit is done with at the one maintainer with the fewest.
func TestHandoverScript(t *testing.T) {
	t.Parallel()

	const nitin, gajendra, satyam, arunesh = "NitinKumar004", "thzgajendra", "Satyam-Trivedi-ZS", "arunesh-j"

	busy := func(n int, who string) rabbitPR {
		return rabbitPR{number: n, author: "ada", label: true, assigned: who}
	}

	for name, tc := range map[string]struct {
		prs  []rabbitPR
		want []string // the lines the script prints
		asks bool     // it asks the maintainer for a review
	}{
		"done":            {prs: []rabbitPR{{number: 7, author: "ada"}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"comments-open":   {prs: []rabbitPR{{number: 7, author: "ada", open: true}}},
		"not-reviewed":    {prs: []rabbitPR{{number: 7, author: "ada", unreviewed: true}}},
		"not-by-the-app":  {prs: []rabbitPR{{number: 7, author: "ada", foreign: true}}},
		"red":             {prs: []rabbitPR{{number: 7, author: "ada", red: true}}},
		"conflict":        {prs: []rabbitPR{{number: 7, author: "ada", conflict: true}}},
		"draft":           {prs: []rabbitPR{{number: 7, author: "ada", draft: true, label: true}}},
		"handed-over":     {prs: []rabbitPR{busy(7, satyam)}},
		"label-by-hand":   {prs: []rabbitPR{{number: 7, author: "ada", open: true, red: true, label: true}}, want: []string{"#7 of ada goes to " + nitin}, asks: true},
		"not-your-own":    {prs: []rabbitPR{{number: 7, author: nitin}}, want: []string{"#7 of " + nitin + " goes to " + gajendra}, asks: true},
		"fewest":          {prs: []rabbitPR{busy(1, nitin), busy(2, gajendra), busy(3, arunesh), {number: 7, author: "ada"}}, want: []string{"#7 of ada goes to " + satyam}, asks: true},
		"who-looked":      {prs: []rabbitPR{busy(1, arunesh), {number: 7, author: "ada", opinions: []string{arunesh + " CHANGES_REQUESTED"}}}, want: []string{"#7 of ada goes to " + arunesh}, asks: true},
		"who-approved":    {prs: []rabbitPR{{number: 7, author: "ada", opinions: []string{"bob APPROVED", satyam + " APPROVED"}}}, want: []string{"#7 of ada goes to " + satyam}},
		"keeps-its-owner": {prs: []rabbitPR{{number: 7, author: "ada", assigned: arunesh}}, want: []string{"#7 of ada goes to " + arunesh}, asks: true},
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
				env:   map[string]string{"REPO": "stackshy/cloudemu"},
				tools: map[string]string{"gh": `case "$*" in *graphql*) printf %s ` + shellQuote(pages.String()) + ` ;; esac`},
			}.run(t)
			if r.code != 0 {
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

			calls := strings.Join(r.calls, "\n")
			for _, call := range []string{"/labels", "/assignees", "/comments"} {
				if n := strings.Count(calls, call); n != len(tc.want) {
					t.Errorf("%d calls of %s, want %d: %s", n, call, len(tc.want), calls)
				}
			}

			if asks := strings.Contains(calls, "/requested_reviewers"); asks != tc.asks {
				t.Errorf("asks for a review: %v, want %v", asks, tc.asks)
			}
		})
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
