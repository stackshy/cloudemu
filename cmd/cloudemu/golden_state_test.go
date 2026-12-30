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
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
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
// the test fail once the file is an hour old. The end marker sums up the values,
// so it is left out of the comparison.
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

	var want map[string]json.RawMessage
	if err := json.Unmarshal(golden, &want); err != nil {
		t.Fatal(err)
	}

	delete(want, "end")

	wanted, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}

	for _, d := range servetest.Contains(wanted, got) {
		t.Error(d)
	}
}

// freshGoldenState reads the golden without its meta, which an export of the
// admin endpoint does not have, and with its times moved from meta.createdAt to
// the coming minute. They move by whole minutes, because metric points are kept
// at the start of a minute, and not to the past: an alarm evaluated a minute ago
// is due, and the server evaluates it again during the restore. The cluster CA
// is a new one, because the golden holds no private key.
func freshGoldenState(t *testing.T) []byte {
	t.Helper()

	f, err := os.Open(goldenState)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	state, err := persist.ReadBundle(f)
	if err != nil {
		t.Fatal(err)
	}

	if state.Meta.CreatedAt == "" {
		t.Fatalf("%s has no meta.createdAt; rewrite it with -update", goldenState)
	}

	taken, err := time.Parse(time.RFC3339, state.Meta.CreatedAt)
	if err != nil {
		t.Fatalf("%s: meta.createdAt: %v", goldenState, err)
	}

	state.Meta = persist.Meta{}

	if state.Providers["kubernetes"]["pki"], err = servetest.FreshClusterCA(taken); err != nil {
		t.Fatal(err)
	}

	next := taken.Add(time.Since(taken).Truncate(time.Minute) + time.Minute)

	err = shiftTimes(state, taken, next)
	if err != nil {
		t.Fatal(err)
	}

	fresh, err := persisttest.Bundle(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}

	return fresh
}

// shiftTimes moves the times in every service of state (servetest.ShiftTimes).
func shiftTimes(state *persist.Capture, from, to time.Time) (err error) {
	for _, services := range state.Providers {
		for name, segment := range services {
			if services[name], err = servetest.ShiftTimes(segment, from, to); err != nil {
				return err
			}
		}
	}

	return nil
}

// updateGoldenState writes export as the golden, with the time it was taken,
// unless the golden already has the same key paths: an export holds fresh
// timestamps and random ids, so a rewrite with the same layout would only
// churn the file.
func updateGoldenState(t *testing.T, export []byte) {
	t.Helper()

	state, err := persist.ReadBundle(bytes.NewReader(export))
	if err != nil {
		t.Fatal(err)
	}

	state.Meta.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	// Rows make real key pairs. The file needs a string there, not a private
	// key in the repository.
	privateKey := regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----.*?-----END [A-Z ]*PRIVATE KEY-----`)

	for _, services := range state.Providers {
		for name, segment := range services {
			services[name] = privateKey.ReplaceAll(segment, []byte("private key left out"))
		}
	}

	export, err = persisttest.Bundle(t.Context(), state)
	if err != nil {
		t.Fatal(err)
	}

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
