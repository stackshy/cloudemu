package main

import (
	"strings"
	"testing"
)

// renderOne renders a single service block for the given rows.
func renderOne(service string, rows []entry) string {
	var b strings.Builder

	renderService(&b, service, rows)

	return b.String()
}

func TestRenderService_PerLanguageSummary(t *testing.T) {
	cases := []struct {
		name       string
		rows       []entry
		wantLines  []string // substrings that must appear
		absentText []string // substrings that must NOT appear
	}{
		{
			name: "go only renders a single language row",
			rows: []entry{
				{Service: "cache", Operation: "CreateCache", Providers: map[string]cell{
					"aws": {Native: "ElastiCache", Clients: map[string]string{"sdkGo": sdkPass}},
					"gcp": {Native: "Memorystore", Clients: map[string]string{"sdkGo": sdkPass}},
				}},
				{Service: "cache", Operation: "Get", Providers: map[string]cell{
					"aws": {Native: "ElastiCache"},
					"gcp": {Native: "Memorystore"},
				}},
			},
			wantLines: []string{
				"**AWS (ElastiCache)**: 1 of 2 operations tested",
				"**GCP (Memorystore)**: 1 of 2 operations tested",
				"- Tested with Go: `CreateCache`\n",
				"- Not tested yet: `Get`\n",
			},
			absentText: []string{"Python", "Not available"},
		},
		{
			name: "multiple languages each get their own row, untested omitted",
			rows: []entry{
				{Service: "storage", Operation: "PutObject", Providers: map[string]cell{
					"aws": {Native: "S3", Clients: map[string]string{"sdkGo": sdkPass, "sdkPython": sdkPass}},
				}},
				{Service: "storage", Operation: "GetObject", Providers: map[string]cell{
					"aws": {Native: "S3", Clients: map[string]string{"sdkGo": sdkPass}},
				}},
			},
			wantLines: []string{
				"**AWS (S3)**: 2 of 2 operations tested",
				"- Tested with Go: `PutObject`, `GetObject`\n- Tested with Python: `PutObject`\n",
			},
			// Go is listed before Python (clientOrder); Java has no data so no row.
			absentText: []string{"Java", ".NET"},
		},
		{
			name: "unknown client falls back to its raw key after known ones",
			rows: []entry{
				{Service: "queue", Operation: "SendMessage", Providers: map[string]cell{
					"aws": {Native: "SQS", Clients: map[string]string{"sdkGo": sdkPass, "sdkRust": sdkPass}},
				}},
			},
			wantLines: []string{
				"- Tested with Go: `SendMessage`\n- Tested with sdkRust: `SendMessage`\n",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := renderOne(strings.Split(tc.rows[0].Service, "|")[0], tc.rows)

			for _, want := range tc.wantLines {
				if !strings.Contains(out, want) {
					t.Errorf("rendered output missing %q\n---\n%s", want, out)
				}
			}

			for _, absent := range tc.absentText {
				if strings.Contains(out, absent) {
					t.Errorf("rendered output unexpectedly contains %q\n---\n%s", absent, out)
				}
			}
		})
	}
}

// TestRenderService_CellSymbols asserts that only a passing client makes an
// operation tested, and that an operation one provider lacks is named there.
func TestRenderService_CellSymbols(t *testing.T) {
	rows := []entry{
		{Service: "dns", Operation: "CreateZone", Providers: map[string]cell{
			"aws": {Native: "Route53", Clients: map[string]string{"sdkGo": sdkPass}},
			"gcp": {Native: "CloudDNS", Clients: map[string]string{"sdkGo": "fail"}},
		}},
		{Service: "dns", Operation: "ListZones", Providers: map[string]cell{
			"aws": {Native: "Route53"},
		}},
	}

	want := "## dns\n\n" +
		"**AWS (Route53)**: 1 of 2 operations tested\n\n- Tested with Go: `CreateZone`\n- Not tested yet: `ListZones`\n\n" +
		"**GCP (CloudDNS)**: 0 of 1 operations tested\n\n- Not tested yet: `CreateZone`\n- Not available: `ListZones`\n\n"

	if got := renderOne("dns", rows); got != want {
		t.Errorf("rendered service:\n%s\nwant:\n%s", got, want)
	}
}

// TestOrderedClients keeps known clients in clientOrder and sorts unknowns last.
func TestOrderedClients(t *testing.T) {
	byClient := map[string][]string{
		"sdkPython": {"Get"},
		"sdkGo":     {"Get"},
		"sdkZeta":   {"Get"},
		"sdkAlpha":  {"Get"},
	}

	got := orderedClients(byClient)
	want := []string{"sdkGo", "sdkPython", "sdkAlpha", "sdkZeta"}

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("orderedClients = %v, want %v", got, want)
	}
}
