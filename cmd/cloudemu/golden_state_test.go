//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/persist"
)

// goldenState is the AdminRestore export of every state row's Create step
// (servetest.CreateExport). WS1's golden tool is the one way to write it:
//
//	CLOUDEMU_BIN=<bin> go test -count=1 -run TestGoldenStateRestores ./cmd/cloudemu -update
//	go test -count=1 -run TestGuardFormatBump ./persist -update
//	go test -count=1 -run TestGuardSnapshotKeys ./persist -update
const goldenState = "testdata/state_golden.json"

// TestGoldenStateRestores restores the golden state into a fresh serve
// instance and exports it again: every key path of the golden must come back
// with the same JSON type and value. Fields the export adds are allowed. The
// golden's times are moved to now first, so state that expires does not make
// the test fail once the file is an hour old.
func TestGoldenStateRestores(t *testing.T) {
	servetest.SkipInShort(t, "builds and execs a binary")

	if *updateGoldens {
		updateGoldenState(t, servetest.CreateExport(t, stateRows()))
	}

	golden := freshGoldenState(t)

	inst := servetest.Start(t, servetest.WithLeg(servetest.LegOther),
		servetest.WithProviders(servetest.AWS, servetest.Azure, servetest.GCP, servetest.OCI, servetest.K8s))

	code, body, err := inst.Admin().Restore(t.Context(), golden)
	if err != nil || code != http.StatusOK {
		t.Fatalf("restore the golden state: %d %s %v", code, body, err)
	}

	got, err := inst.Admin().Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range servetest.Contains(golden, got) {
		t.Error(d)
	}
}

// freshGoldenState reads the golden without its meta, which an export of the
// admin endpoint does not have, and with its times moved from meta.createdAt to
// now, by whole minutes: metric points are kept at the start of a minute. The cluster CA is a new one, because the golden holds no private key.
func freshGoldenState(t *testing.T) []byte {
	t.Helper()

	snap, err := persist.ReadFile(goldenState)
	if err != nil {
		t.Fatal(err)
	}

	if snap.Meta == nil {
		t.Fatalf("%s has no meta.createdAt; rewrite it with -update", goldenState)
	}

	taken, err := time.Parse(time.RFC3339, snap.Meta.CreatedAt)
	if err != nil {
		t.Fatalf("%s: meta.createdAt: %v", goldenState, err)
	}

	snap.Meta = nil

	if snap.Providers["kubernetes"].Services["pki"], err = servetest.FreshClusterCA(taken); err != nil {
		t.Fatal(err)
	}

	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	fresh, err := servetest.ShiftTimes(b, taken, taken.Add(time.Since(taken).Truncate(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}

	return fresh
}

// updateGoldenState writes export as the golden, with the time it was taken,
// unless the golden already has the same key paths: an export holds fresh
// timestamps and random ids, so a rewrite with the same layout would only
// churn the file.
func updateGoldenState(t *testing.T, export []byte) {
	t.Helper()

	snap, err := persist.Decode(export)
	if err != nil {
		t.Fatal(err)
	}

	snap.Meta = &persist.Meta{CreatedAt: time.Now().UTC().Format(time.RFC3339)}

	export, err = json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}

	// Rows make real key pairs. The file needs a string there, not a private
	// key in the repository.
	export = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`).
		ReplaceAll(export, []byte("private key left out"))

	want, err := servetest.KeyPaths(export)
	if err != nil {
		t.Fatal(err)
	}

	if old, err := os.ReadFile(goldenState); err == nil {
		if have, err := servetest.KeyPaths(old); err == nil && slices.Equal(have, want) {
			return
		}
	}

	var out bytes.Buffer
	if err := json.Indent(&out, export, "", "  "); err != nil {
		t.Fatal(err)
	}

	out.WriteByte('\n')

	if err := os.WriteFile(goldenState, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}
