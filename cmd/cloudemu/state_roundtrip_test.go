//go:build unix

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// errMismatch means a value a row checks after the round trip is not the one
// it wrote.
var errMismatch = errors.New("value changed across the round trip")

// TestServeStateRoundTrip runs every state row through every round-trip mode
// against the binary or the Docker image: create, read, carry the state
// across the mode (admin restore, rewind, cross-process restore, graceful
// restart, crash, Docker volume), read again and compare. Cells are
// TestServeStateRoundTrip/<mode>/<cloud>/<service>/<resource>; one row in
// every mode: go test -run 'TestServeStateRoundTrip//aws/s3/bucket'.
func TestServeStateRoundTrip(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	servetest.Run(t, stateRows())
}

// TestGuardRowsRunInEveryMode fails a state row that runs in some modes only:
// a row that is wrong after a crash must not pass because it leaves the crash
// out. ModeVolume alone is allowed, since only the Docker image has a volume.
func TestGuardRowsRunInEveryMode(t *testing.T) {
	for _, name := range limitedRows(stateRows()) {
		t.Errorf("state row %s sets Modes: a row runs in every mode; mark a mode that fails today with a Gap", name)
	}
}

func limitedRows(rows []servetest.Case) []string {
	var out []string

	for i := range rows {
		if m := rows[i].Modes; len(m) > 0 && !slices.Equal(m, []servetest.Mode{servetest.ModeVolume}) {
			out = append(out, rows[i].Name)
		}
	}

	return out
}

func TestRowsRunInEveryModeCatches(t *testing.T) {
	got := limitedRows([]servetest.Case{
		{Name: "all"},
		{Name: "volume", Modes: []servetest.Mode{servetest.ModeVolume}},
		{Name: "no-crash", Modes: []servetest.Mode{servetest.ModeGraceful, servetest.ModeRewind}},
		{Name: "volume-and-crash", Modes: []servetest.Mode{servetest.ModeVolume, servetest.ModeCrash}},
	})
	if want := []string{"no-crash", "volume-and-crash"}; !slices.Equal(got, want) {
		t.Fatalf("limited rows = %v, want %v", got, want)
	}
}

// TestGuardStateRowsCoverSnapshotKeys holds every snapshot key to a state
// row. Per leg it starts the admin-restore instances of the rows, runs every
// Create and compares the export with the one taken before: a key of the leg
// (persist/testdata/snapshot_keys.golden) whose segment did not change has no
// row and fails. It needs every row of the leg, so it runs in the Real-user legs.
// A key of serverMadeKeys never changes: its rows must exist instead.
func TestGuardStateRowsCoverSnapshotKeys(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	keys := readLines(t, filepath.Join(root, "persist", "testdata", "snapshot_keys.golden"))

	for _, name := range []string{"aws", "azure", "gcp", "other"} {
		leg := keyLeg(name)

		t.Run(name, func(t *testing.T) {
			for _, p := range keysWithoutRow(keys, leg, servetest.SnapshotChanges(t, stateRows(), leg), hasRow) {
				t.Error(p)
			}
		})
	}
}

// keysWithoutRow reports each snapshot key of leg that no state row covers:
// one that is not in changed, or a server-made key without its rows.
func keysWithoutRow(keys []string, leg servetest.Leg, changed map[string]bool, hasRow func(prefix string) bool) []string {
	var out []string

	for _, k := range keys {
		prefix := serverMadeKeys()[k]

		switch {
		case keyLeg(k) != leg:
		case prefix != "":
			if !hasRow(prefix) {
				out = append(out, fmt.Sprintf("snapshot key %s: no state row %s*", k, prefix))
			}
		case !changed[k]:
			out = append(out, fmt.Sprintf("snapshot key %s: no state row writes it; add a row to state_roundtrip_<cloud>_test.go", k))
		}
	}

	return out
}

// TestStateRowsCoverSnapshotKeysCatches proves the comparison: only a key of
// the leg without a row is reported.
func TestStateRowsCoverSnapshotKeysCatches(t *testing.T) {
	keys := []string{"aws/kms", "aws@<region>/ecr", "gcp/iam", "kubernetes/pki"}
	none := func(string) bool { return false }

	for name, tc := range map[string]struct {
		leg     servetest.Leg
		changed map[string]bool
		hasRow  func(string) bool
		want    []string
	}{
		"all-covered":        {servetest.LegAWSState, map[string]bool{"aws/kms": true, "aws@<region>/ecr": true}, none, nil},
		"key-without-row":    {servetest.LegAWSState, map[string]bool{"aws/kms": true}, none, []string{"aws@<region>/ecr"}},
		"no-rows":            {servetest.LegAWSState, nil, none, []string{"aws/kms", "aws@<region>/ecr"}},
		"server-made-no-row": {servetest.LegOther, map[string]bool{"kubernetes/pki": true}, none, []string{"kubernetes/pki"}},
		"server-made-row":    {servetest.LegOther, nil, func(p string) bool { return p == "k8s/cluster-ca/" }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			got := keysWithoutRow(keys, tc.leg, tc.changed, tc.hasRow)
			if len(got) != len(tc.want) {
				t.Fatalf("problems = %q, want one for each of %q", got, tc.want)
			}

			for i, k := range tc.want {
				if !strings.HasPrefix(got[i], "snapshot key "+k+":") {
					t.Errorf("problem %d = %q, want snapshot key %s", i, got[i], k)
				}
			}
		})
	}
}

// serverMadeKeys are the snapshot keys the server writes by itself before the
// first request, with the name prefix of the state rows that check them. The
// cluster CA is made once, and a create only reads it.
func serverMadeKeys() map[string]string {
	return map[string]string{"kubernetes/pki": "k8s/cluster-ca/"}
}

func hasRow(prefix string) bool {
	return slices.ContainsFunc(stateRows(), func(c servetest.Case) bool { return strings.HasPrefix(c.Name, prefix) })
}

// keyLeg is the CI leg whose rows write snapshot key k.
func keyLeg(k string) servetest.Leg {
	switch first, _, _ := strings.Cut(k, "/"); first {
	case "aws", "aws@<region>":
		return servetest.LegAWSState
	case "azure":
		return servetest.LegAzure
	case "gcp":
		return servetest.LegGCP
	default:
		return servetest.LegOther
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if len(b) == 0 {
		return nil
	}

	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !slices.IsSorted(lines) || len(slices.Compact(slices.Clone(lines))) != len(lines) {
		t.Errorf("%s: lines must be sorted and unique", path)
	}

	return lines
}

// stateRows is every round-trip table; Run checks that the names are unique
// across them.
func stateRows() []servetest.Case {
	return slices.Concat(
		awsRows(), awsAppRows(), awsDataRows(), awsEdgeRows(), awsMessagingRows(), awsMLSecurityRows(),
		azureRows(), databricksRows(), azureComputeRows(), azureDataRows(), azureNetworkRows(),
		azureIntegrationRows(),
		gcpRows(), gcpAppRows(), gcpDataRows(), gcpSecurityRows(),
		ociRows(), k8sRows(), ociServicesRows(),
	)
}

// deref reads an optional SDK string.
func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}

// unquote decodes a JSON string leaf of flatJSON.
func unquote(leaf string, out *string) error {
	return json.Unmarshal([]byte(leaf), out)
}
