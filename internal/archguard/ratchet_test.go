package archguard

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// updateRatchets lets a run remove stale ratchet lines and lower the site
// count of a line whose sites were fixed. It never adds a line or raises a
// count: a new site is fixed, or its line is written by hand with its issue
// and owner. The driver API golden is the opposite: -update only adds methods.
var updateRatchets = flag.Bool("update", false,
	"remove stale lines and lower site counts in the ratchet files (never adds) and add new driver methods to the driver API golden")

// ratchetLine is one line of a ratchet file: a known site of a rule, with the
// issue that owns it, a note (the owner commit, or the reason of an allow)
// and the number of sites the key holds.
type ratchetLine struct {
	Path, Class, Issue, Note string
	Count, Line              int
}

const (
	classDebt  = "debt"
	classLock  = "lock"
	classAllow = "allow"
)

// classDrift is a site that predates a rule docs/STRUCTURE.md brings in line
// over time (its section 7). Like an allow line it has issue "-" and a
// reason, but like debt it only shrinks: TestGuardRatchetsOnlyShrink fails a
// new drift line.
const classDrift = "drift"

// classStage is a gate stage line: the note names the function that runs
// the stage for the listener, <dir>.<Func> or <dir>.<Type>.<Method>.
const classStage = "stage"

// allowClasses are the classes that say why a site may stay: the generic
// allow, the server-state classes, the snapshot-coverage classes, the gate
// stage that names its implementation and drift. Each has issue "-" and a
// reason; each guard accepts only its own classes.
func allowClasses() []string {
	return []string{classAllow, "building-block", "callback", "covered", "derived", classDrift, "interceptor", "process",
		classStage, "static", "transient"}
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
// line, sorted, no duplicates, with a fifth field <TAB>N when the key holds N
// sites (N >= 2). A debt or lock line names an issue; an allow line has "-"
// and a reason.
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
	if len(f) != 4 && len(f) != 5 {
		return ratchetLine{}, fmt.Errorf("%w: want path<TAB>class<TAB>issue<TAB>note[<TAB>sites], got %d fields", errBadRatchet, len(f))
	}

	l := ratchetLine{Path: f[0], Class: f[1], Issue: f[2], Note: f[3], Count: 1}

	if len(f) == 5 {
		n, err := strconv.Atoi(f[4])
		if err != nil || n < 2 || strconv.Itoa(n) != f[4] {
			return l, fmt.Errorf("%w: the fifth field is the number of sites the key holds, 2 or more; one site has no "+
				"fifth field", errBadRatchet)
		}

		l.Count = n
	}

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
// path:Type.Method, or a package directory); pos is where it is. A key may
// hold several sites; its line counts them.
type site struct{ key, pos string }

// checkRatchet compares the sites of a rule with testdata/<rule>.txt. A site
// without a line, a key with more sites than its line counts, a line without a
// site and a line that counts more sites than its key holds all fail; with
// -update the stale lines are removed and the counts lowered. The lines may be
// debt, lock or allow.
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

	if *updateRatchets && !slices.Equal(kept, lines) {
		if err := os.WriteFile(path, []byte(formatRatchet(kept)), 0o644); err != nil { //nolint:gosec // a tracked text file
			t.Fatal(err)
		}
	}

	for _, p := range problems {
		t.Error(p)
	}
}

// compareRatchet returns every new site, every key that holds more sites than
// its line counts, every stale line and every line that counts too many
// sites, and the lines that stay when the stale ones are removed and the
// counts lowered.
func compareRatchet(rule string, lines []ratchetLine, sites []site) ([]string, []ratchetLine) {
	listed := map[string]ratchetLine{}
	for _, l := range lines {
		listed[l.Path] = l
	}

	at := map[string][]string{}
	for _, s := range sites {
		at[s.key] = append(at[s.key], s.pos)
	}

	var problems []string

	fix := "fix it"
	if r, ok := ratchetRules()[rule]; ok {
		fix = r
	}

	for _, key := range slices.Sorted(maps.Keys(at)) {
		l, ok := listed[key]

		switch pos := at[key]; {
		case !ok:
			problems = append(problems, fmt.Sprintf("%s: new %s site %s: %s; a ratchet line is only for a site that "+
				"an open issue already owns", pos[0], rule, key, fix))
		case len(pos) > l.Count:
			problems = append(problems, fmt.Sprintf("%s: new %s site in %s: it holds %d sites (%s), testdata/%s.txt:%d "+
				"counts %d: %s; a listed declaration does not cover a new site in it", pos[0], rule, key,
				len(pos), strings.Join(pos, ", "), rule, l.Line, l.Count, fix))
		}
	}

	var kept []ratchetLine

	for _, l := range lines {
		n := len(at[l.Path])

		switch {
		case n == 0:
			problems = append(problems, fmt.Sprintf("testdata/%s.txt:%d: stale line %s: the site is gone, remove the line "+
				"(go test -run . ./internal/archguard -update)", rule, l.Line, l.Path))

			continue
		case n < l.Count:
			problems = append(problems, fmt.Sprintf("testdata/%s.txt:%d: %s holds %d sites, the line counts %d: lower the "+
				"count (go test -run . ./internal/archguard -update)", rule, l.Line, l.Path, n, l.Count))
			l.Count = n
		}

		kept = append(kept, l)
	}

	slices.Sort(problems)

	return problems, kept
}

// ratchetRules says, for a ratchet whose sites carry no reason of their
// own, what the rule is and how to fix a new site. The other ratchets say it
// in the site or keep "fix it".
func ratchetRules() map[string]string {
	return map[string]string{
		"error_as": "a handler reads a provider error through cerrors (contract 1). Return cerrors.NewReason with a " +
			"detail from the provider and read it with cerrors.ReasonOf and cerrors.DetailOf",
		"gate_stages": "every listener runs every gate stage (contract 1). Wire the stage into the listener's gate " +
			"chain and add a stage line naming its function",
		"handler_gate_stages": "a handler runs no gate stage of its own; the listener's gate chain authenticates, " +
			"authorizes, checks the parent and locks and records the audit event (contract 1). Return a cerrors " +
			"code and let the gate and the codec answer",
		"interceptors": "the latency of a driver call is added in one place (contract 1). " +
			"Call the driver and drop the wait",
		"metrics_store": "a monitoring provider keeps metric data in internal/monitoring/metricstore, which bounds it by " +
			"the cloud's retention. Put it there and read it with Query",
		"provider_errors": "a provider error carries a cerrors code and a message, never an HTTP status or a wire " +
			"error name (contract 1). Return cerrors.New(code, msg) and let the wire codec map it",
		"provider_import": "a handler reaches state through a services/*/driver interface or a portable wrapper, " +
			"never a provider package (contract 1). Add the method to the driver interface and call it there",
		"server_state": "state lives only in providers: cmd/, server/, services/, features/ and internal/ hold no " +
			"resource state (contract 1). Move it into the provider and reach it through the driver",
	}
}

func formatRatchet(lines []ratchetLine) string {
	var b strings.Builder

	for _, l := range lines {
		b.WriteString(l.text() + "\n")
	}

	return b.String()
}

// text renders the line as it is in the file.
func (l ratchetLine) text() string {
	f := []string{l.Path, l.Class, l.Issue, l.Note}
	if l.Count > 1 {
		f = append(f, strconv.Itoa(l.Count))
	}

	return strings.Join(f, "\t")
}

// TestRatchetUpdateOnlyRemoves proves a new site fails and stays unlisted, a
// new site in a listed key fails and its count stays, a stale line fails and
// is the only line -update drops, and a fixed site fails until -update lowers
// its count.
func TestRatchetUpdateOnlyRemoves(t *testing.T) {
	lines, err := parseRatchet("r", "a.go\tdebt\tA1\tWS2-53\nb.go\tallow\t-\treason\nd.go\tdebt\tA1\tWS2-53\t3\n"+
		"e.go\tdebt\tA1\tWS2-53\n")
	if err != nil {
		t.Fatal(err)
	}

	problems, kept := compareRatchet("r", lines, []site{
		{"a.go", "a.go:3"}, {"a.go", "a.go:9"}, {"c.go", "c.go:1"}, {"d.go", "d.go:1"}, {"d.go", "d.go:2"}, {"e.go", "e.go:4"},
	})

	want := []string{"a.go:3: new r site in a.go: it holds 2 sites", "c.go:1: new r site c.go", "testdata/r.txt:2: stale line b.go",
		"testdata/r.txt:3: d.go holds 2 sites, the line counts 3"}
	if len(problems) != len(want) {
		t.Fatalf("problems = %q, want %d", problems, len(want))
	}

	for i := range want {
		if !strings.HasPrefix(problems[i], want[i]) {
			t.Errorf("problem %d = %q, want prefix %q", i, problems[i], want[i])
		}
	}

	if got := formatRatchet(kept); got != "a.go\tdebt\tA1\tWS2-53\nd.go\tdebt\tA1\tWS2-53\t2\ne.go\tdebt\tA1\tWS2-53\n" {
		t.Fatalf("kept = %q, want a.go still at one site, d.go lowered to 2 and e.go: -update never adds a site", got)
	}
}

func TestRatchetFormat(t *testing.T) {
	good := "a.go\tallow\t-\tproduct data plane\nb.go\tdebt\tA1\tWS2-53\nc.go\tdebt\tA1\tWS2-53\t12\n"

	lines, err := parseRatchet("good", good)
	if err != nil || len(lines) != 3 || lines[1].Issue != "A1" || lines[1].Line != 2 || lines[1].Count != 1 || lines[2].Count != 12 {
		t.Fatalf("parse good = %+v, %v", lines, err)
	}

	if got := formatRatchet(lines); got != good {
		t.Fatalf("format = %q, want %q", got, good)
	}

	if lines, err := parseRatchet("empty", ""); err != nil || len(lines) != 0 {
		t.Fatalf("parse empty = %+v, %v", lines, err)
	}

	for name, text := range map[string]string{
		"three-fields":    "a.go\tdebt\tA1\n",
		"six-fields":      "a.go\tdebt\tA1\tWS2-53\t2\tx\n",
		"count-one":       "a.go\tdebt\tA1\tWS2-53\t1\n",
		"count-zero":      "a.go\tdebt\tA1\tWS2-53\t0\n",
		"count-padded":    "a.go\tdebt\tA1\tWS2-53\t02\n",
		"count-text":      "a.go\tdebt\tA1\tWS2-53\tmany\n",
		"allow-no-reason": "a.go\tallow\t-\t \n",
		"allow-issue":     "a.go\tallow\tA1\treason\n",
		"process-issue":   "a.go\tprocess\tA1\treason\n",
		"drift-issue":     "a.go\tdrift\tA1\treason\n",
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

// debtLine is one line of a file that only shrinks. site identifies it;
// group is the issue it belongs to (with the class for a ratchet line, and
// the file for a line with issue "-");
// class is the ratchet class ("" in the site-issue formats); count is the
// number of sites the line covers. A moved or renamed site keeps its group.
type debtLine struct {
	site, group, class, text string
	line, count              int
}

// shrinkFile is a file of known violations that may only shrink, and how to
// read its debt lines.
type shrinkFile struct {
	path  string // repo-relative, slash-separated
	debts func(name, text string) ([]debtLine, error)
}

// shrinkFiles lists every ratchet file: the archguard ratchets but the driver
// API break list (owner decisions add to it), the snapshot completeness
// ratchet, the snapshot keys without a state row, the listeners without auth
// and the known catch-alls.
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
		shrinkFile{"persist/testdata/encode_determinism.txt", ratchetDebts},
		shrinkFile{"cmd/cloudemu/testdata/snapshot_keys_without_row.txt", fieldDebts(" ")},
		shrinkFile{listenerAuthFile, fieldDebts("\t")},
		shrinkFile{servetest.CatchAllFile, fieldDebts("\t")},
	)
}

// ratchetDebts reads every line of a ratchet file, whatever its class: a new
// allow line lets a site stay as surely as a new debt line, so both only
// shrink. Lines are grouped by class and issue, and a line with issue "-"
// also by its file: a fixed allow site must not pay for a new one in another
// file or layer.
func ratchetDebts(name, text string) ([]debtLine, error) {
	lines, err := parseRatchet(name, text)
	if err != nil {
		return nil, err
	}

	out := make([]debtLine, 0, len(lines))

	for _, l := range lines {
		group := l.Class + " " + l.Issue
		if l.Issue == "-" {
			group += " " + siteFile(l.Path)
		}

		out = append(out, debtLine{site: l.Path, group: group, class: l.Class, line: l.Line, count: l.Count, text: l.text()})
	}

	return out, nil
}

// siteFile is the file of a ratchet key: the path of a path:Func key, a file
// key itself, and the package directory of a <dir>.<Type>.<field> or package
// directory key.
func siteFile(key string) string {
	if p, _, ok := strings.Cut(key, ":"); ok {
		return p
	}

	if strings.HasSuffix(key, ".go") {
		return key
	}

	slash := strings.LastIndex(key, "/") + 1
	pkg, _, _ := strings.Cut(key[slash:], ".")

	return key[:slash] + pkg
}

// ownerAllowSection is the docs/architecture.md section whose table lists the
// lines the owner added to an owner-edited allow-list.
const ownerAllowSection = "Owner-edited allow lines"

// ownerAllowLists maps each ratchet file whose rule keeps an owner-edited
// allow-list to the classes of that list: the classes that file needs for
// sites that are right as they are (a transient cache, the function that runs
// a gate stage). Its guard row in docs/architecture.md says so. A new line of
// such a class still fails TestGuardRatchetsOnlyShrink until the owner adds
// its row to the "Owner-edited allow lines" table.
func ownerAllowLists() map[string][]string {
	return map[string][]string{
		"internal/archguard/testdata/driver_import.txt":     {classAllow},
		"internal/archguard/testdata/gate_stages.txt":       {classStage},
		"internal/archguard/testdata/handler_calls.txt":     {classAllow},
		"internal/archguard/testdata/provider_http.txt":     {classAllow},
		"internal/archguard/testdata/server_state.txt":      {"building-block", "interceptor", "process", "static"},
		"internal/archguard/testdata/snapshot_coverage.txt": {"callback", "covered", "derived", "static", "transient"},
	}
}

// ownerAllowRows reads the "Owner-edited allow lines" table of doc, a
// revision of docs/architecture.md: file, key and class of each line the
// owner approved. A revision without the section approves nothing.
func ownerAllowRows(doc string) (map[[3]string]bool, error) {
	out := map[[3]string]bool{}

	if !slices.Contains(strings.Split(doc, "\n"), "## "+ownerAllowSection) {
		return out, nil
	}

	rows, err := servetest.ParseArchitectureTable(doc, ownerAllowSection, "File", "Key", "Class", "Owner decision")
	if err != nil {
		return nil, err
	}

	for _, r := range rows {
		out[[3]string{unquote(r[0]), unquote(r[1]), unquote(r[2])}] = true
	}

	return out, nil
}

func unquote(cell string) string { return strings.Trim(cell, "`") }

// unapproved returns the grown lines of file that no owner row approves: a
// line passes only when its class is in the file's owner-edited allow-list
// and the table has a row with its file, key and class.
func unapproved(file string, grown []debtLine, rows map[[3]string]bool) []debtLine {
	return slices.DeleteFunc(slices.Clone(grown), func(l debtLine) bool {
		return slices.Contains(ownerAllowLists()[file], l.class) && rows[[3]string{file, l.site, l.class}]
	})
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

			out = append(out, debtLine{site: f[0], group: f[1], text: raw, line: i + 1, count: 1})
		}

		return out, nil
	}
}

// grownDebt returns the debt lines of head that are new or count more sites
// than in base, for every group whose added sites outnumber the sites head
// dropped from it (removed lines and lowered counts). A moved or renamed site
// drops one line and adds one in the same group, so it passes; a new
// violation, as a new line or as a higher count on a listed line, fails.
//
// An allow-class line whose package or file moved to another directory keeps
// its approval: see takeMoved. moved is nil where nothing can have moved.
func grownDebt(base, head []debtLine, moved func(from, to string) bool) []debtLine {
	key := func(l debtLine) string { return l.group + "\x00" + l.site }

	inBase, inHead := map[string]int{}, map[string]int{}
	for _, l := range base {
		inBase[key(l)] = l.count
	}

	for _, l := range head {
		inHead[key(l)] = l.count
	}

	takeMoved(base, head, moved, func(from, to debtLine) { inBase[key(to)] = from.count })

	dropped, added := map[string]int{}, map[string]int{}

	for _, l := range base {
		if n := inHead[key(l)]; n < l.count {
			dropped[l.group] += l.count - n
		}
	}

	grown := map[string][]debtLine{}

	for _, l := range head {
		if n := inBase[key(l)]; l.count > n {
			added[l.group] += l.count - n
			grown[l.group] = append(grown[l.group], l)
		}
	}

	var out []debtLine

	for g, ls := range grown {
		if added[g] > dropped[g] {
			out = append(out, ls...)
		}
	}

	slices.SortFunc(out, func(a, b debtLine) int { return a.line - b.line })

	return out
}

// takeMoved calls pay for each allow-class line of head that base has under
// another directory: the same class, the same site (moveKey) and a base line
// that head no longer has, when moved reports that the place itself moved.
// Each base line pays for one head line. Debt and lock lines need no such
// rule: their group is the issue, not the file.
func takeMoved(base, head []debtLine, moved func(from, to string) bool, pay func(from, to debtLine)) {
	if moved == nil {
		return
	}

	id := func(l debtLine) string { return l.class + "\x00" + l.site }

	inBase, inHead := map[string]bool{}, map[string]bool{}
	for _, l := range base {
		inBase[id(l)] = true
	}

	for _, l := range head {
		inHead[id(l)] = true
	}

	gone := map[string]debtLine{}

	for _, l := range base {
		if slices.Contains(allowClasses(), l.class) && !inHead[id(l)] {
			gone[l.class+"\x00"+moveKey(l.site)] = l
		}
	}

	for _, l := range head {
		k := l.class + "\x00" + moveKey(l.site)

		from, ok := gone[k]
		if !ok || inBase[id(l)] || !moved(siteFile(from.site), siteFile(l.site)) {
			continue
		}

		delete(gone, k)
		pay(from, l)
	}
}

// moveKey is a ratchet key without the directories above its package:
// <pkg>.<Type>.<field>, <pkg>/<file>.go:<Func> or <pkg>. It is what a moved
// package or file keeps.
func moveKey(key string) string {
	place := siteFile(key)

	dir := strings.LastIndex(place, "/")
	if strings.HasSuffix(place, ".go") && dir >= 0 {
		dir = strings.LastIndex(place[:dir], "/")
	}

	return key[dir+1:]
}

// ratchetRev is one revision of a ratchet file: its name in messages, its
// text, and the text of docs/architecture.md at that revision, which only the
// base revision needs.
type ratchetRev struct{ name, ratchet, doc string }

// shrinkViolations returns the lines of a ratchet file that grew from base
// to head and that no owner row approves. Only the base revision's rows
// count: a row approves a line once it is on the base branch, so a pull
// request cannot approve its own line. moved is as in grownDebt.
func shrinkViolations(f shrinkFile, base, head ratchetRev, moved func(from, to string) bool) ([]debtLine, error) {
	baseDebts, err := f.debts(base.name, base.ratchet)
	if err != nil {
		return nil, err
	}

	headDebts, err := f.debts(head.name, head.ratchet)
	if err != nil {
		return nil, err
	}

	approved, err := ownerAllowRows(base.doc)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", base.name, err)
	}

	return unapproved(f.path, grownDebt(baseDebts, headDebts, moved), approved), nil
}

// TestGuardRatchetsOnlyShrink compares every ratchet file with the base
// revision in CLOUDEMU_RATCHET_BASE (the Ratchets CI job sets the pull
// request's base branch): a line of any class is never added and its site
// count never raised, except for a moved or renamed site that keeps its class
// and issue (and, for an allow-class line, its file, or its package and name
// when the file or package itself moved), so a new violation
// cannot pass by adding its own line, allow lines included, or counting
// itself into a listed declaration (owner decision 17: ratchets only
// shrink). The one exception is a line of an owner-edited allow-list whose
// row is in the base revision's docs/architecture.md. A file the base does
// not have starts a new ratchet. Unset, the test skips:
// the Test job's checkout has no history.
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

	baseDoc, _ := gitShow(t, root, base, servetest.ArchitectureDoc)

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

		grown, err := shrinkViolations(f, ratchetRev{base + ":" + f.path, baseText, baseDoc},
			ratchetRev{name: f.path, ratchet: string(b)}, movedSince(root, base))
		if err != nil {
			t.Fatal(err)
		}

		for _, l := range grown {
			t.Errorf("%s:%d: new line or higher site count %q: the %s lines grew compared with %s. Fix the site "+
				"instead; a ratchet only shrinks, allow lines included, a moved or renamed site keeps its class and "+
				"issue, and an allow-class site stays in its file unless the whole file or package moved. A line of an owner-edited allow-list passes once "+
				"its row in %q of %s is on the base branch",
				f.path, l.line, l.text, l.group, base, ownerAllowSection, servetest.ArchitectureDoc)
		}
	}
}

// movedSince reports whether a file or package directory moved since base:
// from is gone from the checkout, and base does not have to yet. A line that
// goes from one place to another that both stay is a new site, not a move.
func movedSince(root, base string) func(from, to string) bool {
	return func(from, to string) bool {
		if exec.Command("git", "-C", root, "cat-file", "-e", base+":"+to).Run() == nil {
			return false
		}

		path := filepath.Join(root, filepath.FromSlash(from))
		if !strings.HasSuffix(from, ".go") {
			path = filepath.Join(path, "*.go")
		}

		left, err := filepath.Glob(path)

		return err == nil && len(left) == 0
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

// TestRatchetsOnlyShrinkCatches proves the shrink rule fails a new line of
// any class (debt, lock, drift, allow or a guard's own class), a raised site
// count, an allow line turned into debt, a debt line turned into an allow
// line, a site moved to another issue, an allow-class line moved to another
// file and an owner row that only the head has, and passes a removed line, a
// lowered count, a renamed or moved debt site of the same class and issue, an
// allow-class site renamed within its file, a changed note and an owner row
// on the base, in the ratchet format and the site-issue formats.
func TestRatchetsOnlyShrinkCatches(t *testing.T) {
	// Even when every place counts as moved, only a line that keeps its
	// package and name is a move.
	anyMove := func(string, string) bool { return true }

	const base = "a.go:F\tdebt\tA1\tWS-1\nb.go:G\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\nm.go\tdrift\t-\treason\n" +
		"n.go:N\tdebt\tA2\tWS-2\t3\np.go:P\tallow\t-\treason\ns/x.T.f\ttransient\t-\treason\n"

	for name, tc := range map[string]struct {
		head string
		want []string // the sites that must be reported
	}{
		"same":          {base, nil},
		"removed":       {strings.Replace(base, "b.go:G\tdebt\tA1\tWS-1\n", "", 1), nil},
		"renamed-func":  {strings.Replace(base, "b.go:G", "b.go:H", 1), nil},
		"moved-file":    {strings.Replace(base, "b.go:G\tdebt\tA1\tWS-1\n", "", 1) + "d/b.go:G\tdebt\tA1\tWS-1\n", nil},
		"note-changed":  {strings.Replace(base, "b.go:G\tdebt\tA1\tWS-1", "b.go:G\tdebt\tA1\tWS-2", 1), nil},
		"new-allow":     {base + "d.go\tallow\t-\treason\n", []string{"d.go"}},
		"new-transient": {base + "e.go\ttransient\t-\treason\n", []string{"e.go"}},
		"moved-allow":   {strings.Replace(base, "c.go\tallow", "d/c.go\tallow", 1), []string{"d/c.go"}},
		"allow-renamed": {strings.Replace(base, "p.go:P", "p.go:Q", 1), nil},
		"allow-to-file": {strings.Replace(base, "p.go:P", "q.go:P", 1), []string{"q.go:P"}},
		"allow-swapped": {strings.Replace(base, "c.go\tallow\t-\treason\n", "", 1) + "d.go:H\tallow\t-\treason\n", []string{"d.go:H"}},
		"field-renamed": {strings.Replace(base, "s/x.T.f", "s/x.U.g", 1), nil},
		"field-to-pkg":  {strings.Replace(base, "s/x.T.f", "s/y.T.f", 1), []string{"s/y.T.f"}},
		"reason-edited": {strings.Replace(base, "c.go\tallow\t-\treason", "c.go\tallow\t-\tother reason", 1), nil},
		"debt-to-allow": {strings.Replace(base, "b.go:G\tdebt\tA1\tWS-1", "b.go:G\tallow\t-\treason", 1), []string{"b.go:G"}},
		"lower-count":   {strings.Replace(base, "WS-2\t3", "WS-2\t2", 1), nil},
		"count-to-one":  {strings.Replace(base, "WS-2\t3", "WS-2", 1), nil},
		"new-debt":      {base + "d.go:H\tdebt\tA1\tWS-1\n", []string{"d.go:H"}},
		"new-lock":      {base + "d.go:H\tlock\tA1\tWS-1\n", []string{"d.go:H"}},
		"new-drift":     {base + "o.go\tdrift\t-\treason\n", []string{"o.go"}},
		"raised-count":  {strings.Replace(base, "WS-2\t3", "WS-2\t4", 1), []string{"n.go:N"}},
		"counted-in":    {strings.Replace(base, "a.go:F\tdebt\tA1\tWS-1", "a.go:F\tdebt\tA1\tWS-1\t2", 1), []string{"a.go:F"}},
		"other-issue":   {strings.Replace(base, "b.go:G\tdebt\tA1", "b.go:G\tdebt\tA3", 1), []string{"b.go:G"}},
		"allow-to-debt": {strings.Replace(base, "c.go\tallow\t-\treason", "c.go\tdebt\tA1\tWS-1", 1), []string{"c.go"}},
		"swap-for-two": {"a.go:F\tdebt\tA1\tWS-1\nc.go\tallow\t-\treason\nd.go:H\tdebt\tA1\tWS-1\ne.go:I\tdebt\tA1\tWS-1\n" +
			"m.go\tdrift\t-\treason\nn.go:N\tdebt\tA2\tWS-2\t3\np.go:P\tallow\t-\treason\ns/x.T.f\ttransient\t-\treason\n",
			[]string{"d.go:H", "e.go:I"}},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := ratchetDebts("base", base)
			if err != nil {
				t.Fatal(err)
			}

			lines := strings.Split(strings.TrimSuffix(tc.head, "\n"), "\n")
			slices.Sort(lines)

			h, err := ratchetDebts("head", strings.Join(lines, "\n")+"\n")
			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, l := range grownDebt(b, h, anyMove) {
				got = append(got, l.site)
			}

			slices.Sort(got)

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

		if got := len(grownDebt(b, h, anyMove)); got != want {
			t.Errorf("keys head %q: %d grown, want %d", head, got, want)
		}
	}

	if _, err := fieldDebts("\t")("bad", "gcp_grpc\n"); !errors.Is(err, errBadRatchet) {
		t.Errorf("a line without an issue: err = %v, want errBadRatchet", err)
	}

	ownerRowsCount(t)
}

// TestRatchetsFollowMovedPackage proves an allow-class line passes when its
// package or file moved to another directory, and fails when it is a copy
// (the old line or the old place is still there), when it changed its class
// or its site, when the new place was already on the base, and when one base
// line would pay for two.
func TestRatchetsFollowMovedPackage(t *testing.T) {
	const (
		field = "services/a/math.Eval.memo\tbuilding-block\t-\treason\n"
		fn    = "server/x/one/h.go:New\tprocess\t-\treason\n"
	)

	for name, tc := range map[string]struct {
		base, head string
		stays      string // a place of the base that the head still has
		onBase     string // a new place that the base already has
		want       []string
	}{
		"moved-package": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n"},
		"moved-file":    {base: fn, head: "server/y/one/h.go:New\tprocess\t-\treason\n"},
		"copy": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" + field, stays: "services/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"line-gone-package-stays": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n", stays: "services/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"into-existing-package": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n", onBase: "internal/a/math",
			want: []string{"internal/a/math.Eval.memo"}},
		"other-class": {base: field, head: "internal/a/math.Eval.memo\tprocess\t-\treason\n", want: []string{"internal/a/math.Eval.memo"}},
		"to-debt":     {base: field, head: "internal/a/math.Eval.memo\tdebt\tA1\tWS-1\n", want: []string{"internal/a/math.Eval.memo"}},
		"from-debt": {base: "services/a/math.Eval.memo\tdebt\tA1\tWS-1\n", head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n",
			want: []string{"internal/a/math.Eval.memo"}},
		"other-field":   {base: field, head: "internal/a/math.Eval.more\tbuilding-block\t-\treason\n", want: []string{"internal/a/math.Eval.more"}},
		"other-package": {base: field, head: "internal/a/calc.Eval.memo\tbuilding-block\t-\treason\n", want: []string{"internal/a/calc.Eval.memo"}},
		"other-file":    {base: fn, head: "server/y/one/i.go:New\tprocess\t-\treason\n", want: []string{"server/y/one/i.go:New"}},
		"higher-count": {base: fn, head: "server/y/one/h.go:New\tprocess\t-\treason\t2\n",
			want: []string{"server/y/one/h.go:New"}},
		"moved-and-new-field": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" +
			"internal/a/math.Eval.more\tbuilding-block\t-\treason\n", want: []string{"internal/a/math.Eval.more"}},
		"one-line-pays-once": {base: field, head: "internal/a/math.Eval.memo\tbuilding-block\t-\treason\n" +
			"internal/b/math.Eval.memo\tbuilding-block\t-\treason\n", want: []string{"internal/b/math.Eval.memo"}},
	} {
		t.Run(name, func(t *testing.T) {
			moved := func(from, to string) bool { return from != tc.stays && to != tc.onBase }

			got, err := shrinkViolations(shrinkFile{"r.txt", ratchetDebts}, ratchetRev{"base", tc.base, ""},
				ratchetRev{"head", tc.head, ""}, moved)
			if err != nil {
				t.Fatal(err)
			}

			var sites []string
			for _, l := range got {
				sites = append(sites, l.site)
			}

			if !slices.Equal(sites, tc.want) {
				t.Fatalf("new lines = %v, want %v", sites, tc.want)
			}
		})
	}
}

// TestMovedSince proves a package or file counts as moved only when its old
// place is gone from the checkout and its new place was not on the base.
func TestMovedSince(t *testing.T) {
	root := t.TempDir()

	git := func(args ...string) {
		t.Helper()

		args = append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	write := func(path string) {
		t.Helper()

		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil { //nolint:gosec // a test directory
			t.Fatal(err)
		}

		if err := os.WriteFile(full, []byte("package p\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-q")

	for _, f := range []string{"old/math/eval.go", "old/kept/eval.go", "new/kept/eval.go"} {
		write(f)
		git("add", f)
	}

	git("commit", "-q", "-m", "base")
	git("mv", "old/math", "new/math")
	write("new/copy/eval.go")

	moved := movedSince(root, "HEAD")

	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"old/math", "new/math", true},
		{"old/math/eval.go", "new/math/eval.go", true},
		{"old/kept", "new/copy", false},                 // the old package is still there
		{"old/kept/eval.go", "new/copy/eval.go", false}, // so is the old file
		{"old/math", "new/kept", false},                 // the new package was on the base
	} {
		if got := moved(tc.from, tc.to); got != tc.want {
			t.Errorf("moved(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}

// ownerRowsCount proves an owner row approves a new line of an owner-edited
// allow-list only once the base revision has it: a pull request that adds
// the line and its row together fails.
func ownerRowsCount(t *testing.T) {
	t.Helper()

	const (
		file = "internal/archguard/testdata/server_state.txt"
		head = "server/aws/sqs.Handler.cache\tstatic\t-\treason\n"
	)

	table := "## " + ownerAllowSection + "\n\n| File | Key | Class | Owner decision |\n|---|---|---|---|\n"
	withRow := table + "| `" + file + "` | `server/aws/sqs.Handler.cache` | `static` | OD-99 |\n"

	for name, tc := range map[string]struct {
		baseDoc, headDoc string
		want             int
	}{
		"row-in-head-only":     {table, withRow, 1},
		"row-on-base":          {withRow, withRow, 0},
		"base-without-section": {"# Architecture\n", withRow, 1},
	} {
		got, err := shrinkViolations(shrinkFile{file, ratchetDebts}, ratchetRev{"base", "", tc.baseDoc}, ratchetRev{"head", head, tc.headDoc}, nil)
		if err != nil {
			t.Fatal(err)
		}

		if len(got) != tc.want {
			t.Errorf("%s: %d lines fail, want %d", name, len(got), tc.want)
		}
	}
}

// TestOwnerAllowListApproval proves a new line of an owner-edited allow-list
// passes only with its row, and that a row approves no other file, key or
// class.
func TestOwnerAllowListApproval(t *testing.T) {
	const file = "internal/archguard/testdata/snapshot_coverage.txt"

	grown := []debtLine{
		{site: "providers/aws/x.Mock.cache", class: "transient"},
		{site: "providers/aws/x.Mock.other", class: "transient"},
		{site: "providers/aws/x.Mock.ops", class: classDebt},
		{site: "providers/aws/x.Mock.stage", class: classStage},
	}
	rows := map[[3]string]bool{
		{file, "providers/aws/x.Mock.cache", "transient"}: true,
		{file, "providers/aws/x.Mock.ops", classDebt}:     true,
		{file, "providers/aws/x.Mock.stage", classStage}:  true,
	}

	var got []string
	for _, l := range unapproved(file, grown, rows) {
		got = append(got, l.site)
	}

	if want := []string{"providers/aws/x.Mock.other", "providers/aws/x.Mock.ops", "providers/aws/x.Mock.stage"}; !slices.Equal(got, want) {
		t.Errorf("unapproved = %v, want %v", got, want)
	}

	if got := unapproved("internal/archguard/testdata/clock.txt", grown[:1], map[[3]string]bool{
		{"internal/archguard/testdata/clock.txt", "providers/aws/x.Mock.cache", "transient"}: true,
	}); len(got) != 1 {
		t.Errorf("a row for a file with no owner-edited allow-list approved %v", got)
	}
}

// ownerAllowMarker starts the sentence of a guard row that documents its
// owner-edited allow-list: "Owner-edited allow-list: `a`, `b`."
var ownerAllowMarker = regexp.MustCompile("Owner-edited allow-list: ([^.]*)\\.") //nolint:gochecknoglobals // a compiled pattern

// TestOwnerAllowListsDocumented keeps ownerAllowLists and docs/architecture.md
// in step: a guard row that names a listed file documents its classes in an
// "Owner-edited allow-list:" sentence, no other row has one, and every row of
// the "Owner-edited allow lines" table names a listed file and class, a line
// of that class in the file and the owner's decision.
func TestOwnerAllowListsDocumented(t *testing.T) {
	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	guards, err := servetest.ArchitectureTable("Rules and guards", "Guard", "Rule", "File", "Added by")
	if err != nil {
		t.Fatal(err)
	}

	lists := ownerAllowLists()
	documented := map[string]bool{}

	for _, g := range guards {
		var named []string

		for file := range lists {
			if strings.Contains(g[1], "testdata/"+filepath.Base(file)) {
				named = append(named, file)
			}
		}

		var classes []string
		if m := ownerAllowMarker.FindStringSubmatch(g[1]); m != nil {
			classes = strings.FieldsFunc(strings.NewReplacer("`", "", " and ", ",").Replace(m[1]),
				func(r rune) bool { return r == ',' || r == ' ' })
		}

		switch {
		case len(named) == 0 && classes == nil:
		case len(named) != 1 || !slices.Equal(classes, lists[named[0]]):
			t.Errorf("guard row %s: names %v of ownerAllowLists and documents the classes %v: want one file and its classes",
				g[0], named, classes)
		default:
			documented[named[0]] = true
		}
	}

	for file := range lists {
		if !documented[file] {
			t.Errorf("%s: no guard row documents its owner-edited allow-list", file)
		}
	}

	rows, err := servetest.ArchitectureTable(ownerAllowSection, "File", "Key", "Class", "Owner decision")
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range rows {
		file, key, class := unquote(r[0]), unquote(r[1]), unquote(r[2])
		if !slices.Contains(lists[file], class) || strings.TrimSpace(r[3]) == "" {
			t.Errorf("%q row %v: want a file and class of ownerAllowLists and the owner decision", ownerAllowSection, r)

			continue
		}

		lines, err := readRatchet(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}

		if !slices.ContainsFunc(lines, func(l ratchetLine) bool { return l.Path == key && l.Class == class }) {
			t.Errorf("%q row %v: %s has no %s line %s; remove the row", ownerAllowSection, r, file, class, key)
		}
	}
}
