package servicebus_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestEntityNamesIgnoreCaseOverHTTP follows the steps of issue #2768: a queue
// created as src is found as SRC, with the casing it was created with, on the
// ARM API and on the data plane.
func TestEntityNamesIgnoreCaseOverHTTP(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("src")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("PUT queue src = %d, body: %s", r.StatusCode, readBody(t, r))
	}

	get := doRequest(t, srv, http.MethodGet, queueURL("SRC")+apiVer, "")
	if get.StatusCode != http.StatusOK {
		t.Fatalf("GET queue SRC = %d, want 200, body: %s", get.StatusCode, readBody(t, get))
	}

	var got struct {
		Name string `json:"name"`
	}

	if err := json.NewDecoder(get.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	_ = get.Body.Close()

	if got.Name != "src" {
		t.Fatalf("name = %q, want the casing it was created with, src", got.Name)
	}

	send := doRequest(t, srv, http.MethodPost, "/"+nsName+"/Src/messages", "hello")
	if send.StatusCode != http.StatusCreated {
		t.Fatalf("send to Src = %d, want 201, body: %s", send.StatusCode, readBody(t, send))
	}

	_ = send.Body.Close()

	rcv := doRequest(t, srv, http.MethodDelete, "/"+nsName+"/SRC/messages/head", "")
	if body := readBody(t, rcv); rcv.StatusCode != http.StatusOK || body != "hello" {
		t.Fatalf("receive from SRC = %d %q, want 200 hello", rcv.StatusCode, body)
	}

	del := doRequest(t, srv, http.MethodDelete, queueURL("sRc")+apiVer, "")
	if del.StatusCode != http.StatusOK {
		t.Fatalf("DELETE queue sRc = %d, want 200, body: %s", del.StatusCode, readBody(t, del))
	}

	_ = del.Body.Close()

	gone := doRequest(t, srv, http.MethodGet, queueURL("src")+apiVer, "")
	if gone.StatusCode != http.StatusNotFound {
		t.Fatalf("GET queue after delete = %d, want 404", gone.StatusCode)
	}

	_ = gone.Body.Close()
}
