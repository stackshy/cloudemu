package archguard

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// contribTags are the tags of the contrib modules, such as
// contrib/realengine/v0.1.0, as GoReleaser has to ignore them.
const contribTags = "contrib/*"

// repoOnlyModules are the contrib modules nobody installs with go get:
// contrib/server ships as an image and contrib/terraform holds tests. Both use
// packages of this repository under internal/, which Go allows only below
// github.com/stackshy/cloudemu/v2/, so they keep the v2 in their path.
func repoOnlyModules() []string { return []string{"server", "terraform"} }

// contribModulePath is the path the go.mod of contrib/<m> has to declare. Go
// looks for a module in the directory its path names, and this repository has
// no directory v2.
func contribModulePath(m string) string {
	root := modulePath
	if !slices.Contains(repoOnlyModules(), m) {
		root = strings.TrimSuffix(modulePath, "/v2")
	}

	return root + "/contrib/" + m
}

// goMod is the part of go mod edit -json the guard reads.
type goMod struct {
	Module  struct{ Path string }
	Require []struct{ Path, Version string }
	Replace []struct {
		Old, New struct{ Path, Version string }
	}
}

var releasedVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// TestGuardContribModulesInstall keeps the contrib modules installable with go
// get. CI builds them inside the repository, where a wrong path and a version
// that was never released both work.
func TestGuardContribModulesInstall(t *testing.T) {
	t.Parallel()

	root := repo(t).root

	mods, err := filepath.Glob(filepath.Join(root, "contrib", "*", "go.mod"))
	if err != nil || len(mods) == 0 {
		t.Fatalf("no contrib modules: %v", err)
	}

	for _, file := range mods {
		m := filepath.Base(filepath.Dir(file))

		readme, err := os.ReadFile(filepath.Join(filepath.Dir(file), "README.md"))
		if err != nil {
			t.Fatal(err)
		}

		for _, p := range checkContribModule(m, readGoMod(t, file), string(readme)) {
			t.Error(p)
		}
	}

	cfg, err := os.ReadFile(filepath.Join(root, goreleaserFile))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range checkIgnoredTags(t, cfg) {
		t.Error(p)
	}
}

func readGoMod(t *testing.T, file string) goMod {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "go", "mod", "edit", "-json", file).Output()
	if err != nil {
		t.Fatalf("go mod edit -json %s: %v", file, err)
	}

	var mod goMod
	if err := json.Unmarshal(out, &mod); err != nil {
		t.Fatal(err)
	}

	return mod
}

// checkContribModule wants the path of contrib/<m> to lead to its directory.
// People who install a module do not get its replace lines, so it may replace
// only the root module, and asks for released versions of this repository. Its
// README has the command that installs it.
func checkContribModule(m string, mod goMod, readme string) []string {
	var out []string

	file, want := path.Join("contrib", m, "go.mod"), contribModulePath(m)

	if mod.Module.Path != want {
		out = append(out, fmt.Sprintf("%s: the module is %s, want %s: with another path go get does not find it", file, mod.Module.Path, want))
	}

	if slices.Contains(repoOnlyModules(), m) {
		return out
	}

	for _, r := range mod.Replace {
		if r.Old.Path != modulePath {
			out = append(out, fmt.Sprintf("%s replaces %s: people who install the module do not get that line. "+
				"Require a version that works", file, r.Old.Path))
		}
	}

	for _, r := range mod.Require {
		if strings.HasPrefix(r.Path, strings.TrimSuffix(modulePath, "v2")) && !releasedVersion.MatchString(r.Version) {
			out = append(out, fmt.Sprintf("%s asks for %s %s, which is no release, so go get fails. "+
				"Ask for a released version that has what the module uses", file, r.Path, r.Version))
		}
	}

	if install := "go get " + want; !slices.Contains(strings.Split(readme, "\n"), install) {
		out = append(out, fmt.Sprintf("contrib/%s/README.md: no line %q, the command that installs the module", m, install))
	}

	return out
}

// checkIgnoredTags wants GoReleaser to ignore the tags of the contrib modules.
// Otherwise the release notes start at the newest one, not at the last release.
func checkIgnoredTags(t *testing.T, config []byte) []string {
	t.Helper()

	var cfg struct {
		Git struct {
			IgnoreTags []string `yaml:"ignore_tags"`
		} `yaml:"git"`
	}
	if err := yaml.Unmarshal(config, &cfg); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(cfg.Git.IgnoreTags, contribTags) {
		return []string{fmt.Sprintf("%s: git.ignore_tags must list %q: a release takes the tag of a contrib module "+
			"for the release before it", goreleaserFile, contribTags)}
	}

	return nil
}

// TestContribModulesInstallCatches proves the guard on broken modules.
func TestContribModulesInstallCatches(t *testing.T) {
	t.Parallel()

	const (
		good = "module github.com/stackshy/cloudemu/contrib/x\n\nrequire github.com/stackshy/cloudemu/v2 v2.17.0\n\n" +
			"replace github.com/stackshy/cloudemu/v2 => ../..\n"
		readme = "# x\n\ngo get github.com/stackshy/cloudemu/contrib/x\n"
	)

	for name, tc := range map[string]struct {
		module, old, new, readme string
		want                     string
	}{
		"good":        {module: "x", readme: readme},
		"v2-path":     {"x", "cloudemu/contrib/x", "cloudemu/v2/contrib/x", readme, "want github.com/stackshy/cloudemu/contrib/x"},
		"placeholder": {"x", "v2.17.0", "v2.0.0-00010101000000-000000000000", readme, "which is no release"},
		"sibling": {"x", "replace ", "replace github.com/stackshy/cloudemu/contrib/y => ../y\n\nreplace ", readme,
			"replaces github.com/stackshy/cloudemu/contrib/y"},
		"readme":          {"x", "", "", "go get github.com/stackshy/cloudemu/v2/contrib/x\n", "the command that installs the module"},
		"repo-only":       {"server", "cloudemu/contrib/x", "cloudemu/v2/contrib/server", "", ""},
		"repo-only-moved": {"server", "cloudemu/contrib/x", "cloudemu/contrib/server", "", "want github.com/stackshy/cloudemu/v2/contrib/server"},
	} {
		file := filepath.Join(t.TempDir(), "go.mod")
		if err := os.WriteFile(file, []byte(strings.Replace(good, tc.old, tc.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}

		problems := checkContribModule(tc.module, readGoMod(t, file), tc.readme)
		if tc.want == "" && len(problems) > 0 || tc.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], tc.want)) {
			t.Errorf("%s: problems = %q, want one with %q", name, problems, tc.want)
		}
	}

	if p := checkIgnoredTags(t, []byte("git:\n  ignore_tags: [\"nightly\"]\n")); len(p) != 1 {
		t.Errorf("a release that sees the contrib tags: problems = %q", p)
	}
}
