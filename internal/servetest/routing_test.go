package servetest

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeGolden writes body to a routing golden file in a temp dir.
func writeGolden(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "routing_golden.txt")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

// TestReadRoutingGolden checks the row format: sections, comments, headers,
// sigv4=, body=, backquotes and expected-after.
func TestReadRoutingGolden(t *testing.T) {
	path := writeGolden(t, "# a comment\n\n"+
		"GET - /v1/x -> *a.Handler\n"+
		"[seeded]\n"+
		"POST h1.example.com /?q=1 sigv4=sqs Content-Type:text/plain `X-Two:a b` `body=x y` -> *b.Handler expected-after sqs\n")

	rows, err := ReadRoutingGolden(path)
	if err != nil {
		t.Fatal(err)
	}

	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}

	first, second := rows[0], rows[1]
	if first.Line != 3 || first.Section != "" || first.Winner != "*a.Handler" || first.ExpectedAfter != "" {
		t.Errorf("first row = %+v", first)
	}

	if second.Section != "seeded" || second.Host != "h1.example.com" || second.Target != "/?q=1" ||
		second.Body != "x y" || second.Winner != "*b.Handler" || second.ExpectedAfter != "sqs" {
		t.Errorf("second row = %+v", second)
	}

	req := second.Request()
	if req.Host != "h1.example.com" || req.URL.Query().Get("q") != "1" || req.Header.Get("X-Two") != "a b" ||
		req.Header.Get("Content-Type") != "text/plain" || req.Header.Get("X-Amz-Date") != sigV4Date ||
		req.Header.Get("Authorization") != SigV4Authorization("sqs") {
		t.Errorf("request = %s %s %v", req.Host, req.URL, req.Header)
	}

	if !strings.Contains(second.Name(), "[seeded] line 5: POST h1.example.com/?q=1") {
		t.Errorf("name = %q", second.Name())
	}

	if got := first.Request().Host; got != "example.com" {
		t.Errorf("host - gives %q, want the default example.com", got)
	}
}

// TestReadRoutingGoldenRejects checks each broken row is an ErrBadRoutingRow.
func TestReadRoutingGoldenRejects(t *testing.T) {
	for _, line := range []string{
		"GET /v1/x -> *a.Handler",
		"GET - /v1/x *a.Handler",
		"GET - /v1/x -> *a.Handler extra",
		"GET - /v1/x -> *a.Handler expected-before b",
		"GET - /v1/x nocolon -> *a.Handler",
		"GET - /v1/x `X-A:b -> *a.Handler",
	} {
		if _, err := ReadRoutingGolden(writeGolden(t, line+"\n")); !errors.Is(err, ErrBadRoutingRow) {
			t.Errorf("%q: err = %v, want ErrBadRoutingRow", line, err)
		}
	}
}

// TestCheckRoutingGoldenUpdate checks -update rewrites only rows without an
// expected-after value and keeps everything else in the file as written.
func TestCheckRoutingGoldenUpdate(t *testing.T) {
	const body = "# keep\nGET - /a -> ?\n\n" +
		"GET - /b `X-A:b c` -> old expected-after new\n" +
		"GET - /c -> same\n"

	path := writeGolden(t, body)

	rows := CheckRoutingGolden(t, path, true, func(r RoutingRow) string {
		switch r.Target {
		case "/b":
			return "old"
		case "/c":
			return "same"
		}

		return "won" + r.Target
	})

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	want := "# keep\nGET - /a -> won/a\n\n" +
		"GET - /b `X-A:b c` -> old expected-after new\n" +
		"GET - /c -> same\n"
	if string(b) != want {
		t.Errorf("file after update:\n%s\nwant:\n%s", b, want)
	}

	if rows[0].Winner != "won/a" || rows[1].Winner != "old" {
		t.Errorf("returned winners = %q, %q", rows[0].Winner, rows[1].Winner)
	}
}

// TestCheckRoutingGoldenReports checks a changed winner and an expected-after
// row whose winner moved both fail, with update or without.
func TestCheckRoutingGoldenReports(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		update     bool
	}{
		{"changed winner", "GET - /a -> old\n", false},
		{"pinned row under update", "GET - /a -> old expected-after new\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recordingTB{TB: t}
			CheckRoutingGolden(rec, writeGolden(t, tc.body), tc.update, func(RoutingRow) string { return "new" })

			if len(rec.errors) != 1 {
				t.Errorf("errors = %q, want one", rec.errors)
			}
		})
	}
}

// TestCheckRoutingCoverage checks a handler no row reaches is reported.
func TestCheckRoutingCoverage(t *testing.T) {
	rows := []RoutingRow{{Winner: "*http.ServeMux"}}
	rec := &recordingTB{TB: t}

	CheckRoutingCoverage(rec, rows, []http.Handler{http.NewServeMux(), http.NotFoundHandler()})

	if len(rec.errors) != 1 || !strings.Contains(rec.errors[0], "http.HandlerFunc") {
		t.Errorf("errors = %q, want one naming http.HandlerFunc", rec.errors)
	}
}

// recordingTB records Errorf calls instead of failing the test.
type recordingTB struct {
	testing.TB
	errors []string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}
