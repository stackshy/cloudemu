package archguard

import (
	"cmp"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const welcomeScript = ".github/scripts/welcome.sh"

// TestWelcomeScript runs the script of welcome.yml with a fake gh that answers
// the search and the list of a person's issues with found, the issue with issue
// and an assignment with assigned.
func TestWelcomeScript(t *testing.T) {
	t.Parallel()

	script := filepath.Join(repo(t).root, filepath.FromSlash(welcomeScript))

	const star = "⭐ **If you like CloudEmu, please give it a [star](https://github.com/stackshy/cloudemu).** It helps other people find the project."

	for name, tc := range map[string]struct {
		what, found, wrote, issue, assigned string
		says                                string // part of the comment, empty when it says nothing
		assigns                             bool
	}{
		"first pull request":                  {what: "pull-request", found: "1", says: "Thanks for your first pull request to CloudEmu, @ada!\n\n" + star + "\n\nCodeRabbit writes a first review"},
		"first one not in the search":         {what: "pull-request", found: "0", says: star},
		"second pull request":                 {what: "pull-request", found: "2"},
		"first merge":                         {what: "merged", found: "1", says: "Your first contribution to CloudEmu is merged. Thank you, @ada! It will be in the next release.\n\n" + star + "\n\n**Keep contributing and qualify"},
		"second merge":                        {what: "merged", found: "2"},
		"first issue":                         {what: "issue", found: "1", says: "Thanks for your first issue, @ada! A maintainer will look at it.\n\n" + star},
		"second issue":                        {what: "issue", found: "2"},
		"take a free issue":                   {what: "take", found: "0", issue: "open ", assigned: "ada", says: "someone else can take it.\n\n" + star, assigns: true},
		"take after an issue or pull request": {what: "take", found: "0", wrote: "1", issue: "open ", assigned: "ada", says: "It's yours, @ada.", assigns: true},
		"take one GitHub can't assign":        {what: "take", found: "0", issue: "open ", says: "I couldn't assign you", assigns: true},
		"take one of somebody else":           {what: "take", found: "0", issue: "open bob", says: "bob is already working on this one"},
		"take your own again":                 {what: "take", found: "1", issue: "open ada"},
		"take a closed one":                   {what: "take", found: "0", issue: "closed "},
		"take a fourth one":                   {what: "take", found: "3", issue: "open ", says: "you already have 3 open issues"},
		"take a third one":                    {what: "take", found: "2", issue: "open ", assigned: "ada", says: "It's yours", assigns: true},
		"a longer name isn't the person":      {what: "take", found: "0", issue: "open ", assigned: "ada-2", says: "I couldn't assign you", assigns: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := stepRun{
				script: "bash " + shellQuote(script) + " " + tc.what, dir: t.TempDir(),
				env: map[string]string{"REPO": "stackshy/cloudemu", "NUMBER": "7", "LOGIN": "ada"},
				tools: map[string]string{"gh": `case "$*" in *search/issues*assignee:*) echo 0 ;; *search/issues*author:ada\ is:issue*) echo ` + shellQuote(cmp.Or(tc.wrote, tc.found)) + ` ;; *search/issues*|*issues\?*assignee=ada*) echo ` + shellQuote(tc.found) +
					` ;; *assignees\[\]=*) echo ` + shellQuote(tc.assigned) + ` ;; *issues/7\ *) echo ` + shellQuote(tc.issue) + ` ;; esac`},
			}.run(t)

			calls := strings.Join(r.calls, "\n")
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.output)
			}

			if said := strings.Contains(calls, "issues/7/comments"); said != (tc.says != "") || !strings.Contains(calls, tc.says) {
				t.Errorf("gh calls = %q, want a comment with %q", calls, tc.says)
			}

			if strings.Contains(calls, star) && !strings.Contains(tc.says, star) {
				t.Errorf("gh calls = %q, want no second question for a star", calls)
			}

			if got := strings.Contains(calls, "assignees[]=ada"); got != tc.assigns {
				t.Errorf("assigned = %v, want %v: %q", got, tc.assigns, calls)
			}
		})
	}
}

// TestWelcomeRunsOneAfterTheOther keeps the limit of /take: runs at the same time
// all count the issues before any of them is assigned.
func TestWelcomeRunsOneAfterTheOther(t *testing.T) {
	t.Parallel()

	for name, job := range allWorkflows(t)["welcome.yml"].Jobs {
		if c := job.Concurrency; len(c) != 2 || c["group"] != "welcome" || c["queue"] != "max" {
			t.Errorf("%s: concurrency = %v, want all runs waiting in one group", name, c)
		}
	}
}

// TestWelcomeRunsNoForeignCode keeps welcome.yml harmless: its token may write
// comments also for a pull request from a fork, so it checks out only our own
// branch and puts nothing a contributor wrote into a command.
func TestWelcomeRunsNoForeignCode(t *testing.T) {
	t.Parallel()

	for _, job := range allWorkflows(t)["welcome.yml"].Jobs {
		for _, st := range job.Steps {
			switch {
			case st.Uses == "actions/create-github-app-token@v3" && st.ContinueOnError == true && st.With["private-key"] == nil:
			case st.Uses == "actions/checkout@v4" && st.With["ref"] == nil && st.With["repository"] == nil:
			case st.Uses != "":
				t.Errorf("step %q %v: want only a checkout of our own branch and an optional bot token without a key", st.Uses, st.With)
			case st.Env["GH_TOKEN"] != "${{ steps.bot.outputs.token || github.token }}":
				t.Errorf("step %q: GH_TOKEN = %q, want the bot's token or else github.token", st.Name, st.Env["GH_TOKEN"])
			}

			if st.Run != "" && !regexp.MustCompile(`^\.github/scripts/welcome\.sh [a-z-]+\n?$`).MatchString(st.Run) {
				t.Errorf("run %q: want only %s with a fixed word", st.Run, welcomeScript)
			}
		}

		for name, value := range job.Env {
			if regexp.MustCompile(`\.(body|title|ref|label)\b`).MatchString(value) {
				t.Errorf("%s = %s: want no text of the contributor", name, value)
			}
		}
	}
}
