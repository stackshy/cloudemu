package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	servicesStep   = 10  // "230+ services" is rounded down to a multiple of 10
	operationsStep = 100 // "4,300+ operations" is rounded down to a multiple of 100
)

var numberPatterns = []struct { //nolint:gochecknoglobals // the wording the pages share
	key string
	re  *regexp.Regexp
}{
	{"services", regexp.MustCompile(`(\d[\d,]*)\+ services`)},
	{"operations", regexp.MustCompile(`(\d[\d,]*)\+ operations`)},
	{"aws", regexp.MustCompile(`(\d[\d,]*) AWS\b`)},
	{"azure", regexp.MustCompile(`(\d[\d,]*) Azure\b`)},
	{"gcp", regexp.MustCompile(`(\d[\d,]*) Google Cloud\b`)},
	{"oci", regexp.MustCompile(`(\d[\d,]*) OCI\b`)},
}

// coverageNumbers counts the services per cloud and the operations in the
// committed coverage.json, as the pages write them.
func coverageNumbers(t *testing.T, root string) map[string]string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(root, "docs", "coverage", "coverage.json"))
	if err != nil {
		t.Fatal(err)
	}

	var services []Service
	if err := json.Unmarshal(data, &services); err != nil {
		t.Fatal(err)
	}

	perCloud := map[string]int{}
	total, operations := 0, 0

	for i := range services {
		operations += len(services[i].Operations)

		for cloud := range services[i].Providers {
			perCloud[cloud]++
			total++
		}
	}

	numbers := map[string]string{
		"services":   thousands(total / servicesStep * servicesStep),
		"operations": thousands(operations / operationsStep * operationsStep),
	}
	for cloud, n := range perCloud {
		numbers[cloud] = thousands(n)
	}

	return numbers
}

func thousands(n int) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}

	return fmt.Sprintf("%d,%03d", n/1000, n%1000)
}

// wrongNumbers lists every number in text that differs from want, and every
// number of want the text does not state at all.
func wrongNumbers(text string, want map[string]string) []string {
	var wrong []string

	for _, p := range numberPatterns {
		if want[p.key] == "" {
			continue
		}

		found := p.re.FindAllStringSubmatch(text, -1)
		if len(found) == 0 {
			wrong = append(wrong, fmt.Sprintf("the number of %s is missing, want %s", p.key, want[p.key]))
		}

		for _, m := range found {
			if m[1] != want[p.key] {
				wrong = append(wrong, fmt.Sprintf("%q, want %s", m[0], want[p.key]))
			}
		}
	}

	return wrong
}

// TestPagesStateCoverageNumbers keeps the numbers people and agents read first
// equal to coverage.json.
func TestPagesStateCoverageNumbers(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}

	all := coverageNumbers(t, root)

	for page, want := range map[string]map[string]string{
		"README.md":            all,
		"llms.txt":             all,
		"docs/capabilities.md": all,
		"docs/oci-services.md": {"oci": all["oci"]},
	} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(page)))
		if err != nil {
			t.Fatal(err)
		}

		for _, w := range wrongNumbers(string(data), want) {
			t.Errorf("%s: %s", page, w)
		}
	}
}

func TestWrongNumbers(t *testing.T) {
	want := map[string]string{"services": "230", "operations": "4,300", "aws": "77", "azure": "86", "gcp": "60", "oci": "10"}
	good := "230+ services, 4,300+ operations: 77 AWS, 86 Azure, 60 Google Cloud and 10 OCI services"

	if got := wrongNumbers(good, want); len(got) != 0 {
		t.Errorf("correct text reported: %v", got)
	}

	for _, change := range [][2]string{
		{"230+", "240+"}, {"4,300+", "4,200+"}, {"77 AWS", "78 AWS"}, {"86 Azure", "78 Azure"},
		{"60 Google", "57 Google"}, {"10 OCI", "11 OCI"}, {"77 AWS, ", ""},
	} {
		if got := wrongNumbers(strings.Replace(good, change[0], change[1], 1), want); len(got) != 1 {
			t.Errorf("%q for %q: got %v, want one finding", change[1], change[0], got)
		}
	}
}
