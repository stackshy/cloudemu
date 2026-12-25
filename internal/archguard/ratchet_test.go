package archguard

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// updateRatchets lets a run remove stale ratchet lines. It never adds one: a
// new site is fixed, or its line is written by hand with its issue and
// owner. The driver API golden is the opposite: -update only adds methods.
var updateRatchets = flag.Bool("update", false,
	"remove stale lines from the ratchet files (never adds lines) and add new driver methods to the driver API golden")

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

// allowClasses are the classes that say why a site may stay: the generic
// allow, the server-state classes and the snapshot-coverage classes. Each
// has issue "-" and a reason; each guard accepts only its own classes.
func allowClasses() []string {
	return []string{classAllow, "building-block", "callback", "covered", "derived", "interceptor", "process", "static",
		"transient"}
}

var errBadRatchet = errors.New("bad ratchet line")

// ratchetFiles returns every ratchet file of the package: testdata/*.txt
// except the driver API break list, which has its own format.
func ratchetFiles(t *testing.T) []string {
	t.Helper()

	files, err := filepath.Glob(filepath.Join("testdata", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}

	return slices.DeleteFunc(files, func(f string) bool { return filepath.Base(f) == driverAPIBreaks })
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

	debt := l.Class == classDebt || l.Class == classLock

	switch {
	case l.Path == "" || l.Class == "" || l.Issue == "" || strings.TrimSpace(l.Note) == "":
		return l, fmt.Errorf("%w: every field needs a value; an allow line's note is its reason", errBadRatchet)
	case !debt && !slices.Contains(allowClasses(), l.Class):
		return l, fmt.Errorf("%w: unknown class %q", errBadRatchet, l.Class)
	case !debt && l.Issue != "-":
		return l, fmt.Errorf("%w: a %s line has issue -", errBadRatchet, l.Class)
	case debt && l.Issue == "-":
		return l, fmt.Errorf("%w: a %s line names an open issue", errBadRatchet, l.Class)
	}

	return l, nil
}

// site is one place a rule finds. key is the ratchet path (path, path:Func,
// path:Type.Method, or a package directory); pos is where it is.
type site struct{ key, pos string }

// checkRatchet compares the sites of a rule with testdata/<rule>.txt. A site
// without a line and a line without a site both fail; with -update the stale
// lines are removed. The lines may be debt, lock or allow.
func checkRatchet(t *testing.T, rule string, sites []site) {
	t.Helper()

	checkRatchetClasses(t, rule, sites, classDebt, classLock, classAllow)
}

// checkRatchetClasses is checkRatchet for a rule whose lines use the given
// classes.
func checkRatchetClasses(t *testing.T, rule string, sites []site, classes ...string) {
	t.Helper()

	path := filepath.Join("testdata", rule+".txt")

	lines, err := readRatchet(path)
	if err != nil {
		t.Fatal(err)
	}

	for _, l := range lines {
		if !slices.Contains(classes, l.Class) {
			t.Errorf("%s:%d: class %q is not one of %v", path, l.Line, l.Class, classes)
		}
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
		"process-issue":   "a.go\tprocess\tA1\treason\n",
		"unknown-class":   "a.go\tmaybe\t-\treason\n",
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

// envRatchetBase names the git revision TestGuardRatchetsOnlyShrink compares
// the ratchet files with: in CI, the base branch of the pull request.
const envRatchetBase = "CLOUDEMU_RATCHET_BASE"

// debtLine is one known violation in a ratchet file. site identifies it;
// group is the issue it belongs to (with the class for a ratchet line). A
// moved or renamed site keeps its group.
type debtLine struct {
	site, group, text string
	line              int
}

// shrinkFile is a file of known violations that may only shrink, and how to
// read its debt lines.
type shrinkFile struct {
	path  string // repo-relative, slash-separated
	debts func(name, text string) ([]debtLine, error)
}

// shrinkFiles lists every ratchet file: the archguard ratchets but the driver
// API break list (owner decisions add to it), the snapshot completeness
// ratchet, the snapshot keys without a state row and the listeners without
// auth.
func shrinkFiles(t *testing.T, root string) []shrinkFile {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(root, "internal", "archguard", "testdata", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}

	var out []shrinkFile

	for _, f := range files {
		if filepath.Base(f) == driverAPIBreaks {
			continue
		}

		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, shrinkFile{filepath.ToSlash(rel), ratchetDebts})
	}

	return append(out,
		shrinkFile{"persist/testdata/completeness.txt", ratchetDebts},
		shrinkFile{"cmd/cloudemu/testdata/snapshot_keys_without_row.txt", fieldDebts(" ")},
		shrinkFile{listenerAuthFile, fieldDebts("\t")},
	)
}

// ratchetDebts reads the debt and lock lines of a ratchet file; allow lines
// are reviewed exceptions with a reason, not debt.
func ratchetDebts(name, text string) ([]debtLine, error) {
	lines, err := parseRatchet(name, text)
	if err != nil {
		return nil, err
	}

	var out []debtLine

	for _, l := range lines {
		if l.Class == classDebt || l.Class == classLock {
			out = append(out, debtLine{site: l.Path, group: l.Class + " " + l.Issue, line: l.Line,
				text: strings.Join([]string{l.Path, l.Class, l.Issue, l.Note}, "\t")})
		}
	}

	return out, nil
}

// fieldDebts reads a file whose every line is debt: site<sep>issue<sep>...
func fieldDebts(sep string) func(name, text string) ([]debtLine, error) {
	return func(name, text string) ([]debtLine, error) {
		var out []debtLine

		for i, raw := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
			if raw == "" || strings.HasPrefix(raw, "#") {
				continue
			}

			f := strings.Split(raw, sep)
			if len(f) < 2 || f[0] == "" || f[1] == "" {
				return nil, fmt.Errorf("%s:%d: %w: want site%qissue", name, i+1, errBadRatchet, sep)
			}

			out = append(out, debtLine{site: f[0], group: f[1], text: raw, line: i + 1})
		}

		return out, nil
	}
}

// grownDebt returns the debt lines of head that base does not have, for every
// group whose new lines outnumber the lines head dropped from it. A moved or
// renamed site drops one line and adds one in the same group, so it passes; a
// new violation adds a line and fails.
func grownDebt(base, head []debtLine) []debtLine {
	key := func(l debtLine) string { return l.group + "\x00" + l.site }

	inBase, inHead := map[string]bool{}, map[string]bool{}
	for _, l := range base {
		inBase[key(l)] = true
	}

	for _, l := range head {
		inHead[key(l)] = true
	}

	dropped := map[string]int{}

	for _, l := range base {
		if !inHead[key(l)] {
			dropped[l.group]++
		}
	}

	added := map[string][]debtLine{}

	for _, l := range head {
		if !inBase[key(l)] {
			added[l.group] = append(added[l.group], l)
		}
	}

	var out []debtLine

	for g, ls := range added {
		if len(ls) > dropped[g] {
			out = append(out, ls...)
		}
	}

	slices.SortFunc(out, func(a, b debtLine) int { return a.line - b.line })

	return out
}

// TestGuardRatchetsOnlyShrink compares every ratchet file with the base
// revision in CLOUDEMU_RATCHET_BASE (the Ratchets CI job sets the pull
// request's base branch): a debt or lock line is never added, except for a
// moved or renamed site that keeps its issue, so a new violation cannot pass
// by adding its own line (owner decision 17: ratchets only shrink). A file the
// base does not have starts a new ratchet. Unset, the test skips: the Test
// job's checkout has no history.
func TestGuardRatchetsOnlyShrink(t *testing.T) {
	base := os.Getenv(envRatchetBase)
	if base == "" {
		t.Skipf("%s is not set; the Ratchets CI job compares the ratchet files with the base branch", envRatchetBase)
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", base+"^{commit}").CombinedOutput(); err != nil {
		t.Fatalf("%s=%s is not a commit of this checkout (fetch it, or check out with full history): %v %s", envRatchetBase, base, err, out)
	}

	for _, f := range shrinkFiles(t, root) {
		baseText, ok := gitShow(t, root, base, f.path)
		if !ok {
			continue
		}

		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.path)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}

		baseDebts, err := f.debts(base+":"+f.path, baseText)
		if err != nil {
			t.Fatal(err)
		}

		headDebts, err := f.debts(f.path, string(b))
		if err != nil {
			t.Fatal(err)
		}

		for _, l := range grownDebt(baseDebts, headDebts) {
			t.Errorf("%s:%d: new debt line %q: the %s lines grew compared with %s. Fix the site instead; a ratchet only "+
				"shrinks, and a moved or renamed site keeps its issue", f.path, l.line, l.text, l.group, base)
		}
	}
}

// gitShow returns a file at rev, or false when rev does not have it.
func gitShow(t *testing.T, root, rev, path string) (string, bool) {
	t.Helper()

	if err := exec.Command("git", "-C", root, "cat-file", "-e", rev+":"+path).Run(); err != nil {
		return "", false
	}

	out, err := exec.Command("git", "-C", root, "show", rev+":"+path).Output()
	if err != nil {
		t.Fatalf("git show %s:%s: %v", rev, path, err)
	}

	return string(out), true
}

// TestRatchetsOnlyShrinkCatches proves the shrink rule fails a new debt or
// lock line, an allow line turned into debt and a site moved to another
// issue, and passes a removed line, a renamed or moved site of the same
// issue, a changed owner note and a new allow line, in the ratchet format and
// the site-issue formats.
func TestRatchetsOnlyShrinkCatches(t *testing.T) {
	const base = "a.go:F\tdebt\tA1\tWS-1\nb.go:G\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\n"

	for name, tc := range map[string]struct {
		head string
		want []string // the sites that must be reported
	}{
		"same":          {base, nil},
		"removed":       {"a.go:F\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\n", nil},
		"renamed-func":  {"a.go:F\tdebt\tA1\tWS-1\nb.go:H\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\n", nil},
		"moved-file":    {"a.go:F\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\nd/b.go:G\tdebt\tA1\tWS-1\n", nil},
		"note-changed":  {"a.go:F\tdebt\tA1\tWS-1\nb.go:G\tdebt\tA1\tWS-2\nc.go\tallow\t-\treason\n", nil},
		"new-allow":     {base + "d.go\tallow\t-\treason\n", nil},
		"new-debt":      {base + "d.go:H\tdebt\tA1\tWS-1\n", []string{"d.go:H"}},
		"new-lock":      {base + "d.go:H\tlock\tA1\tWS-1\n", []string{"d.go:H"}},
		"other-issue":   {"a.go:F\tdebt\tA1\tWS-1\nb.go:G\tdebt\tA2\tWS-1\nc.go\tallow\t-\treason\n", []string{"b.go:G"}},
		"allow-to-debt": {"a.go:F\tdebt\tA1\tWS-1\nb.go:G\tdebt\tA1\tWS-1\nc.go\tdebt\tA1\tWS-1\n", []string{"c.go"}},
		"swap-for-two": {"a.go:F\tdebt\tA1\tWS-1\nd.go:H\tdebt\tA1\tWS-1\ne.go:I\tdebt\tA1\tWS-1\n",
			[]string{"d.go:H", "e.go:I"}},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := ratchetDebts("base", base)
			if err != nil {
				t.Fatal(err)
			}

			h, err := ratchetDebts("head", tc.head)
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, l := range grownDebt(b, h) {
				got = append(got, l.site)
			}

			if !slices.Equal(got, tc.want) {
				t.Fatalf("grown = %v, want %v", got, tc.want)
			}
		})
	}

	keys := fieldDebts(" ")

	b, err := keys("base", "aws/a T1\naws/b T1\n")
	if err != nil {
		t.Fatal(err)
	}

	for head, want := range map[string]int{"aws/a T1\n": 0, "aws/a T1\naws/c T1\n": 0, "aws/a T1\naws/b T1\naws/c T1\n": 1} {
		h, err := keys("head", head)
		if err != nil {
			t.Fatal(err)
		}

		if got := len(grownDebt(b, h)); got != want {
			t.Errorf("keys head %q: %d grown, want %d", head, got, want)
		}
	}

	if _, err := fieldDebts("\t")("bad", "gcp_grpc\n"); !errors.Is(err, errBadRatchet) {
		t.Errorf("a line without an issue: err = %v, want errBadRatchet", err)
	}
}
