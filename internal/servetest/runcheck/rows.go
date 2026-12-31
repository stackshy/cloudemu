package main

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/servetest/rowset"
)

// rowLists holds the names of the rows each step and leg passes, one file per
// key of rows.txt: rows/<step>/<leg>.txt with sorted <package>:<test> lines.
//
//go:embed rows
var rowLists embed.FS

const (
	rowsRoot   = "rows"
	rowsDir    = "internal/servetest/runcheck/" + rowsRoot // from the repository root
	rowsExt    = ".txt"
	repoPath   = "github.com/stackshy/cloudemu/"
	modulePath = repoPath + "v2/"

	artifactSuffix = "-json"
	artifactNight  = "realuser-nightly-"
	artifactImage  = "realuser-image-"
	artifactUser   = "realuser-"
	artifactTF     = "terraform-"
	artifactModule = "contrib-"
	nightlyStep    = "nightly-"

	dirMode  = 0o750
	listMode = 0o644
)

var (
	errRowName   = errors.New("want <package>:<test>")
	errUnsorted  = errors.New("sort the lines and list each row once")
	errNoRows    = errors.New("no row list")
	errNoMinimum = errors.New("rows.txt has no minimum")
	errArtifact  = errors.New("not a test output artifact of the CI workflow")
	errNoRuns    = errors.New("no <artifact>/<file>.json file, want the directory gh run download wrote")
)

// inheritedSteps maps a nightly step to the Real-user step whose cmd/cloudemu
// rows it runs again. Its own list holds only the rows it adds, so a new row
// is listed once, and a pull request that adds one need not know the nightly.
func inheritedSteps() map[string]string {
	return map[string]string{"nightly-binary": "realuser-binary", "nightly-image": "realuser-image"}
}

const inheritedPackage = "cmd/cloudemu:"

// rowName is how a row is listed: its package directory and its test.
// The contrib modules people install have no v2 in their path
// (TestGuardContribModulesInstall).
func rowName(k testKey) string {
	dir, ok := strings.CutPrefix(k.pkg, modulePath)
	if !ok {
		dir = strings.TrimPrefix(k.pkg, repoPath)
	}

	return dir + ":" + k.test
}

// rowsPath is the list of key, a <step>/<leg>, in rowLists.
func rowsPath(key string) string { return path.Join(rowsRoot, key+rowsExt) }

// listedRows returns the rows key must pass: its own list and, for a nightly
// step, the rows it runs again.
func listedRows(lists fs.FS, key string) ([]string, error) {
	own, err := ownRows(lists, key)
	if err != nil {
		return nil, err
	}

	again, err := inheritedRows(lists, key)
	if err != nil {
		return nil, err
	}

	rows := slices.Concat(own, again)
	if len(rows) == 0 {
		return nil, fmt.Errorf("%w for %s: add %s/%s%s", errNoRows, key, rowsDir, key, rowsExt)
	}

	slices.Sort(rows)

	return slices.Compact(rows), nil
}

// wanted is what one run has to pass.
type wanted struct {
	name    string // as the step names it, for example terraform/aws-serve-1
	key     string // the list, terraform/aws-serve
	minimum int
	rows    []string
}

// wantedRows returns the rows and the minimum of name, a key of rows.txt or a
// half of one, without the rows the -skip pattern left leaves out. The minimum
// counts the whole key, so a part of it has to pass every row listed for the
// part that counts as one (leafRows).
func wantedRows(lists fs.FS, floors map[string]int, name string, left rowset.Pattern) (wanted, error) {
	key, half := rowset.CutHalf(name)

	minimum, ok := floors[key]
	if !ok {
		return wanted{}, fmt.Errorf("%w for %s", errNoMinimum, key)
	}

	rows, err := listedRows(lists, key)
	if err != nil || half == 0 && len(left) == 0 {
		return wanted{name: name, key: key, minimum: minimum, rows: rows}, err
	}

	rows = slices.DeleteFunc(rows, func(r string) bool {
		_, test, _ := strings.Cut(r, ":")

		return half != 0 && !halfHolds(half, test) || left.LeavesOut(strings.Split(test, "/"))
	})
	if len(rows) == 0 {
		return wanted{}, fmt.Errorf("%w for %s with that -skip", errNoRows, name)
	}

	return wanted{name: name, key: key, minimum: leafRows(rows), rows: rows}, nil
}

// leafRows returns how many of rows have no other row of rows below them.
// Only those count toward a minimum: a test with subtests is not counted
// (leaves), but a list may name it next to its subtests.
func leafRows(rows []string) int {
	parents := map[string]bool{}

	for _, r := range rows {
		for i := strings.LastIndex(r, "/"); i > strings.Index(r, ":"); i = strings.LastIndex(r[:i], "/") {
			parents[r[:i]] = true
		}
	}

	n := 0

	for _, r := range rows {
		if !parents[r] {
			n++
		}
	}

	return n
}

// halfHolds reports whether the half of a Terraform leg runs a row.
func halfHolds(half int, test string) bool {
	fixture, isRow := strings.CutPrefix(test, lifecycleTest+"/")
	fixture, _, _ = strings.Cut(fixture, "/")

	return isRow && rowset.InHalf(half, fixture)
}

// ownRows reads the list of key; a key without one has no rows of its own.
func ownRows(lists fs.FS, key string) ([]string, error) {
	b, err := fs.ReadFile(lists, rowsPath(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	rows, err := parseRowNames(string(b))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", rowsPath(key), err)
	}

	return rows, nil
}

func inheritedRows(lists fs.FS, key string) ([]string, error) {
	step, leg, _ := strings.Cut(key, "/")

	from, ok := inheritedSteps()[step]
	if !ok {
		return nil, nil
	}

	rows, err := ownRows(lists, from+"/"+leg)

	return slices.DeleteFunc(rows, func(r string) bool { return !strings.HasPrefix(r, inheritedPackage) }), err
}

// parseRowNames reads a row list: sorted <package>:<test> lines, no repeats.
func parseRowNames(text string) ([]string, error) {
	if text == "" {
		return nil, nil
	}

	rows := strings.Split(strings.TrimSuffix(text, "\n"), "\n")

	for i, r := range rows {
		if pkg, test, ok := strings.Cut(r, ":"); !ok || pkg == "" || test == "" || strings.ContainsAny(r, " \t\r") {
			return nil, fmt.Errorf("line %d: %w, got %q", i+1, errRowName, r)
		}

		if i > 0 && r <= rows[i-1] {
			return nil, fmt.Errorf("line %d: %w: %q", i+1, errUnsorted, r)
		}
	}

	return rows, nil
}

// compareRows returns the listed rows that neither passed nor failed (a
// failure is reported on its own) and the rows that passed unlisted. A listed
// row that has subtests now counts as passed with its parent; its subtests
// are the unlisted ones.
func compareRows(final map[testKey]string, counted string, listed []string) (missing, unlisted []string) {
	done := map[string]bool{}

	for k, action := range final {
		if action == actionPass || action == actionFail {
			done[rowName(k)] = true
		}
	}

	for _, r := range listed {
		if !done[r] {
			missing = append(missing, r)
		}
	}

	for _, r := range passedRows(final, counted) {
		if _, ok := slices.BinarySearch(listed, r); !ok {
			unlisted = append(unlisted, r)
		}
	}

	return missing, unlisted
}

// passedRows returns the sorted names of the counted rows that passed.
func passedRows(final map[testKey]string, counted string) []string {
	var out []string

	for k := range leaves(final) {
		if final[k] == actionPass && countsToward(k.test, counted) {
			out = append(out, rowName(k))
		}
	}

	slices.Sort(out)

	return out
}

// reportRows prints every missing and unlisted row of key and returns the
// problems that fail the step. Pull requests do not run the nightly steps,
// so there an unlisted row is a warning: failing would turn the nightly red
// after a merge that did nothing wrong.
func reportRows(w io.Writer, key string, missing, unlisted []string) []string {
	var problems []string

	file := rowsDir + "/" + key + rowsExt

	for _, r := range missing {
		fmt.Fprintf(w, "missing row: %s\n", r)
	}

	if len(missing) > 0 {
		problems = append(problems, fmt.Sprintf("%d rows listed for %s did not run or were skipped (printed above as \"missing row\"). "+
			"Make them run again; a row leaves %s only when it moved, or when the owner approved its removal "+
			"(internal/archguard/RULES.md, Owner-approved test removals)", len(missing), key, file))
	}

	for _, r := range unlisted {
		fmt.Fprintf(w, "unlisted row: %s\n", r)
	}

	if len(unlisted) == 0 {
		return problems
	}

	msg := fmt.Sprintf("%d rows passed that %s does not list (printed above as \"unlisted row\"). Add these lines to it, sorted, "+
		"so CI notices when they stop running: by hand, or with gh run download <run id> -D <dir> and "+
		"go run ./internal/servetest/runcheck -update <dir>", len(unlisted), file)

	if strings.HasPrefix(key, nightlyStep) {
		fmt.Fprintf(w, "::warning::%s\n", msg)

		return problems
	}

	return append(problems, msg)
}

// rowsKey returns the step and leg whose output artifact/file is, as the
// workflow names its artifacts: realuser-<leg>-json/binary.json holds
// realuser-binary/<leg>, realuser-image-<leg>-json/image.json realuser-image/<leg>.
func rowsKey(artifact, file string) (string, error) {
	name, ok := strings.CutSuffix(artifact, artifactSuffix)
	step := strings.TrimSuffix(file, ".json")

	if ok {
		if leg, ok := strings.CutPrefix(name, artifactNight); ok {
			return step + "/" + leg, nil
		}

		if leg, ok := strings.CutPrefix(name, artifactUser); ok {
			leg = strings.TrimPrefix(leg, strings.TrimPrefix(artifactImage, artifactUser))

			return artifactUser + step + "/" + leg, nil
		}

		if leg, ok := strings.CutPrefix(name, artifactTF); ok {
			leg, _ = rowset.CutHalf(leg)

			return step + "/" + leg, nil
		}

		if strings.HasPrefix(name, artifactModule) {
			return name + "/all", nil
		}
	}

	return "", fmt.Errorf("%s/%s: %w", artifact, file, errArtifact)
}

// updateRows adds the rows that passed in the runs under dir, as gh run
// download lays them out, to the lists under root. It never drops a row: a
// listed row that did not run is what runcheck is there to report. Only a row
// that has listed subtests now goes, since they replace it.
func updateRows(dir, root string, floors map[string]int, w io.Writer) error {
	files, err := filepath.Glob(filepath.Join(dir, "*", "*.json"))
	if err != nil {
		return err
	}

	if len(files) == 0 {
		return fmt.Errorf("%s: %w", dir, errNoRuns)
	}

	byKey, err := filesByKey(files, floors)
	if err != nil {
		return err
	}

	for _, key := range updateOrder(byKey) {
		for _, f := range byKey[key] {
			if err := updateList(root, key, f, w); err != nil {
				return err
			}
		}
	}

	return nil
}

// filesByKey groups the artifacts by the list they belong to: the halves of a
// Terraform leg share one.
func filesByKey(files []string, floors map[string]int) (map[string][]string, error) {
	byKey := map[string][]string{}

	for _, f := range files {
		key, err := rowsKey(filepath.Base(filepath.Dir(f)), filepath.Base(f))
		if err != nil {
			return nil, err
		}

		if floors[key] == 0 {
			return nil, fmt.Errorf("%s: %w: rows.txt has no minimum for %s", f, errArtifact, key)
		}

		byKey[key] = append(byKey[key], f)
	}

	return byKey, nil
}

// updateOrder sorts the lists. The nightly lists hold what the Real-user lists
// do not, so they are last.
func updateOrder(byKey map[string][]string) []string {
	return slices.SortedFunc(maps.Keys(byKey), func(a, b string) int {
		if na, nb := strings.HasPrefix(a, nightlyStep), strings.HasPrefix(b, nightlyStep); na != nb {
			if na {
				return 1
			}

			return -1
		}

		return strings.Compare(a, b)
	})
}

// updateList adds the rows that passed in file to the list of key.
func updateList(root, key, file string, w io.Writer) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()

	final, _, _, err := readEvents(f)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}

	lists := os.DirFS(root)

	own, err := ownRows(lists, key)
	if err != nil {
		return err
	}

	again, err := inheritedRows(lists, key)
	if err != nil {
		return err
	}

	step, _, _ := strings.Cut(key, "/")
	rows := mergeRows(own, passedRows(final, countedTests()[step]), again)

	fmt.Fprintf(w, "%s: %d rows, was %d\n", key, len(rows), len(own))

	if slices.Equal(rows, own) {
		return nil
	}

	out := filepath.Join(root, filepath.FromSlash(rowsPath(key)))
	if err := os.MkdirAll(filepath.Dir(out), dirMode); err != nil {
		return err
	}

	return os.WriteFile(out, []byte(strings.Join(rows, "\n")+"\n"), listMode) //nolint:gosec // a tracked text file
}

// mergeRows returns the rows of own and passed that again does not hold,
// without those that have subtests in the result.
func mergeRows(own, passed, again []string) []string {
	rows := slices.Concat(own, passed)
	slices.Sort(rows)
	rows = slices.Compact(rows)

	parents := map[string]bool{}

	for _, r := range rows {
		for i, c := range r {
			if c == '/' && i > strings.Index(r, ":") {
				parents[r[:i]] = true
			}
		}
	}

	return slices.DeleteFunc(rows, func(r string) bool { return parents[r] || slices.Contains(again, r) })
}
