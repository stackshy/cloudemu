package archguard

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// newRatchetKey is the key of an "Owner-edited allow lines" row that approves
// the lines of its class in a ratchet file the base branch does not have yet.
const newRatchetKey = "*"

// ratchetText is a ratchet file and its text at one revision.
type ratchetText struct {
	shrinkFile
	text string
}

// goneRatchets returns the ratchet files of the base revision that the
// checkout no longer has. It lists every text file next to a ratchet, so a
// file whose name also changed in shrinkFiles is found.
func goneRatchets(t *testing.T, root, base string) []ratchetText {
	t.Helper()

	known := map[string]shrinkFile{}
	args := []string{"ls-tree", "--name-only", "-z", base, "--", archguardData + "/"}

	for _, f := range ratchetsElsewhere() {
		known[f.path] = f
		args = append(args, path.Dir(f.path)+"/")
	}

	var out []ratchetText

	for _, name := range gitPaths(t, root, args...) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(name))); err == nil || path.Ext(name) != ".txt" {
			continue
		}

		f, ok := known[name]
		if !ok {
			f = shrinkFile{name, archguardRatchet(path.Base(name)).debts}
		}

		text, _ := gitShow(t, root, base, name)
		out = append(out, ratchetText{f, text})
	}

	return out
}

// newRatchetViolations checks the ratchet files the base branch does not
// have. Renaming, merging or splitting files keeps the lines, so together the
// new files hold no more than the files that went, under the rule of
// grownDebt. A line beyond that starts a new list of known violations, and
// passes only with a row for the file (key newRatchetKey) and its class on
// the base branch.
func newRatchetViolations(gone, started []ratchetText, approved map[[3]string]bool, was siteHistory) ([]string, error) {
	var base []debtLine

	for _, f := range gone {
		// A text file that is no ratchet pays for nothing.
		if lines, err := f.debts(f.path, f.text); err == nil {
			base = append(base, lines...)
		}
	}

	var (
		head  []debtLine
		files []string // the file of each line of head
	)

	for _, f := range started {
		lines, err := f.debts(f.path, f.text)
		if err != nil {
			return nil, err
		}

		for _, l := range lines {
			l.line = len(files)
			head, files = append(head, l), append(files, f.path)
		}
	}

	var out []string

	for _, l := range grownDebt(sumSites(base), sumSites(head), was) {
		file := files[l.line]
		if approved[[3]string{file, newRatchetKey, l.class}] {
			continue
		}

		out = append(out, fmt.Sprintf("%s: the base branch does not have this ratchet file, so its line %q is a new violation. "+
			"Fix it in the code, or ask the owner to merge a row with this file, key %s and class %s in %q of %s first. "+
			"A file you only renamed passes when the old one goes and no line is added.",
			file, l.text, newRatchetKey, l.class, ownerAllowSection, servetest.ArchitectureDoc))
	}

	return out, nil
}

// sumSites joins the lines of several files that name the same site.
func sumSites(lines []debtLine) []debtLine {
	var out []debtLine

	at := map[string]int{}

	for _, l := range lines {
		key := l.group + "\x00" + l.site
		if i, ok := at[key]; ok {
			out[i].count += l.count

			continue
		}

		at[key] = len(out)
		out = append(out, l)
	}

	return out
}

const (
	driverBreaksFile = archguardData + "/" + driverAPIBreaks
	// classBreak is the class of a driver_api_breaks.txt line: a driver method
	// the owner lets change or go.
	classBreak = "break"
)

// breakDebts reads the lines of driver_api_breaks.txt.
func breakDebts(name, text string) ([]debtLine, error) {
	if _, err := parseBreaks(text); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	var out []debtLine

	for i, raw := range splitLines(text) {
		if strings.HasPrefix(raw, "#") {
			continue
		}

		method, _, _ := strings.Cut(raw, "\t")
		out = append(out, debtLine{site: method, group: classBreak, class: classBreak, text: raw, line: i + 1, count: 1})
	}

	return out, nil
}

// goldenLoss lists the lines that the driver API golden lost without a break
// line. TestGuardDriverMethodsOnlyGrow reads only the golden of the checkout,
// so it does not see a line that was deleted by hand.
func goldenLoss(base, head []string, breaks map[string]string) []string {
	var out []string

	for _, l := range base {
		if _, listed := breaks[l]; !listed && !slices.Contains(head, l) {
			out = append(out, fmt.Sprintf("%s/%s lost %q: a driver method stays as it is. Put the method and its line back and add a new "+
				"method next to it; only the owner lets one change or go, with a line in %s.", archguardData, driverAPIGolden, l, driverAPIBreaks))
		}
	}

	return out
}

// TestNewRatchetFilesCatches proves a ratchet file the base branch does not
// have cannot start with violations: a renamed file with an extra line or a
// higher count fails, as does a new file with lines, unless the owner's row
// for the file and class is on the base branch. A plain rename, a merge or a
// split of files, a file that shrank on the way, an empty new file and a
// deleted file pass.
func TestNewRatchetFilesCatches(t *testing.T) {
	const (
		one   = "a.go:F\tdebt\tA1\tWS-1\nb.go:G\tallow\t-\treason\n"
		two   = "c.go:H\tdebt\tA2\tWS-2\t2\n"
		extra = "z.go:Z\tdebt\tA1\tWS-1\n"
	)

	file := func(name, text string) ratchetText { return ratchetText{archguardRatchet(name), text} }
	row := func(name, class string) map[[3]string]bool {
		return map[[3]string]bool{{archguardData + "/" + name, newRatchetKey, class}: true}
	}

	for name, tc := range map[string]struct {
		gone, started []ratchetText
		approved      map[[3]string]bool
		want          []string
	}{
		"renamed":            {gone: []ratchetText{file("one.txt", one)}, started: []ratchetText{file("sites.txt", one)}},
		"renamed-and-shrunk": {gone: []ratchetText{file("two.txt", two)}, started: []ratchetText{file("sites.txt", "c.go:H\tdebt\tA2\tWS-2\n")}},
		"renamed-and-fixed":  {gone: []ratchetText{file("one.txt", one)}, started: []ratchetText{file("sites.txt", "")}},
		"merged":             {gone: []ratchetText{file("one.txt", one), file("two.txt", two)}, started: []ratchetText{file("sites.txt", one+two)}},
		"split":              {gone: []ratchetText{file("all.txt", one+two)}, started: []ratchetText{file("one.txt", one), file("two.txt", two)}},
		"deleted":            {gone: []ratchetText{file("one.txt", one)}},
		"empty-new":          {started: []ratchetText{file("new.txt", "")}},
		"other-text-file": {gone: []ratchetText{file("notes.txt", "plain text\n")}, started: []ratchetText{file("new.txt", extra)},
			want: []string{"new.txt: the base branch does not have"}},
		"renamed-with-extra": {gone: []ratchetText{file("one.txt", one)}, started: []ratchetText{file("sites.txt", one+extra)},
			want: []string{`"z.go:Z`}},
		"renamed-with-count": {gone: []ratchetText{file("two.txt", two)}, started: []ratchetText{file("sites.txt", "c.go:H\tdebt\tA2\tWS-2\t3\n")},
			want: []string{`"c.go:H`}},
		"renamed-other-allow": {gone: []ratchetText{file("one.txt", one)},
			started: []ratchetText{file("sites.txt", strings.Replace(one, "b.go:G", "b.go:Other", 1))}, want: []string{`"b.go:Other`}},
		"new-with-debt": {started: []ratchetText{file("new.txt", one)}, want: []string{`"a.go:F`, `"b.go:G`}},
		"new-owner-row": {started: []ratchetText{file("new.txt", extra)}, approved: row("new.txt", classDebt)},
		"row-for-other-class": {started: []ratchetText{file("new.txt", extra)}, approved: row("new.txt", classAllow),
			want: []string{"key * and class debt"}},
		"row-for-other-file": {started: []ratchetText{file("new.txt", extra)}, approved: row("one.txt", classDebt), want: []string{`"z.go:Z`}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := newRatchetViolations(tc.gone, tc.started, tc.approved, historyFunc(func(string, string) bool { return false }))
			if err != nil {
				t.Fatal(err)
			}

			checkProblems(t, got, tc.want)
		})
	}
}

// TestGoneRatchets proves a ratchet that was renamed is found at the base
// revision, wherever it lies, and a file that is still there is not.
func TestGoneRatchets(t *testing.T) {
	r := newScratchRepo(t, map[string]string{
		archguardData + "/clock.txt": "a.go:F\tdebt\tA1\tWS-1\n", archguardData + "/kept.txt": "", archguardData + "/x.golden": "g\n",
		servetest.CatchAllFile: "gcp_grpc\tA1\n",
	})

	r.move(archguardData+"/clock.txt", archguardData+"/clock_sites.txt")
	r.move(archguardData+"/x.golden", archguardData+"/y.golden")
	r.move(servetest.CatchAllFile, path.Dir(servetest.CatchAllFile)+"/all.txt")

	var got []string

	for _, f := range goneRatchets(t, r.root, "HEAD") {
		lines, err := f.debts(f.path, f.text)
		if err != nil || len(lines) != 1 {
			t.Errorf("%s: lines %v, err %v", f.path, lines, err)
		}

		got = append(got, f.path)
	}

	if want := []string{archguardData + "/clock.txt", servetest.CatchAllFile}; !slices.Equal(got, want) {
		t.Fatalf("gone = %v, want %v", got, want)
	}
}

// TestDriverBreaksNeedTheOwner proves a changed driver method fails when the
// pull request adds its own break line or drops the golden line by hand, and
// passes with the owner's row on the base branch.
func TestDriverBreaksNeedTheOwner(t *testing.T) {
	const (
		header = "# old signature, decision, commit\n"
		method = "services/dns/driver.DNS.Get(string) error"
		line   = method + "\tdecision 99\tWIP\n"
	)

	f := archguardRatchet(driverAPIBreaks)
	table := "## " + ownerAllowSection + "\n\n| File | Key | Class | Owner decision |\n|---|---|---|---|\n"
	row := "| `" + driverBreaksFile + "` | `" + method + "` | `break` | OD-99 |\n"

	for name, tc := range map[string]struct {
		base, doc, head string
		want            int
	}{
		"own-line":          {header, table, header + line, 1},
		"owner-row":         {header, table + row, header + line, 0},
		"line-on-base":      {header + line, table, header + line, 0},
		"line-removed":      {header + line, table, header, 0},
		"swapped":           {header + line, table, header + strings.Replace(line, "Get", "List", 1), 1},
		"header-reworded":   {header, table, "# driver methods that may change\n", 0},
		"decision-reworded": {header + line, table, header + strings.Replace(line, "WIP", "WS-1", 1), 0},
	} {
		got, err := shrinkViolations(f, ratchetRev{"base", tc.base, tc.doc}, ratchetRev{name: "head", ratchet: tc.head},
			historyFunc(func(string, string) bool { return false }))
		if err != nil {
			t.Fatal(err)
		}

		if len(got) != tc.want {
			t.Errorf("%s: %d lines fail, want %d", name, len(got), tc.want)
		}

		for _, l := range got {
			if fix := growthFix(l); !strings.Contains(fix, "Only the owner decides") {
				t.Errorf("%s: message %q does not say who decides", name, fix)
			}
		}
	}

	golden := []string{method, "services/dns/driver.DNS.List() error"}

	checkProblems(t, goldenLoss(golden, append([]string{"services/dns/driver.DNS.Add() error"}, golden...), nil), nil)
	checkProblems(t, goldenLoss(golden, golden[1:], nil), []string{"lost \"" + method})
	checkProblems(t, goldenLoss(golden, golden[1:], map[string]string{method: "decision 99 WIP"}), nil)
}

// TestOwnerRows proves a row is merged before its line, is well formed, and
// goes with its line.
func TestOwnerRows(t *testing.T) {
	const file = archguardData + "/server_state.txt"

	for name, tc := range map[string]struct {
		row []string
		ok  bool
	}{
		"line":            {[]string{"`" + file + "`", "`server/aws/x.H.c`", "`static`", "OD-99"}, true},
		"new-ratchet":     {[]string{"`" + archguardData + "/new.txt`", "`*`", "`debt`", "OD-99"}, true},
		"lint":            {[]string{"`.golangci.yml`", "linters.enable: \"wsl\" removed", "`lint`", "OD-99"}, true},
		"no-decision":     {[]string{"`" + file + "`", "`server/aws/x.H.c`", "`static`", " "}, false},
		"debt":            {[]string{"`" + file + "`", "`server/aws/x.H.c`", "`debt`", "OD-99"}, false},
		"no-allow-list":   {[]string{"`" + archguardData + "/clock.txt`", "`a.go:F`", "`allow`", "OD-99"}, false},
		"lint-in-ratchet": {[]string{"`" + file + "`", "`x`", "`lint`", "OD-99"}, false},
	} {
		if p := ownerRowProblem(tc.row); (p == "") != tc.ok {
			t.Errorf("%s: problem %q, want ok %v", name, p, tc.ok)
		}
	}

	line := debtLine{site: "server/aws/x.H.c", class: "static"}
	rows := map[[3]string]bool{{file, line.site, line.class}: true}

	checkProblems(t, staleOwnerRows(file, []debtLine{line}, nil, rows), []string{"remove its row"})
	checkProblems(t, staleOwnerRows(file, []debtLine{line}, []debtLine{line}, rows), nil)
	checkProblems(t, staleOwnerRows(file, []debtLine{line}, nil, nil), nil)
	checkProblems(t, staleOwnerRows(file, nil, nil, rows), nil)
}
