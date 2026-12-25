//go:build unix

package main

import (
	"encoding/json"
	"errors"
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
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	servetest.Run(t, stateRows())
}

// keysWithoutRow lists the snapshot keys no state row writes yet, one per
// line as "<key> T1", sorted. The list only shrinks (T1-def-keys-without-row).
const keysWithoutRow = "testdata/snapshot_keys_without_row.txt"

// TestGuardStateRowsCoverSnapshotKeys holds every snapshot key to a state
// row. Per leg it starts the admin-restore instances of the rows, runs every
// Create and compares the export with the one taken before: a key of the leg
// (persist/testdata/snapshot_keys.golden) whose segment did not change must
// be in keysWithoutRow, and a listed key that changed fails until it is
// removed. It needs every row of the leg, so it runs in the Real-user legs.
func TestGuardStateRowsCoverSnapshotKeys(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and execs a binary; skipped in -short")
	}

	root, err := servetest.RepoRoot()
	if err != nil {
		t.Fatal(err)
	}

	keys := readLines(t, filepath.Join(root, "persist", "testdata", "snapshot_keys.golden"))
	listed := map[string]bool{}

	for _, l := range readLines(t, keysWithoutRow) {
		key, issue, _ := strings.Cut(l, " ")
		if issue != "T1" || !slices.Contains(keys, key) {
			t.Errorf("%s: line %q: want \"<snapshot key> T1\" for a key of persist/testdata/snapshot_keys.golden", keysWithoutRow, l)
		}

		listed[key] = true
	}

	for _, leg := range servetest.Legs() {
		t.Run(string(leg), func(t *testing.T) {
			changed := servetest.SnapshotChanges(t, stateRows(), leg)

			for _, k := range keys {
				switch {
				case keyLeg(k) != leg:
				case changed[k] && listed[k]:
					t.Errorf("snapshot key %s now has a state row: remove it from %s", k, keysWithoutRow)
				case !changed[k] && !listed[k]:
					t.Errorf("snapshot key %s: no state row writes it; add a row (or list it in %s with T1)", k, keysWithoutRow)
				}
			}
		})
	}
}

// keyLeg is the CI leg whose rows write snapshot key k.
func keyLeg(k string) servetest.Leg {
	switch first, _, _ := strings.Cut(k, "/"); first {
	case "aws", "aws@<region>":
		return servetest.LegAWS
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

	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	if !slices.IsSorted(lines) || len(slices.Compact(slices.Clone(lines))) != len(lines) {
		t.Errorf("%s: lines must be sorted and unique", path)
	}

	return lines
}

// stateRows is every round-trip table; Run checks that the names are unique
// across them.
func stateRows() []servetest.Case {
	return slices.Concat(awsRows(), azureRows(), databricksRows(), gcpRows(), ociRows(), k8sRows())
}

// noCLIEndpoint is the gap of rows whose instance has no AWS or GCP
// listener (Deferrals row H3-def-snapshot-verbs-plain-http): `cloudemu
// snapshot save` exits "no plain-HTTP endpoint available (start the aws or gcp
// provider)", because the verbs take their admin endpoint only from a
// plain-HTTP AWS or GCP listener; the HTTPS Azure listener and OCI are
// skipped. The fix removes this gap and the rows run cross-process-restore
// strictly.
func noCLIEndpoint() *servetest.Gap {
	return &servetest.Gap{
		Issues:  []string{"H3"},
		Symptom: `no plain-HTTP endpoint available`,
		Modes:   []servetest.Mode{servetest.ModeCrossProcessRestore},
	}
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
