package servetest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Issue is one row of the "Open architecture issues" table.
type Issue struct{ ID, Status, GitHub, Closer, Title string }

// Deferral is one row of the "Deferrals" table.
type Deferral struct{ ID, Issue, What, Where, Why, FixLocus, GitHub string }

// Issue statuses.
const (
	StatusOpen  = "open"
	StatusFixed = "fixed"
)

// RulesDoc is the file that holds the issue, Deferrals and guard tables.
const RulesDoc = "internal/archguard/RULES.md"

const (
	issuesSection    = "Open architecture issues"
	deferralsSection = "Deferrals"
	noValue          = "-"
)

var (
	// ErrNoRepoRoot means no parent directory holds internal/archguard/RULES.md.
	ErrNoRepoRoot = errors.New("servetest: no parent directory holds " + RulesDoc)
	// ErrBadTable means a table in internal/archguard/RULES.md breaks its format.
	ErrBadTable = errors.New("servetest: bad table")
)

const (
	colID     = "Id"
	colGitHub = "GitHub"
)

func issueColumns() []string { return []string{colID, "Status", colGitHub, "Closed by", "Title"} }
func deferralColumns() []string {
	return []string{colID, "Issue", "What", "Where", "Why", "Fix locus", colGitHub}
}

func issueIDPattern() *regexp.Regexp { return regexp.MustCompile(`^([A-Z])(\d+)$`) }
func deferralIDPattern() *regexp.Regexp {
	return regexp.MustCompile(`^(?:([A-Z]\d+)-)?def-[a-z0-9]+(?:-[a-z0-9]+)*$`)
}
func githubPattern() *regexp.Regexp { return regexp.MustCompile(`^(-|#\d+)$`) }

// RepoRoot returns the repository root: the closest parent of the working
// directory that holds internal/archguard/RULES.md. Tests of contrib modules find
// the root module this way too.
func RepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		if _, err := os.Stat(filepath.Join(dir, RulesDoc)); err == nil {
			return dir, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ErrNoRepoRoot
		}

		dir = parent
	}
}

// RulesTable returns the rows of the first table under the "## section"
// heading of internal/archguard/RULES.md. The table header must equal columns.
func RulesTable(section string, columns ...string) ([][]string, error) {
	var rows [][]string

	err := withRulesDoc(func(r io.Reader) error {
		var err error

		rows, err = readTable(r, section, columns)

		return err
	})

	return rows, err
}

// ParseRulesTable is RulesTable on doc, the text of a revision
// of internal/archguard/RULES.md, such as the base branch's.
func ParseRulesTable(doc, section string, columns ...string) ([][]string, error) {
	return readTable(strings.NewReader(doc), section, columns)
}

// Issues parses the issue table of internal/archguard/RULES.md, keyed by id.
func Issues() (map[string]Issue, error) {
	var out map[string]Issue

	err := withRulesDoc(func(r io.Reader) error {
		var err error

		out, err = parseIssues(r)

		return err
	})

	return out, err
}

// Deferrals parses the Deferrals table of internal/archguard/RULES.md.
func Deferrals() ([]Deferral, error) {
	var out []Deferral

	err := withRulesDoc(func(r io.Reader) error {
		var err error

		out, err = parseDeferrals(r)

		return err
	})

	return out, err
}

// ParseDeferrals is Deferrals on doc, the text of a revision of
// internal/archguard/RULES.md.
func ParseDeferrals(doc string) ([]Deferral, error) {
	return parseDeferrals(strings.NewReader(doc))
}

// IsDeferralID reports whether id has the form of an id of the Deferrals table.
func IsDeferralID(id string) bool { return deferralIDPattern().MatchString(id) }

func withRulesDoc(fn func(io.Reader) error) error {
	root, err := RepoRoot()
	if err != nil {
		return err
	}

	f, err := os.Open(filepath.Join(root, RulesDoc))
	if err != nil {
		return err
	}

	defer f.Close()

	return fn(f)
}

func parseIssues(r io.Reader) (map[string]Issue, error) {
	rows, err := readTable(r, issuesSection, issueColumns())
	if err != nil {
		return nil, err
	}

	return issuesFromRows(rows)
}

func parseDeferrals(r io.Reader) ([]Deferral, error) {
	rows, err := readTable(r, deferralsSection, deferralColumns())
	if err != nil {
		return nil, err
	}

	return deferralsFromRows(rows)
}

func issuesFromRows(rows [][]string) (map[string]Issue, error) {
	out := make(map[string]Issue, len(rows))
	prev := ""

	for _, row := range rows {
		is := Issue{ID: row[0], Status: row[1], GitHub: row[2], Closer: row[3], Title: row[4]}

		if err := checkIssue(&is, prev); err != nil {
			return nil, err
		}

		if _, dup := out[is.ID]; dup {
			return nil, fmt.Errorf("%w: issue %s is listed twice", ErrBadTable, is.ID)
		}

		out[is.ID] = is
		prev = is.ID
	}

	return out, nil
}

func checkIssue(is *Issue, prev string) error {
	switch {
	case !issueIDPattern().MatchString(is.ID):
		return fmt.Errorf("%w: issue id %q is not a letter and a number", ErrBadTable, is.ID)
	case is.Status != StatusOpen && is.Status != StatusFixed:
		return fmt.Errorf("%w: issue %s has status %q, want open or fixed", ErrBadTable, is.ID, is.Status)
	case !githubPattern().MatchString(is.GitHub):
		return fmt.Errorf("%w: issue %s has GitHub %q, want - or #N", ErrBadTable, is.ID, is.GitHub)
	case is.Closer == "" || is.Title == "":
		return fmt.Errorf("%w: issue %s needs a closer (or -) and a title", ErrBadTable, is.ID)
	case prev != "" && !issueLess(prev, is.ID):
		return fmt.Errorf("%w: issue %s comes after %s; keep the rows sorted by id", ErrBadTable, is.ID, prev)
	}

	return nil
}

// issueLess orders ids by letter, then number: A2 before A10.
func issueLess(a, b string) bool {
	ma, mb := issueIDPattern().FindStringSubmatch(a), issueIDPattern().FindStringSubmatch(b)
	if ma[1] != mb[1] {
		return ma[1] < mb[1]
	}

	na, _ := strconv.Atoi(ma[2])
	nb, _ := strconv.Atoi(mb[2])

	return na < nb
}

func deferralsFromRows(rows [][]string) ([]Deferral, error) {
	out := make([]Deferral, 0, len(rows))

	for i, row := range rows {
		d := Deferral{ID: row[0], Issue: row[1], What: row[2], Where: row[3], Why: row[4], FixLocus: row[5], GitHub: row[6]}

		if err := checkDeferral(&d); err != nil {
			return nil, err
		}

		if i > 0 && out[i-1].ID >= d.ID {
			return nil, fmt.Errorf("%w: deferral %s comes after %s; keep the rows sorted by id", ErrBadTable, d.ID, out[i-1].ID)
		}

		out = append(out, d)
	}

	return out, nil
}

func checkDeferral(d *Deferral) error {
	m := deferralIDPattern().FindStringSubmatch(d.ID)
	if m == nil {
		return fmt.Errorf("%w: deferral id %q, want <issue>-def-<slug> or def-<slug>", ErrBadTable, d.ID)
	}

	want := m[1]
	if want == "" {
		want = noValue
	}

	switch {
	case d.Issue != want:
		return fmt.Errorf("%w: deferral %s has Issue %q, want %s", ErrBadTable, d.ID, d.Issue, want)
	case d.What == "" || d.Where == "" || d.Why == "" || d.FixLocus == "":
		return fmt.Errorf("%w: deferral %s needs What, Where, Why and Fix locus", ErrBadTable, d.ID)
	case !githubPattern().MatchString(d.GitHub):
		return fmt.Errorf("%w: deferral %s has GitHub %q, want - or #N", ErrBadTable, d.ID, d.GitHub)
	}

	return nil
}

// readTable returns the rows of the first table after the "## section"
// heading, before the next "## " heading.
func readTable(r io.Reader, section string, columns []string) ([][]string, error) {
	t := &tableReader{section: section, columns: columns}
	sc := bufio.NewScanner(r)

	for sc.Scan() {
		done, err := t.line(strings.TrimSpace(sc.Text()))
		if err != nil || done {
			return t.rows, err
		}
	}

	if err := sc.Err(); err != nil {
		return nil, err
	}

	return t.rows, t.finish()
}

// tableReader walks a markdown file line by line to one table.
type tableReader struct {
	section   string
	columns   []string
	inSection bool
	header    bool // header line read, separator next
	inTable   bool
	rows      [][]string
}

// line takes one line and reports whether the table is complete.
func (t *tableReader) line(line string) (bool, error) {
	isRow := strings.HasPrefix(line, "|")

	switch {
	case strings.HasPrefix(line, "## "):
		if t.inSection {
			return true, t.finish()
		}

		t.inSection = line == "## "+t.section
	case !t.inSection:
	case t.header:
		return false, t.separator(line)
	case t.inTable && isRow:
		return false, t.row(line)
	case t.inTable:
		return true, nil
	case isRow:
		return false, t.headerRow(line)
	}

	return false, nil
}

func (t *tableReader) headerRow(line string) error {
	if got := splitRow(line); strings.Join(got, "|") != strings.Join(t.columns, "|") {
		return fmt.Errorf("%w: %q header is %q, want %q", ErrBadTable, t.section, got, t.columns)
	}

	t.header = true

	return nil
}

func (t *tableReader) separator(line string) error {
	if !strings.HasPrefix(line, "|---") {
		return fmt.Errorf("%w: %q header has no |---| line under it", ErrBadTable, t.section)
	}

	t.header, t.inTable = false, true

	return nil
}

func (t *tableReader) row(line string) error {
	cells := splitRow(line)
	if len(cells) != len(t.columns) {
		return fmt.Errorf("%w: %q row has %d cells, want %d: %s", ErrBadTable, t.section, len(cells), len(t.columns), line)
	}

	t.rows = append(t.rows, cells)

	return nil
}

func (t *tableReader) finish() error {
	switch {
	case !t.inSection:
		return fmt.Errorf("%w: no %q section", ErrBadTable, t.section)
	case !t.inTable:
		return fmt.Errorf("%w: %q has no table", ErrBadTable, t.section)
	}

	return nil
}

// splitRow splits a markdown table row into trimmed cells. A \| inside a cell
// is a literal bar.
func splitRow(line string) []string {
	const bar = "\x00"

	line = strings.ReplaceAll(line, `\|`, bar)
	line = strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|")
	cells := strings.Split(line, "|")

	for i, c := range cells {
		cells[i] = strings.ReplaceAll(strings.TrimSpace(c), bar, "|")
	}

	return cells
}
