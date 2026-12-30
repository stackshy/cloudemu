package azure_test

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	azureserver "github.com/stackshy/cloudemu/v2/server/azure"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals/*.golden from today's answers")

const (
	refusalAccount = "00000000-0000-0000-0000-000000000000"
	refusalSub     = "https://management.azure.com/subscriptions/" + refusalAccount
)

// rawCall is one request of a testdata/refusals/*.req file: a "# name" line, a
// "METHOD url" line, header lines, then the body. Blank lines separate calls.
// In a url, rg: and rg2: stand for the providers of two resource groups and
// sub: for the subscription. A \r\n written out in a body is a line break.
type rawCall struct {
	name, method, url string
	header            [][2]string
	body              string
}

func parseCalls(t *testing.T, text string) []rawCall {
	t.Helper()

	var (
		out     []rawCall
		header  = regexp.MustCompile(`^([A-Za-z][A-Za-z-]*): (.*)$`)
		aliases = strings.NewReplacer("rg:", refusalSub+"/resourceGroups/rg/providers/",
			"rg2:", refusalSub+"/resourceGroups/rg2/providers/", "sub:", refusalSub+"/")
	)

	for _, block := range strings.Split(strings.TrimSpace(text), "\n\n") {
		lines := strings.Split(block, "\n")
		if len(lines) < 2 || !strings.HasPrefix(lines[0], "# ") {
			t.Fatalf("malformed call:\n%s", block)
		}

		method, url, _ := strings.Cut(lines[1], " ")
		c := rawCall{name: lines[0][2:], method: method, url: aliases.Replace(url)}

		rest := lines[2:]
		for len(rest) > 0 {
			m := header.FindStringSubmatch(rest[0])
			if m == nil {
				break
			}

			c.header = append(c.header, [2]string{m[1], m[2]})
			rest = rest[1:]
		}

		c.body = strings.ReplaceAll(aliases.Replace(strings.Join(rest, "\r\n")), `\r\n`, "\r\n")
		out = append(out, c)
	}

	return out
}

// TestRefusalsGolden pins, byte for byte, what a client gets for requests a
// service refuses, and the defaults it answers. The rules live in the
// providers; the answers stay the same. A call named "setup" pins its status only.
func TestRefusalsGolden(t *testing.T) {
	files, err := filepath.Glob("testdata/refusals/*.req")
	if err != nil || len(files) == 0 {
		t.Fatalf("no request files: %v", err)
	}

	for _, file := range files {
		t.Run(strings.TrimSuffix(filepath.Base(file), ".req"), func(t *testing.T) {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}

			got := answers(parseCalls(t, string(text)))
			golden := strings.TrimSuffix(file, ".req") + ".golden"

			if *updateRefusals {
				if err := os.WriteFile(golden, got, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}

			if !bytes.Equal(got, want) {
				t.Errorf("the answers changed, got:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// answers sends calls to a new server and returns what it answered.
func answers(calls []rawCall) []byte {
	clock := config.NewFakeClock(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	h := azureserver.NewFromProvider(cloudemu.NewAzure(config.WithClock(clock), config.WithAccountID(refusalAccount)))

	var got bytes.Buffer

	send := func(c *rawCall) *httptest.ResponseRecorder {
		r := httptest.NewRequest(c.method, c.url, strings.NewReader(c.body))
		for _, kv := range c.header {
			r.Header.Add(kv[0], kv[1])
		}

		if r.Header.Get("Content-Type") == "" && c.body != "" {
			r.Header.Set("Content-Type", "application/json")
		}

		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)

		return w
	}

	for _, rg := range []string{"rg", "rg2"} {
		url := refusalSub + "/resourcegroups/" + rg + "?api-version=2021-04-01"
		send(&rawCall{method: http.MethodPut, url: url, body: `{"location":"eastus"}`})
	}

	for i := range calls {
		w := send(&calls[i])

		if strings.HasPrefix(calls[i].name, "setup") {
			fmt.Fprintf(&got, "== %s\n%d\n", calls[i].name, w.Code)
			continue
		}

		fmt.Fprintf(&got, "== %s\n%d %s\n%s\n", calls[i].name, w.Code,
			cmp.Or(w.Header().Get("X-Ms-Error-Code"), w.Header().Get("Content-Type"), "-"), bytes.TrimSpace(w.Body.Bytes()))
	}

	return got.Bytes()
}
