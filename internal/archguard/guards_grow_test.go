package archguard

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// guardReplacementSection is the docs/architecture.md section whose table
// lists the guards the owner lets another guard replace.
const guardReplacementSection = "Guard replacements"

// TestGuardGuardsOnlyGrow fails a change that removes or renames a guard:
// every guard of the base branch's guard table is still a test of the
// checkout. The one exception is a guard with a row in the "Guard
// replacements" table of the base branch whose replacement exists, so a pull
// request cannot approve its own removal.
func TestGuardGuardsOnlyGrow(t *testing.T) {
	root, base := baseRevision(t)

	baseDoc, _ := gitShow(t, root, base, servetest.ArchitectureDoc)

	rows, err := servetest.ParseArchitectureTable(baseDoc, "Rules and guards", "Guard", "Rule", "File", "Added by")
	if err != nil {
		t.Fatal(err)
	}

	guards := make([]string, 0, len(rows))
	for _, r := range rows {
		guards = append(guards, unquote(r[0]))
	}

	headDoc, err := os.ReadFile(filepath.Join(root, servetest.ArchitectureDoc))
	if err != nil {
		t.Fatal(err)
	}

	replaced, err := guardReplacements(baseDoc, string(headDoc))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range lostGuards(guards, guardsInCode(t), replaced) {
		t.Error(p)
	}
}

// guardReplacements reads the replacements the base branch allows: the guard
// and the guard that takes its place. The table must exist in the checkout.
// Only while the base branch has no such table, in the change that adds it,
// the rows of the checkout count.
func guardReplacements(baseDoc, headDoc string) (map[string]string, error) {
	rows := map[string]map[string]string{}

	for _, doc := range []string{headDoc, baseDoc} {
		if doc == baseDoc && !hasSection(baseDoc, guardReplacementSection) {
			continue
		}

		table, err := servetest.ParseArchitectureTable(doc, guardReplacementSection, "Guard", "Replaced by", "Owner decision")
		if err != nil {
			return nil, err
		}

		out := map[string]string{}

		for _, r := range table {
			if !guardName.MatchString(unquote(r[0])) || !guardName.MatchString(unquote(r[1])) || strings.TrimSpace(r[2]) == "" {
				return nil, fmt.Errorf("%w: %q row %v: want two TestGuard names and the owner decision", errBadRatchet, guardReplacementSection, r)
			}

			out[unquote(r[0])] = unquote(r[1])
		}

		rows[doc] = out
	}

	if out, ok := rows[baseDoc]; ok {
		return out, nil
	}

	return rows[headDoc], nil
}

func hasSection(doc, section string) bool {
	return slices.Contains(strings.Split(doc, "\n"), "## "+section)
}

// lostGuards lists the guards of the base branch that the checkout no longer
// has and that no existing guard replaces.
func lostGuards(guards []string, inCode, replaced map[string]string) []string {
	var out []string

	for _, g := range guards {
		by := replaced[g]
		if inCode[g] != "" || inCode[by] != "" {
			continue
		}

		msg := g + " was removed or renamed, so nothing checks its rule any more. Put it back under the same name (its file may change), " +
			"or ask the owner to merge a row for it in \"" + guardReplacementSection + "\" of " + servetest.ArchitectureDoc + " first."
		if by != "" {
			msg = fmt.Sprintf("%s was removed, but %s, which replaces it, does not exist. Add %s in the same pull request.", g, by, by)
		}

		out = append(out, msg)
	}

	return out
}

// TestGuardsOnlyGrowCatches proves a removed or renamed guard fails, also
// with a replacement row that only the pull request has or whose replacement
// does not exist, and that a guard in another file, a new guard and an
// approved replacement pass.
func TestGuardsOnlyGrowCatches(t *testing.T) {
	table := "\n## " + guardReplacementSection + "\n\n| Guard | Replaced by | Owner decision |\n|---|---|---|\n"
	row := "| `TestGuardB` | `TestGuardNew` | OD-99 |\n"
	base := []string{"TestGuardA", "TestGuardB"}

	for name, tc := range map[string]struct {
		code             []string
		baseDoc, headDoc string
		want             []string
	}{
		"same":                    {code: base, baseDoc: table, headDoc: table},
		"new-guard":               {code: append([]string{"TestGuardC"}, base...), baseDoc: table, headDoc: table},
		"removed":                 {code: base[:1], baseDoc: table, headDoc: table, want: []string{"TestGuardB was removed or renamed"}},
		"renamed":                 {code: []string{"TestGuardA", "TestGuardBee"}, baseDoc: table, headDoc: table, want: []string{"TestGuardB was removed"}},
		"own-row":                 {code: []string{"TestGuardA", "TestGuardNew"}, baseDoc: table, headDoc: table + row, want: []string{"TestGuardB was removed"}},
		"replaced":                {code: []string{"TestGuardA", "TestGuardNew"}, baseDoc: table + row, headDoc: table + row},
		"replaced-row-gone":       {code: []string{"TestGuardA", "TestGuardNew"}, baseDoc: table + row, headDoc: table},
		"replacement-missing":     {code: base[:1], baseDoc: table + row, headDoc: table + row, want: []string{"TestGuardNew, which replaces it, does not exist"}},
		"first-table":             {code: []string{"TestGuardA", "TestGuardNew"}, baseDoc: "# Docs\n", headDoc: table + row},
		"first-table-not-planned": {code: base[1:], baseDoc: "# Docs\n", headDoc: table + row, want: []string{"TestGuardA was removed"}},
	} {
		t.Run(name, func(t *testing.T) {
			replaced, err := guardReplacements(tc.baseDoc, tc.headDoc)
			if err != nil {
				t.Fatal(err)
			}

			inCode := map[string]string{}
			for _, g := range tc.code {
				inCode[g] = "internal/archguard/moved_test.go"
			}

			checkProblems(t, lostGuards(base, inCode, replaced), tc.want)
		})
	}

	if _, err := guardReplacements(table, "# Docs\n"); err == nil {
		t.Error("a change that drops the replacements table must fail")
	}
}

// checkProblems wants one problem per entry of want, each holding that text.
func checkProblems(t *testing.T, got, want []string) {
	t.Helper()

	if len(got) != len(want) {
		t.Fatalf("problems:\n%s\nwant %d: %q", strings.Join(got, "\n"), len(want), want)
	}

	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("problem %q does not say %q", got[i], want[i])
		}
	}
}

const codeOwnersFile = ".github/CODEOWNERS"

// ownedPaths are the files that decide what CI checks. A guard that is edited
// to check less still runs, so only a review by the owner stops it.
func ownedPaths() []string {
	return []string{"/.github/", "/.golangci.yml", "/docs/architecture.md", "/internal/archguard/", "/internal/servetest/runcheck/",
		"/persist/testdata/"}
}

const codeOwner = "@NitinKumar004"

// TestGuardCodeOwners keeps the owner as the reviewer of the checks
// themselves: .github/CODEOWNERS names the owner for each of ownedPaths, and
// no line gives a path to nobody or to somebody else.
func TestGuardCodeOwners(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repo(t).root, filepath.FromSlash(codeOwnersFile)))
	if err != nil {
		t.Fatalf("%v: the file makes the owner review every change of a check", err)
	}

	for _, p := range codeOwnerProblems(string(b)) {
		t.Errorf("%s: %s", codeOwnersFile, p)
	}
}

// codeOwnerProblems wants a line for each of ownedPaths. GitHub takes the last
// line that matches a file, so every line must name the owner.
func codeOwnerProblems(text string) []string {
	var out []string

	owned := map[string]bool{}

	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}

		if !slices.Equal(f[1:], []string{codeOwner}) {
			out = append(out, fmt.Sprintf("the line %q must name %s and nobody else", line, codeOwner))
		}

		owned[f[0]] = true
	}

	for _, p := range ownedPaths() {
		if !owned[p] {
			out = append(out, fmt.Sprintf("add the line %q: these files decide what CI checks, so the owner reviews them", p+" "+codeOwner))
		}
	}

	return out
}

func TestCodeOwnersCatches(t *testing.T) {
	good := "# owners\n\n"
	for _, p := range ownedPaths() {
		good += p + " " + codeOwner + "\n"
	}

	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"good":        {good, nil},
		"more-paths":  {good + "/persist/ " + codeOwner + "\n", nil},
		"path-gone":   {strings.Replace(good, "/internal/archguard/ "+codeOwner+"\n", "", 1), []string{`add the line "/internal/archguard/`}},
		"other-owner": {good + "/internal/archguard/ @somebody\n", []string{"must name " + codeOwner}},
		"nobody":      {good + "/internal/archguard/scan_test.go\n", []string{"must name " + codeOwner}},
	} {
		t.Run(name, func(t *testing.T) { checkProblems(t, codeOwnerProblems(tc.text), tc.want) })
	}
}
