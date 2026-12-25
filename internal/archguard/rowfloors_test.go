package archguard

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestGuardRowFloorsOnlyRise keeps the minimum rows of every CI step from
// going down: compared with the base branch, every step and leg of rows.txt
// is still listed, with the same or a higher minimum. A lower minimum would
// let a step pass with rows that stopped running. The Ratchets job runs it
// with CLOUDEMU_RATCHET_BASE set.
func TestGuardRowFloorsOnlyRise(t *testing.T) {
	base := os.Getenv(envRatchetBase)
	if base == "" {
		t.Skipf("%s is not set; the Ratchets CI job compares %s with the base branch", envRatchetBase, rowsFile)
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	if out, err := exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", base+"^{commit}").CombinedOutput(); err != nil {
		t.Fatalf("%s=%s is not a commit of this checkout (fetch it, or check out with full history): %v %s", envRatchetBase, base, err, out)
	}

	baseText, ok := gitShow(t, root, base, rowsFile)
	if !ok {
		return
	}

	baseRows, err := parseRowsText(baseText)
	if err != nil {
		t.Fatalf("%s at %s: %v", rowsFile, base, err)
	}

	head, err := readRows(filepath.Join(root, rowsFile))
	if err != nil {
		t.Fatal(err)
	}

	for _, p := range loweredFloors(baseRows, head) {
		t.Errorf("%s: %s, compared with %s", rowsFile, p, base)
	}
}

// loweredFloors lists the steps whose minimum went down or was dropped.
func loweredFloors(base, head map[string]int) []string {
	var out []string

	for _, key := range slices.Sorted(maps.Keys(base)) {
		switch n, ok := head[key]; {
		case !ok:
			out = append(out, fmt.Sprintf("%s (minimum %d) was dropped", key, base[key]))
		case n < base[key]:
			out = append(out, fmt.Sprintf("the minimum of %s went down from %d to %d", key, base[key], n))
		}
	}

	return out
}

// parseRowsText reads rows.txt text: "<step>/<leg> <minimum>" lines.
func parseRowsText(text string) (map[string]int, error) {
	out := map[string]int{}

	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		var (
			key string
			n   int
		)

		if _, err := fmt.Sscanf(line, "%s %d", &key, &n); err != nil {
			return nil, fmt.Errorf("%q: %w", line, err)
		}

		out[key] = n
	}

	return out, nil
}

func TestRowFloorsOnlyRiseCatches(t *testing.T) {
	base := map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 222}

	for name, tc := range map[string]struct {
		head map[string]int
		want string
	}{
		"same":    {map[string]int{"realuser-binary/aws": 244, "realuser-image/aws": 222}, ""},
		"raised":  {map[string]int{"realuser-binary/aws": 250, "realuser-image/aws": 222, "terraform/oci": 10}, ""},
		"lowered": {map[string]int{"realuser-binary/aws": 1, "realuser-image/aws": 222}, "went down from 244 to 1"},
		"dropped": {map[string]int{"realuser-binary/aws": 244}, "realuser-image/aws (minimum 222) was dropped"},
	} {
		t.Run(name, func(t *testing.T) {
			got := strings.Join(loweredFloors(base, tc.head), "\n")
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Fatalf("loweredFloors = %q, want %q", got, tc.want)
			}
		})
	}
}
