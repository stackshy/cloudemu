package vcr_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/vcr"
)

// TestRecordSetsSafeHeaders checks that a live response passing through the
// recorder carries nosniff and a concrete content type: the handler's own when
// it set one, a non-active default when it did not.
func TestRecordSetsSafeHeaders(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		wantStatus int
		wantCT     string
	}{
		{
			name: "handler content type kept",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"name":"<script>x</script>"}`))
			},
			wantStatus: http.StatusOK,
			wantCT:     "application/json",
		},
		{
			name: "write without header gets default",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("<html><script>x</script></html>"))
			},
			wantStatus: http.StatusOK,
			wantCT:     "application/octet-stream",
		},
		{
			name: "explicit status without content type gets default",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_, _ = w.Write([]byte("<script>x</script>"))
			},
			wantStatus: http.StatusCreated,
			wantCT:     "application/octet-stream",
		},
		{
			name: "text content type kept",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				_, _ = w.Write([]byte("<script>x</script>"))
			},
			wantStatus: http.StatusOK,
			wantCT:     "text/plain; charset=utf-8",
		},
		{
			name: "first status wins",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				w.WriteHeader(http.StatusTeapot)
			},
			wantStatus: http.StatusAccepted,
			wantCT:     "application/octet-stream",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v, err := vcr.New(vcr.Options{Mode: vcr.ModeRecord, CassettePath: filepath.Join(t.TempDir(), "c.json"), Clock: recordClock()})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			resp := doRequest(t, v.Wrap(tc.handler, "aws"), http.MethodGet, "/x", "")
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}

			if got := resp.Header.Get("Content-Type"); got != tc.wantCT {
				t.Fatalf("Content-Type = %q, want %q", got, tc.wantCT)
			}

			if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
				t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
			}
		})
	}
}

// TestRecordKeepsBodyAndStatus checks that the recorder forwards and records
// the handler's bytes unchanged, across several writes, with its status.
func TestRecordKeepsBodyAndStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")

	v, err := vcr.New(vcr.Options{Mode: vcr.ModeRecord, CassettePath: path, Clock: recordClock()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"a":"<b>",`))
		_, _ = w.Write([]byte(`"c":1}`))
	})

	resp := doRequest(t, v.Wrap(h, "azure"), http.MethodPut, "/x", "")

	const want = `{"a":"<b>","c":1}`
	if got := readBody(t, resp); got != want || resp.StatusCode != http.StatusCreated {
		t.Fatalf("live response = %d %q, want 201 %q", resp.StatusCode, got, want)
	}

	if err := v.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	c, err := vcr.LoadCassette(path)
	if err != nil {
		t.Fatalf("LoadCassette: %v", err)
	}

	if len(c.Interactions) != 1 {
		t.Fatalf("interactions = %d, want 1", len(c.Interactions))
	}

	got := c.Interactions[0].Response
	if string(got.Body) != want || got.Status != http.StatusCreated {
		t.Fatalf("recorded = %d %q, want 201 %q", got.Status, got.Body, want)
	}
}

func recordClock() *config.FakeClock { return config.NewFakeClock(time.Unix(1700000000, 0)) }

// TestReplayKeepsHeadContentLength covers a recorded HEAD answer: it has no body,
// so the transport cannot recompute Content-Length on replay, and a client that
// needs the size (aws s3 cp reads HeadObject's Content-Length) must still see it.
// A GET is unchanged: the header is dropped at record time and the replay
// transport derives it from the body again.
func TestReplayKeepsHeadContentLength(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cassette.json")
	clock := config.NewFakeClock(time.Unix(1700000000, 0))

	rec, err := vcr.New(vcr.Options{Mode: vcr.ModeRecord, CassettePath: path, Clock: clock})
	if err != nil {
		t.Fatalf("New record: %v", err)
	}

	const body = "hello\n"

	sizeHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Header().Set("ETag", `"abc"`)
		w.WriteHeader(http.StatusOK)

		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(body))
		}
	})

	// Record through a real server so the recorder sees the same response a
	// client would, then stop it and flush the cassette.
	recSrv := httptest.NewServer(rec.Wrap(sizeHandler, "aws"))
	client := recSrv.Client()

	resp, err := client.Head(recSrv.URL + "/a")
	if err != nil {
		t.Fatalf("record HEAD: %v", err)
	}
	_ = resp.Body.Close()

	resp, err = client.Get(recSrv.URL + "/a")
	if err != nil {
		t.Fatalf("record GET: %v", err)
	}
	if got := readBody(t, resp); got != body {
		t.Fatalf("record GET body = %q, want %q", got, body)
	}

	recSrv.Close()

	if err := rec.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	// The cassette itself: the HEAD interaction keeps Content-Length, the GET
	// interaction still does not.
	cas, err := vcr.LoadCassette(path)
	if err != nil {
		t.Fatalf("LoadCassette: %v", err)
	}

	for i := range cas.Interactions {
		inter := cas.Interactions[i]
		got := inter.Response.Headers.Get("Content-Length")

		switch inter.Request.Method {
		case http.MethodHead:
			if got != strconv.Itoa(len(body)) {
				t.Fatalf("recorded HEAD Content-Length = %q, want %d", got, len(body))
			}
		case http.MethodGet:
			if got != "" {
				t.Fatalf("recorded GET Content-Length = %q, want it dropped", got)
			}
		}
	}

	// Replay over a real server with a backend that must never be reached.
	play, err := vcr.New(vcr.Options{Mode: vcr.ModeReplay, CassettePath: path, Strict: true})
	if err != nil {
		t.Fatalf("New replay: %v", err)
	}

	backendCalls := 0
	playSrv := httptest.NewServer(play.Wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backendCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}), "aws"))
	defer playSrv.Close()

	playClient := playSrv.Client()

	resp, err = playClient.Head(playSrv.URL + "/a")
	if err != nil {
		t.Fatalf("replay HEAD: %v", err)
	}
	_ = resp.Body.Close()

	if got := resp.Header.Get("Content-Length"); got != strconv.Itoa(len(body)) {
		t.Fatalf("replay HEAD Content-Length = %q, want %d", got, len(body))
	}

	if resp.ContentLength != int64(len(body)) {
		t.Fatalf("replay HEAD ContentLength = %d, want %d", resp.ContentLength, len(body))
	}

	if got := resp.Header.Get("ETag"); got != `"abc"` {
		t.Fatalf("replay HEAD ETag = %q, want the recorded one", got)
	}

	resp, err = playClient.Get(playSrv.URL + "/a")
	if err != nil {
		t.Fatalf("replay GET: %v", err)
	}

	if got := readBody(t, resp); got != body {
		t.Fatalf("replay GET body = %q, want %q", got, body)
	}

	if resp.ContentLength != int64(len(body)) {
		t.Fatalf("replay GET ContentLength = %d, want %d", resp.ContentLength, len(body))
	}

	if backendCalls != 0 {
		t.Fatalf("replay backend calls = %d, want 0", backendCalls)
	}
}
