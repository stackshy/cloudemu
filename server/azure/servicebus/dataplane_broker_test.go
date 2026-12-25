package servicebus_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

var lockTokenGUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// TestDataPlanePeekLockBrokerProperties covers the broker-assigned properties
// a peek-lock returns, the custom properties echoed as headers, and the
// absolute Location built from the sender's MessageId and a GUID lock token.
func TestDataPlanePeekLockBrokerProperties(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("bp")+apiVer, `{"properties":{}}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}

	for i, id := range []string{"first", "my id"} {
		r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/bp/messages", "m", map[string]string{
			"BrokerProperties":       `{"MessageId":"` + id + `"}`,
			"Priority":               "High",
			"Count":                  "3",
			"X-Ms-Client-Request-Id": "req-1",
		})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("send %d = %d", i, r.StatusCode)
		}
	}

	// Receive and delete the first so the second carries SequenceNumber 2.
	_ = readBody(t, doRequest(t, srv, http.MethodDelete, "/"+nsName+"/bp/messages/head", ""))

	lock := doRequest(t, srv, http.MethodPost, "/"+nsName+"/bp/messages/head", "")
	_ = readBody(t, lock)

	props := brokerHeader(t, lock)
	if props["SequenceNumber"] != float64(2) || props["DeliveryCount"] != float64(1) || props["State"] != "Active" {
		t.Fatalf("BrokerProperties = %v, want SequenceNumber 2, DeliveryCount 1, State Active", props)
	}

	for _, k := range []string{"EnqueuedTimeUtc", "LockedUntilUtc"} {
		s, _ := props[k].(string)
		if _, err := time.Parse(http.TimeFormat, s); err != nil {
			t.Fatalf("%s = %v, want an HTTP date", k, props[k])
		}
	}

	if ttl, _ := props["TimeToLive"].(float64); ttl < 9e11 {
		t.Fatalf("TimeToLive = %v, want TimeSpan.MaxValue seconds", props["TimeToLive"])
	}

	token, _ := props["LockToken"].(string)
	if !lockTokenGUID.MatchString(token) {
		t.Fatalf("LockToken = %q, want a GUID", token)
	}

	if want := srv.URL + "/" + nsName + "/bp/messages/my%20id/" + token; lock.Header.Get("Location") != want {
		t.Fatalf("Location = %q, want %q", lock.Header.Get("Location"), want)
	}

	if lock.Header.Get("Priority") != `"High"` || lock.Header.Get("Count") != "3" {
		t.Fatalf("custom headers Priority=%q Count=%q", lock.Header.Get("Priority"), lock.Header.Get("Count"))
	}

	if lock.Header.Get("X-Ms-Client-Request-Id") != "" {
		t.Fatal("transport header echoed as a custom property")
	}

	if r := doRequest(t, srv, http.MethodDelete, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusOK {
		t.Fatalf("complete via Location = %d", r.StatusCode)
	}
}

// TestDataPlaneDeadLetterReasonAndCounts checks a message dead-lettered for
// exceeding maxDeliveryCount carries DeadLetterReason and
// DeadLetterErrorDescription, and that countDetails reports active,
// dead-lettered and scheduled messages separately.
func TestDataPlaneDeadLetterReasonAndCounts(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("dl")+apiVer,
		`{"properties":{"maxDeliveryCount":1}}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}

	later := time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)
	sends := []map[string]string{
		{"BrokerProperties": `{"MessageId":"poison"}`},
		{"BrokerProperties": `{"MessageId":"later","ScheduledEnqueueTimeUtc":"` + later + `"}`},
	}

	for _, hdr := range sends {
		if r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/dl/messages", "m", hdr); r.StatusCode != http.StatusCreated {
			t.Fatalf("send = %d", r.StatusCode)
		}
	}

	lock := doRequest(t, srv, http.MethodPost, "/"+nsName+"/dl/messages/head", "")
	_ = readBody(t, lock)

	if r := doRequest(t, srv, http.MethodPut, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusOK {
		t.Fatalf("abandon = %d", r.StatusCode)
	}

	// The last allowed delivery was abandoned, so the message moves at once,
	// with no further receive, and its lock is gone.
	assertQueueCounts(t, srv, "dl", map[string]int64{
		"activeMessageCount": 0, "deadLetterMessageCount": 1, "scheduledMessageCount": 1, "messageCount": 2,
	})

	gone := doRequest(t, srv, http.MethodDelete, lock.Header.Get("Location"), "")
	if body := readBody(t, gone); gone.StatusCode != http.StatusNotFound || !strings.Contains(body, "<Code>404</Code>") {
		t.Fatalf("complete after abandon = %d %s, want 404 XML", gone.StatusCode, body)
	}

	if r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/dl/messages/head", ""); r.StatusCode != http.StatusNoContent {
		t.Fatalf("second receive = %d, want 204 (dead-lettered)", r.StatusCode)
	}

	if r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/dl/messages", "fresh"); r.StatusCode != http.StatusCreated {
		t.Fatalf("send fresh = %d", r.StatusCode)
	}

	assertQueueCounts(t, srv, "dl", map[string]int64{
		"activeMessageCount": 1, "deadLetterMessageCount": 1, "scheduledMessageCount": 1, "messageCount": 3,
	})

	dlq := doRequest(t, srv, http.MethodDelete, "/"+nsName+"/dl/$DeadLetterQueue/messages/head", "")
	_ = readBody(t, dlq)

	if got := dlq.Header.Get("DeadLetterReason"); got != `"MaxDeliveryCountExceeded"` {
		t.Fatalf("DeadLetterReason = %q", got)
	}

	if !strings.Contains(dlq.Header.Get("DeadLetterErrorDescription"), "1 delivery attempts") {
		t.Fatalf("DeadLetterErrorDescription = %q", dlq.Header.Get("DeadLetterErrorDescription"))
	}

	if props := brokerHeader(t, dlq); props["SequenceNumber"] != float64(1) || props["DeliveryCount"] != float64(2) {
		t.Fatalf("DLQ BrokerProperties = %v, want the original SequenceNumber 1 and DeliveryCount 2 (one main-queue delivery plus this one)",
			props)
	}
}

func assertQueueCounts(t *testing.T, srv *httptest.Server, queue string, want map[string]int64) {
	t.Helper()

	var q struct {
		Properties struct {
			MessageCount int64            `json:"messageCount"`
			CountDetails map[string]int64 `json:"countDetails"`
		} `json:"properties"`
	}

	body := readBody(t, doRequest(t, srv, http.MethodGet, queueURL(queue)+apiVer, ""))
	if err := json.Unmarshal([]byte(body), &q); err != nil {
		t.Fatalf("decode queue: %v %s", err, body)
	}

	got := maps.Clone(q.Properties.CountDetails)
	got["messageCount"] = q.Properties.MessageCount

	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %d, want %d (queue %s)", k, got[k], v, body)
		}
	}
}

// TestQueueListTop checks $top caps a list page and the nextLink keeps it.
func TestQueueListTop(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	for _, q := range []string{"qa", "qb", "qc"} {
		if r := doRequest(t, srv, http.MethodPut, queueURL(q)+apiVer, `{}`); r.StatusCode != http.StatusOK {
			t.Fatalf("create %s = %d", q, r.StatusCode)
		}
	}

	var page struct {
		Value    []struct{ Name string }
		NextLink string
	}

	body := readBody(t, doRequest(t, srv, http.MethodGet, nsURL()+"/queues"+apiVer+"&$top=2", ""))
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Value) != 2 || !strings.Contains(page.NextLink, "top=2") {
		t.Fatalf("first page = %s", body)
	}

	body = readBody(t, doRequest(t, srv, http.MethodGet, page.NextLink, ""))
	page.NextLink = ""

	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Value) != 1 || page.Value[0].Name != "qc" || page.NextLink != "" {
		t.Fatalf("second page = %s", body)
	}

	body = readBody(t, doRequest(t, srv, http.MethodGet, nsURL()+"/queues"+apiVer+"&$skip=1&$top=1", ""))
	if err := json.Unmarshal([]byte(body), &page); err != nil || len(page.Value) != 1 || page.Value[0].Name != "qb" {
		t.Fatalf("$skip=1&$top=1 page = %s", body)
	}
}

// TestDataPlaneContentTypeAndSequenceLocation checks a message comes back with
// the content type it was sent with, and that Location names the sequence
// number when the sender set no MessageId.
func TestDataPlaneContentTypeAndSequenceLocation(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("ct")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}

	hdr := map[string]string{"Content-Type": "text/plain", "Kind": "nan"}

	sent := doRequest(t, srv, http.MethodPost, "/"+nsName+"/ct/messages", "hi", hdr)
	if ct := sent.Header.Get("Content-Type"); sent.StatusCode != http.StatusCreated || !strings.HasPrefix(ct, "application/xml") {
		t.Fatalf("send = %d %q", sent.StatusCode, ct)
	}

	lock := doRequest(t, srv, http.MethodPost, "/"+nsName+"/ct/messages/head", "")
	if ct := lock.Header.Get("Content-Type"); ct != "text/plain" {
		t.Fatalf("Content-Type = %q, want text/plain", ct)
	}

	if got := lock.Header.Get("Kind"); got != `"nan"` {
		t.Fatalf("string property = %s, want it quoted", got)
	}

	if loc := lock.Header.Get("Location"); !strings.Contains(loc, "/ct/messages/1/") {
		t.Fatalf("Location = %q, want the sequence number segment", loc)
	}
}

// TestDataPlaneMessageIDWithSlash checks the Location of a message whose
// MessageId contains a slash still settles it.
func TestDataPlaneMessageIDWithSlash(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("sl")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}

	hdr := map[string]string{"BrokerProperties": `{"MessageId":"a/b/c"}`}
	if r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/sl/messages", "m", hdr); r.StatusCode != http.StatusCreated {
		t.Fatalf("send = %d", r.StatusCode)
	}

	loc := doRequest(t, srv, http.MethodPost, "/"+nsName+"/sl/messages/head", "").Header.Get("Location")

	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		if r := doRequest(t, srv, method, loc, ""); r.StatusCode != http.StatusOK {
			t.Fatalf("%s %s = %d, want 200", method, loc, r.StatusCode)
		}
	}
}

// TestDataPlaneMessageTooLarge checks a Standard queue takes 256 KB and answers
// 403 above it.
func TestDataPlaneMessageTooLarge(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	if r := doRequest(t, srv, http.MethodPut, queueURL("big")+apiVer, `{}`); r.StatusCode != http.StatusOK {
		t.Fatalf("create queue = %d", r.StatusCode)
	}

	const limit = 256 << 10

	for size, want := range map[int]int{limit: http.StatusCreated, limit + 1: http.StatusForbidden} {
		if r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/big/messages", strings.Repeat("x", size)); r.StatusCode != want {
			t.Fatalf("send %d bytes = %d, want %d", size, r.StatusCode, want)
		}
	}
}

// TestStorageRequestNotClaimed checks a queue client addressing a storage
// account that shares a namespace's name is left to Queue Storage.
func TestStorageRequestNotClaimed(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/other/messages", "x", map[string]string{"X-Ms-Version": "2024-11-04"})
	if r.StatusCode != http.StatusNotImplemented {
		t.Fatalf("storage request = %d, want 501 (declined by Service Bus)", r.StatusCode)
	}
}
