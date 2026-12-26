package archguard

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	lintConfigFile = ".golangci.yml"
	// classLint is the class of an "Owner-edited allow lines" row that
	// approves a loosened lint setting. Its key is the change as
	// TestGuardLintConfigOnlyGrows prints it.
	classLint = "lint"
)

// TestGuardLintConfigOnlyGrows compares .golangci.yml with the base branch:
// every linter, formatter, check and revive rule stays enabled, no limit
// rises, no exclusion or disabled check is added, and no second configuration
// file takes the place of this one for some directory. Tightening passes, and
// so does a change whose row in "Owner-edited allow lines" is on the base
// branch.
func TestGuardLintConfigOnlyGrows(t *testing.T) {
	root, base := baseRevision(t)

	baseText, ok := gitShow(t, root, base, lintConfigFile)
	if !ok {
		return
	}

	headText, err := os.ReadFile(filepath.Join(root, lintConfigFile))
	if err != nil {
		t.Fatalf("%v: every lint job reads this file", err)
	}

	got, err := loosenedLint(baseText, string(headText))
	if err != nil {
		t.Fatal(err)
	}

	isConfig := func(f string) bool { return strings.HasPrefix(path.Base(f), ".golangci.") }
	inBase := gitPaths(t, root, "ls-tree", "-r", "--name-only", "-z", base)

	for _, f := range gitPaths(t, root, "ls-files", "-z") {
		if isConfig(f) && !slices.Contains(inBase, f) {
			got = append(got, "second lint configuration "+f)
		}
	}

	doc, _ := gitShow(t, root, base, servetest.ArchitectureDoc)

	approved, err := ownerAllowRows(doc)
	if err != nil {
		t.Fatal(err)
	}

	for _, change := range got {
		if !approved[[3]string{lintConfigFile, change, classLint}] {
			t.Errorf("%s: %s. This makes lint check less. Undo it and fix the code instead, or ask the owner to merge a row "+
				"with this text as its key and class %s in %q of %s first.", lintConfigFile, change, classLint, ownerAllowSection, servetest.ArchitectureDoc)
		}
	}
}

// loosenedLint lists the changes from base to head, two texts of
// .golangci.yml, that make lint check less.
func loosenedLint(base, head string) ([]string, error) {
	var b, h map[string]any

	for text, into := range map[string]*map[string]any{base: &b, head: &h} {
		if err := yaml.Unmarshal([]byte(text), into); err != nil {
			return nil, fmt.Errorf("%s: %w", lintConfigFile, err)
		}
	}

	if base == head {
		return nil, nil
	}

	d := &lintDiff{}
	d.linters(section(b, "linters"), section(h, "linters"))
	d.exclusions("linters.exclusions", section(b, "linters", "exclusions"), section(h, "linters", "exclusions"))
	d.lists("formatters.enable", list(b, "formatters", "enable"), list(h, "formatters", "enable"))
	d.value("formatters.settings", section(b, "formatters", "settings"), section(h, "formatters", "settings"))
	d.exclusions("formatters.exclusions", section(b, "formatters", "exclusions"), section(h, "formatters", "exclusions"))
	d.runSection(section(b, "run"), section(h, "run"))
	d.issues(section(b, "issues"), section(h, "issues"))

	slices.Sort(d.out)

	return d.out, nil
}

func section(m map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		m, _ = m[k].(map[string]any)
	}

	return m
}

func list(m map[string]any, keys ...string) []any {
	last := len(keys) - 1
	l, _ := section(m, keys[:last]...)[keys[last]].([]any)

	return l
}

// lintDiff collects the changes that loosen lint.
type lintDiff struct{ out []string }

func (d *lintDiff) add(format string, args ...any) {
	d.out = append(d.out, fmt.Sprintf(format, args...))
}

func (d *lintDiff) linters(base, head map[string]any) {
	if was, is := text(base["default"]), text(head["default"]); was != is && is != `"all"` {
		d.add("linters.default changed from %s to %s", was, is)
	}

	d.lists("linters.enable", list(base, "enable"), list(head, "enable"))
	d.lists("linters.disable", list(base, "disable"), list(head, "disable"))

	// The settings of a linter that the base branch does not run loosen
	// nothing.
	was, is := section(base, "settings"), maps.Clone(section(head, "settings"))
	maps.DeleteFunc(is, func(linter string, _ any) bool {
		return was[linter] == nil && text(base["default"]) == `"none"` && !slices.Contains(list(base, "enable"), any(linter))
	})

	const revive = "revive"

	d.reviveRules(list(was, revive, "rules"), list(is, revive, "rules"))

	was = maps.Clone(was)
	for _, m := range []map[string]any{was, is} {
		if r := maps.Clone(section(m, revive)); r != nil {
			delete(r, "rules")
			m[revive] = r
		}
	}

	d.value("linters.settings", was, is)
}

// reviveRules wants every rule of base in head with the same arguments.
func (d *lintDiff) reviveRules(base, head []any) {
	byName := map[string]any{}

	for _, r := range head {
		m, _ := r.(map[string]any)
		byName[text(m["name"])] = r
	}

	for _, r := range base {
		m, _ := r.(map[string]any)

		switch now, ok := byName[text(m["name"])]; {
		case !ok:
			d.add("revive rule %s removed", text(m["name"]))
		case !reflect.DeepEqual(r, now):
			d.add("revive rule %s changed from %s to %s", text(m["name"]), text(r), text(now))
		}
	}
}

// value compares one setting. A nil base is a setting that head adds, a nil
// head one that it drops, which brings back the default of the linter.
func (d *lintDiff) value(key string, base, head any) {
	if reflect.DeepEqual(base, head) {
		return
	}

	b, baseIsMap := base.(map[string]any)
	h, headIsMap := head.(map[string]any)

	if baseIsMap || headIsMap {
		keys := map[string]bool{}
		for k := range b {
			keys[k] = true
		}

		for k := range h {
			keys[k] = true
		}

		for _, k := range slices.Sorted(maps.Keys(keys)) {
			d.value(key+"."+k, b[k], h[k])
		}

		return
	}

	was, baseIsList := base.([]any)
	is, headIsList := head.([]any)

	if (baseIsList || base == nil) && (headIsList || head == nil) {
		if base == nil && !loosens(key) && path.Ext(key) != ".enable" {
			d.add("%s set to %s, where the default applied", key, text(head))

			return
		}

		d.lists(key, was, is)

		return
	}

	if !tightened(key, base, head) {
		d.add("%s changed from %s to %s", key, text(base), text(head))
	}
}

// tightened reports whether a changed limit or switch checks more: a lower
// number, a require- or check- switch turned on, or an allow- switch turned
// off.
func tightened(key string, base, head any) bool {
	if was, ok := base.(int); ok {
		is, ok := head.(int)

		return ok && is < was
	}

	on, ok := head.(bool)
	if !ok {
		return false
	}

	name := strings.TrimPrefix(path.Ext(key), ".")
	if strings.HasPrefix(name, "allow") {
		return !on
	}

	return on && (strings.HasPrefix(name, "require") || strings.HasPrefix(name, "check"))
}

// loosens reports whether the items of a list switch checks off.
func loosens(key string) bool {
	name := path.Ext(key)

	return slices.ContainsFunc([]string{"disable", "ignore", "exclu", "skip", "allow", "presets", "paths"},
		func(word string) bool { return strings.Contains(name, word) }) && name != ".paths-except"
}

// lists compares two lists of names: a list of checks keeps its items, and a
// list of exclusions, like an item that starts with a minus, gets no new one.
func (d *lintDiff) lists(key string, base, head []any) {
	switchedOff := func(item any) bool {
		s, _ := item.(string)

		return loosens(key) || strings.HasPrefix(s, "-")
	}
	has := func(l []any, item any) bool {
		return slices.ContainsFunc(l, func(other any) bool { return reflect.DeepEqual(item, other) })
	}

	for _, item := range base {
		if !switchedOff(item) && !has(head, item) {
			d.add("%s: %s removed", key, text(item))
		}
	}

	for _, item := range head {
		if switchedOff(item) && !has(base, item) {
			d.add("%s: %s added", key, text(item))
		}
	}
}

func (d *lintDiff) exclusions(key string, base, head map[string]any) {
	for _, k := range []string{"presets", "paths", "paths-except"} {
		d.lists(key+"."+k, list(base, k), list(head, k))
	}

	if was, is := base["generated"], head["generated"]; !reflect.DeepEqual(was, is) && is != "strict" && is != "disable" {
		d.add("%s.generated changed from %s to %s", key, text(was), text(is))
	}

	for _, r := range list(head, "rules") {
		if !slices.ContainsFunc(list(base, "rules"), func(was any) bool { return narrower(r, was) }) {
			d.add("%s.rules: %s added", key, text(r))
		}
	}
}

// narrower reports whether an exclusion rule excludes no more than another:
// the same rule for the same linters or for some of them.
func narrower(rule, than any) bool {
	r, _ := rule.(map[string]any)
	o, _ := than.(map[string]any)
	some, all := list(r, "linters"), list(o, "linters")

	if len(some) == 0 && len(all) > 0 || len(all) > 0 && slices.ContainsFunc(some, func(l any) bool { return !slices.Contains(all, l) }) {
		return false
	}

	r, o = maps.Clone(r), maps.Clone(o)
	delete(r, "linters")
	delete(o, "linters")

	return reflect.DeepEqual(r, o)
}

func (d *lintDiff) runSection(base, head map[string]any) {
	if head["tests"] == false && base["tests"] != false {
		d.add("run.tests changed from %s to false", text(base["tests"]))
	}

	const exitCode = "issues-exit-code"
	if head[exitCode] == 0 && base[exitCode] != 0 {
		d.add("run.%s set to 0, so findings pass", exitCode)
	}
}

// issues wants no new filter on what is reported; max-* 0 means no limit.
func (d *lintDiff) issues(base, head map[string]any) {
	keys := slices.Concat(slices.Collect(maps.Keys(base)), slices.Collect(maps.Keys(head)))
	slices.Sort(keys)

	for _, k := range slices.Compact(keys) {
		noLimit := strings.HasPrefix(k, "max-") && head[k] == 0
		if k != "fix" && !noLimit && !reflect.DeepEqual(base[k], head[k]) {
			d.add("issues.%s changed from %s to %s", k, text(base[k]), text(head[k]))
		}
	}
}

// text renders a YAML value on one line, "unset" for a missing one.
func text(v any) string {
	if v == nil {
		return "unset"
	}

	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	return string(b)
}

// TestLintConfigOnlyGrowsCatches proves every way to make lint check less
// fails, and that more linters, lower limits, fewer exclusions and another
// order or comment pass.
func TestLintConfigOnlyGrowsCatches(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repo(t).root, lintConfigFile))
	if err != nil {
		t.Fatal(err)
	}

	base := string(b)

	for name, tc := range map[string]struct {
		old, now string
		want     []string
	}{
		"same":                {"", "", nil},
		"comment":             {"      threshold: 100\n", "      threshold: 100 # lines\n", nil},
		"order":               {"    - asciicheck\n    - bodyclose\n", "    - bodyclose\n    - asciicheck\n", nil},
		"linter-added":        {"    - asciicheck\n", "    - asciicheck\n    - forbidigo\n", nil},
		"new-linter-settings": {"    lll:\n", "    forbidigo:\n      exclude-godoc-examples: true\n    lll:\n", nil},
		"limit-lowered":       {"      line-length: 140\n", "      line-length: 120\n", nil},
		"exclusion-removed":   {"      - examples  # TODO remove this line and fix reported errors\n", "", nil},
		"check-enabled":       {"        - -QF1001 # TODO remove this line and fix reported errors\n", "", nil},
		"rule-narrowed":       {"          - goconst\n          - mnd\n        path", "          - goconst\n        path", nil},
		"rule-added":          {"        - name: blank-imports\n", "        - name: blank-imports\n        - name: atomic\n", nil},
		"tests-linted":        {"  tests: false\n", "  tests: true\n", nil},
		"specific-required":   {"      require-specific: false", "      require-specific: true", nil},

		"linters-removed": {"    - unused\n", "", []string{`linters.enable: "unused" removed`}},
		"linter-disabled": {"  settings:\n    dupl:", "  disable:\n    - gosec\n  settings:\n    dupl:", []string{`linters.disable: "gosec" added`}},
		"standard-only":   {"  default: none\n", "  default: fast\n", []string{`linters.default changed from "none" to "fast"`}},
		"limit-raised":    {"      min-complexity: 10\n", "      min-complexity: 30\n", []string{"linters.settings.gocyclo.min-complexity changed from 10 to 30"}},
		"limit-dropped":   {"    gocyclo:\n      min-complexity: 10\n", "", []string{"gocyclo.min-complexity changed from 10 to unset"}},
		"limit-set":       {"    lll:\n", "    gocognit:\n      min-complexity: 90\n    lll:\n", []string{"gocognit.min-complexity changed from unset to 90"}},
		"revive-removed":  {"        - name: errorf\n", "", []string{`revive rule "errorf" removed`}},
		"revive-disabled": {"        - name: errorf\n", "        - name: errorf\n          disabled: true\n", []string{`revive rule "errorf" changed`}},
		"check-disabled":  {"        - -QF1001 ", "        - -SA1019\n        - -QF1001 ", []string{`staticcheck.checks: "-SA1019" added`}},
		"critic-disabled": {"        - ifElseChain\n", "        - ifElseChain\n        - appendAssign\n", []string{`gocritic.disabled-checks: "appendAssign" added`}},
		"gosec-excludes":  {"    lll:\n", "    gosec:\n      excludes:\n        - G101\n    lll:\n", []string{`gosec.excludes: "G101" added`}},
		"tag-removed":     {"        - diagnostic\n", "", []string{`enabled-tags: "diagnostic" removed`}},
		"nolint-unused":   {"      allow-unused: false", "      allow-unused: true", []string{"allow-unused changed from false to true"}},
		"nolint-bare":     {"      require-explanation: true", "      require-explanation: false", []string{"require-explanation changed from true to false"}},
		"path-excluded":   {"      - examples ", "      - server\n      - examples ", []string{`linters.exclusions.paths: "server" added`}},
		"rule-wider": {"          - goconst\n          - mnd\n        path", "          - goconst\n          - mnd\n          - gosec\n        path",
			[]string{"linters.exclusions.rules"}},
		"rule-everywhere": {"        path: _test\\.go\n", "", []string{"linters.exclusions.rules"}},
		"formatter-off":   {"    - gofmt\n", "", []string{`formatters.enable: "gofmt" removed`}},
		"exit-zero":       {"  tests: false\n", "  tests: false\n  issues-exit-code: 0\n", []string{"run.issues-exit-code set to 0"}},
		"issues-capped":   {"formatters:\n", "issues:\n  max-same-issues: 1\nformatters:\n", []string{"issues.max-same-issues changed from unset to 1"}},
		"issues-uncapped": {"formatters:\n", "issues:\n  max-same-issues: 0\nformatters:\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			head := strings.Replace(base, tc.old, tc.now, 1)
			if head == base && tc.old != "" {
				t.Fatalf("%s no longer has %q", lintConfigFile, tc.old)
			}

			got, err := loosenedLint(base, head)
			if err != nil {
				t.Fatal(err)
			}

			checkProblems(t, got, tc.want)
		})
	}
}
