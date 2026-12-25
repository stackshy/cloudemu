package archguard

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// updateRatchets lets a run remove stale lines. It never adds one: a new site
// is fixed, or its line is written by hand with its issue and owner.
var updateRatchets = flag.Bool("update", false, "remove stale lines from the ratchet files (never adds lines)")

// ratchetLine is one line of a ratchet file: a known site of a rule, with the
// issue that owns it and a note (the owner commit, or the reason of an allow).
type ratchetLine struct {
	Path, Class, Issue, Note string
	Line                     int
}

const (
	classDebt  = "debt"
	classLock  = "lock"
	classAllow = "allow"
)

var errBadRatchet = errors.New("bad ratchet line")

// ratchetFiles returns every ratchet file of the package: testdata/*.txt.
func ratchetFiles(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join("testdata", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}

	return files
}

// readRatchet reads a ratchet file: path<TAB>class<TAB>issue<TAB>note, one per
// line, sorted, no duplicates. A debt or lock line names an issue; an allow
// line has "-" and a reason.
func readRatchet(path string) ([]ratchetLine, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return parseRatchet(path, string(b))
}

func parseRatchet(name, text string) ([]ratchetLine, error) {
	var (
		out  []ratchetLine
		prev string
	)

	for i, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if text == "" {
			break
		}

		l, err := parseRatchetLine(raw)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, i+1, err)
		}

		if prev != "" && raw <= prev {
			return nil, fmt.Errorf("%s:%d: %w: lines must be sorted and unique", name, i+1, errBadRatchet)
		}

		l.Line, prev = i+1, raw
		out = append(out, l)
	}

	return out, nil
}

func parseRatchetLine(raw string) (ratchetLine, error) {
	f := strings.Split(raw, "\t")
	if len(f) != 4 {
		return ratchetLine{}, fmt.Errorf("%w: want path<TAB>class<TAB>issue<TAB>note, got %d fields", errBadRatchet, len(f))
	}

	l := ratchetLine{Path: f[0], Class: f[1], Issue: f[2], Note: f[3]}

	switch {
	case l.Path == "" || l.Class == "" || l.Issue == "" || strings.TrimSpace(l.Note) == "":
		return l, fmt.Errorf("%w: every field needs a value; an allow line's note is its reason", errBadRatchet)
	case l.Class == classAllow && l.Issue != "-":
		return l, fmt.Errorf("%w: an allow line has issue -", errBadRatchet)
	case (l.Class == classDebt || l.Class == classLock) && l.Issue == "-":
		return l, fmt.Errorf("%w: a %s line names an open issue", errBadRatchet, l.Class)
	}

	return l, nil
}

// site is one place a rule finds. key is the ratchet path (path, path:Func,
// path:Type.Method, or a package directory); pos is where it is.
type site struct{ key, pos string }

// checkRatchet compares the sites of a rule with testdata/<rule>.txt. A site
// without a line and a line without a site both fail; with -update the stale
// lines are removed.
func checkRatchet(t *testing.T, rule string, sites []site) {
	t.Helper()

	path := filepath.Join("testdata", rule+".txt")

	lines, err := readRatchet(path)
	if err != nil {
		t.Fatal(err)
	}

	problems, kept := compareRatchet(rule, lines, sites)

	if *updateRatchets && len(kept) < len(lines) {
		if err := os.WriteFile(path, []byte(formatRatchet(kept)), 0o644); err != nil { //nolint:gosec // a tracked text file
			t.Fatal(err)
		}
	}

	for _, p := range problems {
		t.Error(p)
	}
}

// compareRatchet returns every new site and stale line, and the lines that
// stay when the stale ones are removed.
func compareRatchet(rule string, lines []ratchetLine, sites []site) ([]string, []ratchetLine) {
	listed := map[string]bool{}
	for _, l := range lines {
		listed[l.Path] = true
	}

	found := map[string]bool{}

	var problems []string

	for _, s := range sites {
		if !listed[s.key] && !found[s.key] {
			problems = append(problems, fmt.Sprintf("%s: new %s site %s: fix it; a ratchet line is only for a site that "+
				"an open issue already owns", s.pos, rule, s.key))
		}

		found[s.key] = true
	}

	var kept []ratchetLine

	for _, l := range lines {
		if found[l.Path] {
			kept = append(kept, l)

			continue
		}

		problems = append(problems, fmt.Sprintf("testdata/%s.txt:%d: stale line %s: the site is gone, remove the line "+
			"(go test -run . ./internal/archguard -update)", rule, l.Line, l.Path))
	}

	slices.Sort(problems)

	return problems, kept
}

func formatRatchet(lines []ratchetLine) string {
	var b strings.Builder

	for _, l := range lines {
		b.WriteString(strings.Join([]string{l.Path, l.Class, l.Issue, l.Note}, "\t") + "\n")
	}

	return b.String()
}

// TestRatchetUpdateOnlyRemoves proves a new site fails and stays unlisted,
// and a stale line fails and is the only line -update drops.
func TestRatchetUpdateOnlyRemoves(t *testing.T) {
	lines, err := parseRatchet("r", "a.go\tdebt\tA1\tWS2-53\nb.go\tallow\t-\treason\n")
	if err != nil {
		t.Fatal(err)
	}

	problems, kept := compareRatchet("r", lines, []site{{"a.go", "a.go:3"}, {"a.go", "a.go:9"}, {"c.go", "c.go:1"}})

	if len(problems) != 2 || !strings.Contains(problems[0], "new r site c.go") || !strings.Contains(problems[1], "stale line b.go") {
		t.Fatalf("problems = %q, want the new site c.go and the stale line b.go", problems)
	}

	if got := formatRatchet(kept); got != "a.go\tdebt\tA1\tWS2-53\n" {
		t.Fatalf("kept = %q, want only a.go: -update never adds the new site", got)
	}
}

func TestRatchetFormat(t *testing.T) {
	good := "a.go\tallow\t-\tproduct data plane\nb.go\tdebt\tA1\tWS2-53\n"

	lines, err := parseRatchet("good", good)
	if err != nil || len(lines) != 2 || lines[1].Issue != "A1" || lines[1].Line != 2 {
		t.Fatalf("parse good = %+v, %v", lines, err)
	}

	if lines, err := parseRatchet("empty", ""); err != nil || len(lines) != 0 {
		t.Fatalf("parse empty = %+v, %v", lines, err)
	}

	for name, text := range map[string]string{
		"three-fields":    "a.go\tdebt\tA1\n",
		"allow-no-reason": "a.go\tallow\t-\t \n",
		"allow-issue":     "a.go\tallow\tA1\treason\n",
		"debt-no-issue":   "a.go\tdebt\t-\tWS2-53\n",
		"unsorted":        "b.go\tdebt\tA1\tWS2-53\na.go\tdebt\tA1\tWS2-53\n",
		"duplicate":       "a.go\tdebt\tA1\tWS2-53\na.go\tdebt\tA1\tWS2-53\n",
		"blank-line":      "a.go\tdebt\tA1\tWS2-53\n\nb.go\tdebt\tA1\tWS2-53\n",
	} {
		if _, err := parseRatchet(name, text); !errors.Is(err, errBadRatchet) {
			t.Errorf("%s: err = %v, want errBadRatchet", name, err)
		}
	}
}
