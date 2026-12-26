package archguard

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	compatFile   = "docs/compat/compat.json"
	coverageFile = "docs/coverage/coverage.json"
)

// TestGuardCompatCellsOnlyGrow keeps an operation that a real SDK proved
// proven: every provider, service, operation and client that is "pass" in
// docs/compat/compat.json on the base branch is still "pass". compatgen
// writes what the suite recorded, so deleting a compat test and committing
// the new matrix would pass otherwise. A cell may go only with its operation:
// TestGuardDriverMethodsOnlyGrow decides whether that may go.
func TestGuardCompatCellsOnlyGrow(t *testing.T) {
	root, base := baseRevision(t)

	baseText, ok := gitShow(t, root, base, compatFile)
	if !ok {
		return
	}

	read := func(file string) string {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}

		return string(b)
	}

	lost, err := lostCells(baseText, read(compatFile), read(coverageFile))
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range lost {
		t.Errorf("%s: %s was proven with a real SDK and is not any more. Put its compat test back and run "+
			"go run ./internal/compatgen.", compatFile, c)
	}
}

// lostCells lists the cells that pass in base and not in head, but for the
// operations coverage no longer has.
func lostCells(base, head, coverage string) ([]string, error) {
	was, err := passingCells(base)
	if err != nil {
		return nil, err
	}

	is, err := passingCells(head)
	if err != nil {
		return nil, err
	}

	exists, err := coveredOperations(coverage)
	if err != nil {
		return nil, err
	}

	var out []string

	for _, c := range slices.Sorted(maps.Keys(was)) {
		if _, ok := is[c]; !ok && exists[was[c]] {
			out = append(out, c)
		}
	}

	return out, nil
}

// passingCells maps each "<provider> <service>.<operation> (<client>)" that
// passes to its operation, "<provider> <service>.<operation>".
func passingCells(text string) (map[string]string, error) {
	var entries []struct {
		Service, Operation string
		Providers          map[string]struct{ Clients map[string]string }
	}

	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		return nil, err
	}

	out := map[string]string{}

	for _, e := range entries {
		for provider, cell := range e.Providers {
			for client, status := range cell.Clients {
				if op := provider + " " + e.Service + "." + e.Operation; status == "pass" {
					out[op+" ("+client+")"] = op
				}
			}
		}
	}

	return out, nil
}

// coveredOperations lists every "<provider> <service>.<operation>" of
// docs/coverage/coverage.json, which is generated from the driver interfaces.
func coveredOperations(text string) (map[string]bool, error) {
	var services []struct {
		Service    string
		Operations []struct{ Name string }
		Providers  map[string]string
	}

	if err := json.Unmarshal([]byte(text), &services); err != nil {
		return nil, err
	}

	out := map[string]bool{}

	for _, s := range services {
		for provider := range s.Providers {
			for _, op := range s.Operations {
				out[provider+" "+s.Service+"."+op.Name] = true
			}
		}
	}

	return out, nil
}

// TestCompatCellsOnlyGrowCatches proves a cell that stops passing fails, also
// when its whole service left the matrix, and that a new cell, an unproven
// operation and a removed operation pass.
func TestCompatCellsOnlyGrowCatches(t *testing.T) {
	const (
		coverage = `[{"service":"cache","operations":[{"name":"Get"},{"name":"Set"}],"providers":{"aws":"ElastiCache","gcp":"Memorystore"}}]`
		get      = `{"service":"cache","operation":"Get","providers":{"aws":{"native":"E","clients":{"sdkGo":"pass","boto3":"pass"}},` +
			`"gcp":{"native":"M"}},"status":"green"}`
		set = `{"service":"cache","operation":"Set","providers":{"aws":{"native":"E","clients":{"sdkGo":"pass"}}},"status":"green"}`
	)

	base := "[" + get + "," + set + "]"

	for name, tc := range map[string]struct {
		head, coverage string
		want           []string
	}{
		"same":              {base, coverage, nil},
		"new-cell":          {strings.Replace(base, `"gcp":{"native":"M"}`, `"gcp":{"native":"M","clients":{"sdkGo":"pass"}}`, 1), coverage, nil},
		"test-deleted":      {strings.Replace(base, `"clients":{"sdkGo":"pass"}`, `"clients":{}`, 1), coverage, []string{"aws cache.Set (sdkGo)"}},
		"client-dropped":    {strings.Replace(base, `,"boto3":"pass"`, "", 1), coverage, []string{"aws cache.Get (boto3)"}},
		"service-gone":      {"[]", coverage, []string{"aws cache.Get (boto3)", "aws cache.Get (sdkGo)", "aws cache.Set (sdkGo)"}},
		"operation-removed": {"[" + get + "]", strings.Replace(coverage, `,{"name":"Set"}`, "", 1), nil},
		"not-passing":       {strings.Replace(base, `"clients":{"sdkGo":"pass"}`, `"clients":{"sdkGo":"fail"}`, 1), coverage, []string{"aws cache.Set (sdkGo)"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := lostCells(base, tc.head, tc.coverage)
			if err != nil {
				t.Fatal(err)
			}

			checkProblems(t, got, tc.want)
		})
	}
}
