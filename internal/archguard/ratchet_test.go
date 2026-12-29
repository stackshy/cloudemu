package archguard

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path"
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

// classDrift is a site that predates a rule docs/architecture.md brings in line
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
			all := ""
			if len(pos) > 1 {
				all = fmt.Sprintf(" with %d sites (%s)", len(pos), byFile(pos))
			}

			problems = append(problems, fmt.Sprintf("%s: new %s site %s%s: %s; a ratchet line is only for a site that "+
				"an open issue already owns", pos[0], rule, key, all, fix))
		case len(pos) > l.Count:
			where := pos[0]
			if !strings.Contains(key, ".go") {
				where = key // a package or type: the first site is hardly the new one
			}

			problems = append(problems, fmt.Sprintf("%s: new %s site in %s: it holds %d sites (%s), testdata/%s.txt:%d "+
				"counts %d: %s; a listed declaration does not cover a new site in it", where, rule, key,
				len(pos), byFile(pos), rule, l.Line, l.Count, fix))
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

// byFile joins positions as path:3,9: the sites of one file share its path,
// so the list of a whole package stays readable.
func byFile(pos []string) string {
	var out []string

	last := ""

	for _, p := range pos {
		file, line, _ := strings.Cut(p, ":")
		if file == last {
			out[len(out)-1] += "," + line

			continue
		}

		out, last = append(out, p), file
	}

	return strings.Join(out, " ")
}

// ratchetRules says, for a ratchet whose sites carry no reason of their
// own, what the rule is and how to fix a new site. The other ratchets say it
// in the site or keep "fix it".
func ratchetRules() map[string]string {
	return map[string]string{
		"chain_operations": "an operation a handler calls is declared in a services/*/driver interface, not in one of " +
			"the handler. Add it to the driver interface and use that",
		"error_as": "a handler reads a provider error through cerrors. Return cerrors.NewReason with a " +
			"detail from the provider and read it with cerrors.ReasonOf and cerrors.DetailOf",
		"gate_stages": "every listener runs every gate stage. Wire the stage into the listener's gate " +
			"chain and add a stage line naming its function",
		"handler_gate_stages": "a handler runs no gate stage of its own; the listener's gate chain authenticates, " +
			"authorizes, checks the parent and locks and records the audit event. Return a cerrors " +
			"code and let the gate and the codec answer",
		"handler_rules": "a handler only decodes the request, calls the driver and encodes the reply. A new " +
			"check, not-found or conflict answer, or default value in it is a rule of the service. Move it into " +
			"providers/<cloud>/<svc>: return cerrors.New(code, msg) there, and let the handler write the driver's error " +
			"with the codec's error mapper. The count is per package, so renaming or splitting a file does not change it; " +
			"your diff shows which of the listed lines is new",
		"interceptors": "the latency of a driver call is added in one place. " +
			"Call the driver and drop the wait",
		"metrics_store": "a monitoring provider keeps metric data in internal/monitoring/metricstore, which bounds it by " +
			"the cloud's retention. Put it there and read it with Query",
		"provider_errors": "a provider error carries a cerrors code and a message, never an HTTP status or a wire " +
			"error name. Return cerrors.New(code, msg) and let the wire codec map it",
		"provider_import": "a handler reaches state through a services/*/driver interface, " +
			"never a provider package. Add the method to the driver interface and call it there",
		"server_state": "state lives only in providers: cmd/, server/, services/, features/ and internal/ hold no " +
			"resource state. Move it into the provider and reach it through the driver",
		"server_stored_fields": "this type is state that still sits outside the providers, and it may not grow. " +
			"Move the new field, with the state it belongs to, into providers/<cloud>/<svc> and reach it through a " +
			"services/<svc>/driver method",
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

// debtLine is one line of a file that only shrinks. site identifies it;
// group is the issue it belongs to (with the class for a ratchet line);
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

// shrinkFiles lists every ratchet file: the archguard ratchets, the driver
// API break list (only the owner adds to it), the snapshot completeness
// ratchet, the services without a Terraform fixture, the listeners without
// auth and the known catch-alls.
func shrinkFiles(t *testing.T, root string) []shrinkFile {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(root, "internal", "archguard", "testdata", "*.txt"))
	if err != nil {
		t.Fatal(err)
	}

	var out []shrinkFile

	for _, f := range files {
		out = append(out, archguardRatchet(filepath.Base(f)))
	}

	return append(out, ratchetsElsewhere()...)
}

// archguardData is the directory of the archguard ratchets.
const archguardData = "internal/archguard/testdata"

// archguardRatchet is the ratchet file name of archguardData.
func archguardRatchet(name string) shrinkFile {
	if name == driverAPIBreaks {
		return shrinkFile{driverBreaksFile, breakDebts}
	}

	return shrinkFile{path.Join(archguardData, name), ratchetDebts}
}

// ratchetsElsewhere lists the ratchet files outside archguardData.
func ratchetsElsewhere() []shrinkFile {
	return []shrinkFile{
		{"persist/testdata/completeness.txt", ratchetDebts},
		{"contrib/terraform/testdata/services_without_fixture.txt", ratchetDebts},
		{listenerAuthFile, fieldDebts("\t")},
		{servetest.CatchAllFile, fieldDebts("\t")},
	}
}

// ratchetDebts reads every line of a ratchet file, whatever its class: a new
// allow line lets a site stay as surely as a new debt line, so both only
// shrink. Lines are grouped by class and issue.
func ratchetDebts(name, text string) ([]debtLine, error) {
	lines, err := parseRatchet(name, text)
	if err != nil {
		return nil, err
	}

	out := make([]debtLine, 0, len(lines))

	for _, l := range lines {
		out = append(out, debtLine{site: l.Path, group: l.Class + " " + l.Issue, class: l.Class, line: l.Line, count: l.Count, text: l.text()})
	}

	return out, nil
}

// ownerAllowSection is the internal/archguard/RULES.md section whose table lists the
// lines the owner added to an owner-edited allow-list.
const ownerAllowSection = "Owner-edited allow lines"

// ownerAllowLists maps each ratchet file whose rule keeps an owner-edited
// allow-list to the classes of that list: the classes that file needs for
// sites that are right as they are (a transient cache, the function that runs
// a gate stage). Its guard row in internal/archguard/RULES.md says so. A new line of
// such a class still fails TestGuardRatchetsOnlyShrink until the owner adds
// its row to the "Owner-edited allow lines" table.
func ownerAllowLists() map[string][]string {
	return map[string][]string{
		driverBreaksFile: {classBreak},
		"internal/archguard/testdata/driver_import.txt":       {classAllow},
		"internal/archguard/testdata/driver_ops_unserved.txt": {classAllow},
		"internal/archguard/testdata/gate_stages.txt":         {classStage},
		"internal/archguard/testdata/handler_calls.txt":       {classAllow},
		"internal/archguard/testdata/provider_http.txt":       {classAllow},
		"internal/archguard/testdata/server_state.txt":        {"building-block", "interceptor", "process", "static"},
		"internal/archguard/testdata/snapshot_coverage.txt":   {"callback", "covered", "derived", "static", "transient"},
	}
}

// ownerAllowRows reads the "Owner-edited allow lines" table of doc, a
// revision of internal/archguard/RULES.md: file, key and class of each line the
// owner approved. A revision without the section approves nothing.
func ownerAllowRows(doc string) (map[[3]string]bool, error) {
	out := map[[3]string]bool{}

	if !slices.Contains(strings.Split(doc, "\n"), "## "+ownerAllowSection) {
		return out, nil
	}

	rows, err := servetest.ParseRulesTable(doc, ownerAllowSection, "File", "Key", "Class", "Owner decision")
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

// grownDebt returns the lines of head that are new or count more sites than
// in base and that nothing pays for.
//
// Debt and lock lines pay within their group, the issue: a group's added
// sites are new only when they outnumber the sites head dropped from it
// (removed lines and lowered counts), so a moved or renamed site passes.
//
// An allow-class line is an approval of one site, so a dropped line pays only
// for the line of that same site after a move or a rename: see payApproved.
func grownDebt(base, head []debtLine, was siteHistory) []debtLine {
	key := func(l debtLine) string { return l.group + "\x00" + l.site }

	inBase, inHead := map[string]int{}, map[string]int{}
	for _, l := range base {
		inBase[key(l)] = l.count
	}

	for _, l := range head {
		inHead[key(l)] = l.count
	}

	payApproved(base, head, was, func(from, to debtLine) { inBase[key(to)] = from.count })

	dropped, added := map[string]int{}, map[string]int{}

	for _, l := range base {
		if n := inHead[key(l)]; n < l.count && !isApproval(l) {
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

// ratchetRev is one revision of a ratchet file: its name in messages, its
// text, and the text of internal/archguard/RULES.md at that revision, which only the
// base revision needs.
type ratchetRev struct{ name, ratchet, doc string }

// shrinkViolations returns the lines of a ratchet file that grew from base
// to head and that no owner row approves. Only the base revision's rows
// count: a row approves a line once it is on the base branch, so a pull
// request cannot approve its own line. was is as in grownDebt.
func shrinkViolations(f shrinkFile, base, head ratchetRev, was siteHistory) ([]debtLine, error) {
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

	return unapproved(f.path, grownDebt(baseDebts, headDebts, was), approved), nil
}

// TestGuardRatchetsOnlyShrink compares every ratchet file with the base
// branch (see baseRevision): a line of any class is never added and its site
// count never raised, except for a moved or renamed site that keeps its class
// and issue (an allow-class line follows only its own site: see payApproved),
// so a new violation cannot pass by adding its own line, allow lines
// included, or counting itself into a listed declaration (ratchets
// only shrink). The one exception is a line of an owner-edited
// allow-list whose row is in the base revision's internal/archguard/RULES.md. A file
// the base does not have holds only what a file that went held, or has its
// own row (newRatchetViolations). The driver API golden only grows: a line it
// loses needs a break line, which needs the owner's row as well.
func TestGuardRatchetsOnlyShrink(t *testing.T) {
	root, base := baseRevision(t)
	baseDoc := baseRules(t, root, base)
	was := gitHistory{root, base}

	headDoc, err := os.ReadFile(filepath.Join(root, servetest.RulesDoc))
	if err != nil {
		t.Fatal(err)
	}

	headRows, err := ownerAllowRows(string(headDoc))
	if err != nil {
		t.Fatal(err)
	}

	var (
		started  []ratchetText
		problems []string
	)

	for _, f := range shrinkFiles(t, root) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.path)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			t.Fatal(err)
		}

		baseText, ok := gitShow(t, root, base, f.path)
		if !ok {
			started = append(started, ratchetText{f, string(b)})

			continue
		}

		grown, err := shrinkViolations(f, ratchetRev{"the base branch's " + f.path, baseText, baseDoc},
			ratchetRev{name: f.path, ratchet: string(b)}, was)
		if err != nil {
			t.Fatal(err)
		}

		for _, l := range grown {
			t.Errorf("%s:%d: new line or higher site count %q, compared with the base branch. %s", f.path, l.line, l.text, growthFix(l))
		}

		baseLines, _ := f.debts(f.path, baseText)
		headLines, _ := f.debts(f.path, string(b))
		problems = append(problems, staleOwnerRows(f.path, baseLines, headLines, headRows)...)
	}

	approved, err := ownerAllowRows(baseDoc)
	if err != nil {
		t.Fatal(err)
	}

	unapprovedFiles, err := newRatchetViolations(goneRatchets(t, root, base), started, approved, was)
	if err != nil {
		t.Fatal(err)
	}

	golden := path.Join(archguardData, driverAPIGolden)
	baseGolden, _ := gitShow(t, root, base, golden)

	headGolden, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(golden)))
	if err != nil {
		t.Fatal(err)
	}

	breaksText, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(driverBreaksFile)))
	if err != nil {
		t.Fatal(err)
	}

	breaks, err := parseBreaks(string(breaksText))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range slices.Concat(problems, unapprovedFiles, goldenLoss(splitLines(baseGolden), splitLines(string(headGolden)), breaks)) {
		t.Error(p)
	}
}

// growthFix says what to do about a line that grew.
func growthFix(l debtLine) string {
	if l.class == classBreak {
		return fmt.Sprintf("Only the owner decides that a driver method changes or goes. Keep the method and add a new one next to it, "+
			"or ask the owner to merge a row for this line in %q of %s first.", ownerAllowSection, servetest.RulesDoc)
	}

	if !isApproval(l) {
		return "This is a new violation: fix it in the code and remove the line. A site you only moved or renamed passes " +
			"when its old line goes in the same pull request."
	}

	return fmt.Sprintf("A %s line approves one site, so a new one needs the owner: change the code so that the line is "+
		"not needed, or ask the owner to merge its row in %q of %s first. A plain move or rename of an approved site "+
		"passes when its old line goes and only its file, its type or its field changed, in the same layer.",
		l.class, ownerAllowSection, servetest.RulesDoc)
}

// TestRatchetsOnlyShrinkCatches proves the shrink rule fails a new line of
// any class (debt, lock, drift, allow or a guard's own class), a raised site
// count, an allow line turned into debt, a debt line turned into an allow
// line, a site moved to another issue, an allow-class line moved to another
// layer or replaced by other state of its package and an owner row that only
// the head has, and passes a removed line, a lowered count, a renamed or
// moved debt site of the same class and issue, an allow-class site whose type
// or field was renamed, a changed note and an owner row on the base, in the
// ratchet format and the site-issue formats.
func TestRatchetsOnlyShrinkCatches(t *testing.T) {
	// Even when the history confirms every move and rename, only a line that
	// changed in one place is one.
	anyMove := historyFunc(func(string, string) bool { return true })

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
		"field-renamed": {strings.Replace(base, "s/x.T.f", "s/x.T.g", 1), nil},
		"type-renamed":  {strings.Replace(base, "s/x.T.f", "s/x.U.f", 1), nil},
		"other-state":   {strings.Replace(base, "s/x.T.f", "s/x.U.g", 1), []string{"s/x.U.g"}},
		"other-layer":   {strings.Replace(base, "s/x.T.f", "q/x.T.f", 1), []string{"q/x.T.f"}},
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

// TestOwnerAllowListsDocumented keeps ownerAllowLists and internal/archguard/RULES.md
// in step: a guard row that names a listed file documents its classes in an
// "Owner-edited allow-list:" sentence, no other row has one, and every row of
// the "Owner-edited allow lines" table names a listed file and class and the
// owner's decision.
func TestOwnerAllowListsDocumented(t *testing.T) {
	guards, err := servetest.RulesTable("Rules and guards", "Guard", "Rule", "File", "Added by")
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

	rows, err := servetest.RulesTable(ownerAllowSection, "File", "Key", "Class", "Owner decision")
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range rows {
		if p := ownerRowProblem(r); p != "" {
			t.Errorf("%q row %v: %s", ownerAllowSection, r, p)
		}
	}
}

// ownerRowProblem says what is wrong with a row of the "Owner-edited allow
// lines" table, or "". A row approves a line of an owner-edited allow-list, a
// new ratchet file (key newRatchetKey) or a loosened lint setting (class
// classLint). The row is merged before the line it approves, so the line need
// not exist yet; staleOwnerRows finds the row a removed line leaves behind.
func ownerRowProblem(row []string) string {
	file, key, class := unquote(row[0]), unquote(row[1]), unquote(row[2])

	switch {
	case strings.TrimSpace(row[3]) == "":
		return "name the owner decision"
	case file == lintConfigFile && class == classLint, key == newRatchetKey, slices.Contains(ownerAllowLists()[file], class):
		return ""
	default:
		return fmt.Sprintf("want a file and class of ownerAllowLists, key %s of a new ratchet file, or %s with class %s",
			newRatchetKey, lintConfigFile, classLint)
	}
}

// staleOwnerRows lists the rows whose line the change removes from file: the
// row must go as well, or it would approve the line again later.
func staleOwnerRows(file string, base, head []debtLine, rows map[[3]string]bool) []string {
	key := func(l debtLine) [3]string { return [3]string{file, l.site, l.class} }

	kept := map[[3]string]bool{}
	for _, l := range head {
		kept[key(l)] = true
	}

	var out []string

	for _, l := range base {
		if k := key(l); rows[k] && !kept[k] {
			out = append(out, fmt.Sprintf("%s: the %s line %s is gone, so remove its row from %q of %s as well.",
				file, l.class, l.site, ownerAllowSection, servetest.RulesDoc))
		}
	}

	return out
}
