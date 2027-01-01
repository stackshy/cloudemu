package servicebus_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sbHostHeader = nsName + ".servicebus.windows.net"

func mustPut(t *testing.T, srv *httptest.Server, path, body string) {
	t.Helper()

	if r := doRequest(t, srv, http.MethodPut, path+apiVer, body); r.StatusCode >= 300 {
		t.Fatalf("PUT %s = %d %s", path, r.StatusCode, readBody(t, r))
	}
}

func mustSend(t *testing.T, srv *httptest.Server, entity string, headers map[string]string) {
	t.Helper()

	r := doRequest(t, srv, http.MethodPost, "/"+nsName+"/"+entity+"/messages", "body", headers)
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("send to %s = %d %s", entity, r.StatusCode, readBody(t, r))
	}
}

// receive peek-locks (POST) or receives and deletes (DELETE) the next message.
func receive(t *testing.T, srv *httptest.Server, method, entity string, want int) *http.Response {
	t.Helper()

	r := doRequest(t, srv, method, "/"+nsName+"/"+entity+"/messages/head", "")
	if r.StatusCode != want {
		t.Fatalf("%s %s = %d %s, want %d", method, entity, r.StatusCode, readBody(t, r), want)
	}

	return r
}

// TestResendReceivedBrokerProperties sends a received message on with the
// BrokerProperties it arrived with, on entities with and without a default TTL
// and from the dead-letter queue. It must be delivered, and the entity default
// caps its TimeToLive.
func TestResendReceivedBrokerProperties(t *testing.T) {
	srv, clk := newClockServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, queueURL("from"), `{"properties":{"maxDeliveryCount":1}}`)
	mustPut(t, srv, queueURL("plain"), `{}`)
	mustPut(t, srv, queueURL("capped"), `{"properties":{"defaultMessageTimeToLive":"PT30S"}}`)
	mustPut(t, srv, queueURL("huge"), `{"properties":{"defaultMessageTimeToLive":"P200000D"}}`)

	mustSend(t, srv, "from", nil)
	mustSend(t, srv, "from", nil)

	first := receive(t, srv, http.MethodDelete, "from", http.StatusOK)

	lock := receive(t, srv, http.MethodPost, "from", http.StatusCreated)
	if r := doRequest(t, srv, http.MethodPut, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusOK {
		t.Fatalf("abandon = %d", r.StatusCode)
	}

	dead := receive(t, srv, http.MethodDelete, "from/$DeadLetterQueue", http.StatusOK)

	for _, got := range []*http.Response{first, dead} {
		for entity, wantTTL := range map[string]float64{"plain": 922337203685.4775, "capped": 30, "huge": 922337203685.4775} {
			mustSend(t, srv, entity, map[string]string{"BrokerProperties": got.Header.Get("BrokerProperties")})
			clk.Advance(20 * time.Second)

			props := brokerHeader(t, receive(t, srv, http.MethodDelete, entity, http.StatusOK))
			if ttl, _ := props["TimeToLive"].(float64); ttl < wantTTL-1 || ttl > wantTTL+1 {
				t.Fatalf("resend to %s: TimeToLive = %v, want %v", entity, props["TimeToLive"], wantTTL)
			}
		}
	}
}

// TestMessageTTLBounds covers a TimeToLive shorter than a second, one above the
// entity default, and a topic default shorter than the subscription's.
func TestMessageTTLBounds(t *testing.T) {
	srv, clk := newClockServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, queueURL("q"), `{"properties":{"defaultMessageTimeToLive":"PT10S"}}`)
	mustPut(t, srv, queueURL("open"), `{}`)
	mustPut(t, srv, nsURL()+"/topics/t", `{"properties":{"defaultMessageTimeToLive":"PT10S"}}`)
	mustPut(t, srv, nsURL()+"/topics/t/subscriptions/s", `{"properties":{"defaultMessageTimeToLive":"PT1H"}}`)

	mustSend(t, srv, "q", map[string]string{"BrokerProperties": `{"TimeToLive":3600}`})
	mustSend(t, srv, "open", map[string]string{"BrokerProperties": `{"TimeToLive":0.5}`})
	mustSend(t, srv, "t", nil)
	clk.Advance(11 * time.Second)

	for _, entity := range []string{"q", "open", "t/subscriptions/s"} {
		receive(t, srv, http.MethodPost, entity, http.StatusNoContent)
	}
}

// TestHostAddressing drives queues and topic subscriptions on the
// {namespace}.servicebus.windows.net host, where the path holds no namespace,
// and the bare path, which names no namespace at all.
func TestHostAddressing(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, queueURL("q"), `{}`)
	mustPut(t, srv, nsURL()+"/topics/t", `{}`)
	mustPut(t, srv, nsURL()+"/topics/t/subscriptions/s", `{}`)

	host := map[string]string{"Host": sbHostHeader}

	for _, hdr := range []map[string]string{host, {}} {
		for send, recv := range map[string]string{"/q": "/q", "/t": "/t/subscriptions/s"} {
			if r := doRequest(t, srv, http.MethodPost, send+"/messages", "m", hdr); r.StatusCode != http.StatusCreated {
				t.Fatalf("send %s %v = %d", send, hdr, r.StatusCode)
			}

			lock := doRequest(t, srv, http.MethodPost, recv+"/messages/head", "", hdr)
			if lock.StatusCode != http.StatusCreated {
				t.Fatalf("peek-lock %s %v = %d", recv, hdr, lock.StatusCode)
			}

			base := srv.URL
			if len(hdr) > 0 {
				base = "http://" + sbHostHeader
			}

			path, ok := strings.CutPrefix(lock.Header.Get("Location"), base)
			if !ok || !strings.HasPrefix(path, recv+"/messages/") {
				t.Fatalf("Location = %q, want %s%s/messages/...", lock.Header.Get("Location"), base, recv)
			}

			if r := doRequest(t, srv, http.MethodDelete, path, "", hdr); r.StatusCode != http.StatusOK {
				t.Fatalf("complete %s %v = %d", path, hdr, r.StatusCode)
			}
		}
	}

	r := doRequest(t, srv, http.MethodPost, "/ghost/messages", "m", host)
	if body := readBody(t, r); r.StatusCode != http.StatusNotFound || !strings.Contains(body, "sb://"+sbHostHeader+"/ghost") {
		t.Fatalf("send to a missing entity = %d %s, want 404", r.StatusCode, body)
	}

	// The queue exists, but not in the namespace this host names.
	const ghost = "ghost.servicebus.windows.net"

	r = doRequest(t, srv, http.MethodPost, "/q/messages", "m", map[string]string{"Host": ghost})
	if body := readBody(t, r); r.StatusCode != http.StatusNotFound || !strings.Contains(body, "sb://"+ghost+"/q") {
		t.Fatalf("send through an unknown namespace host = %d %s, want 404", r.StatusCode, body)
	}
}

// TestMissingEntityStatus checks a missing queue is 404 to a send and 410 to
// the receive and lock operations, whose 404 means a lost lock.
func TestMissingEntityStatus(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)

	base := "/" + nsName + "/ghost/messages"
	lock := base + "/1/7da9cfd5-40d5-4bb1-8d64-ec5a52e1c547"

	for _, c := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, base, http.StatusNotFound},
		{http.MethodPost, base + "/head", http.StatusGone},
		{http.MethodDelete, base + "/head", http.StatusGone},
		{http.MethodDelete, lock, http.StatusGone},
		{http.MethodPut, lock, http.StatusGone},
		{http.MethodPost, lock, http.StatusGone},
	} {
		if r := doRequest(t, srv, c.method, c.path, ""); r.StatusCode != c.want {
			t.Fatalf("%s %s = %d, want %d", c.method, c.path, r.StatusCode, c.want)
		}
	}
}

// TestDeadLetterQueueReadAlone reads only $DeadLetterQueue: a message whose last
// lock lapsed and one whose TTL ran out must both be there, and the
// dead-letter lock follows the entity's lockDuration and ends when it expires.
func TestDeadLetterQueueReadAlone(t *testing.T) {
	srv, clk := newClockServer(t)
	seedNamespace(t, srv)

	const props = `{"properties":{"maxDeliveryCount":1,"lockDuration":"PT2M","deadLetteringOnMessageExpiration":true}}`

	mustPut(t, srv, queueURL("q"), props)
	mustPut(t, srv, nsURL()+"/topics/t", `{}`)
	mustPut(t, srv, nsURL()+"/topics/t/subscriptions/s", props)

	for send, entity := range map[string]string{"q": "q", "t": "t/subscriptions/s"} {
		mustSend(t, srv, send, nil)
		receive(t, srv, http.MethodPost, entity, http.StatusCreated)
		mustSend(t, srv, send, map[string]string{"BrokerProperties": `{"TimeToLive":60}`})
		receive(t, srv, http.MethodPost, entity+"/$DeadLetterQueue", http.StatusNoContent)
		clk.Advance(121 * time.Second)

		reasons := map[string]bool{}

		var lock *http.Response

		for range 2 {
			lock = receive(t, srv, http.MethodPost, entity+"/$DeadLetterQueue", http.StatusCreated)
			reasons[lock.Header.Get("DeadLetterReason")] = true
		}

		if !reasons[`"MaxDeliveryCountExceeded"`] || !reasons[`"TTLExpiredException"`] {
			t.Fatalf("%s dead-letter reasons = %v", entity, reasons)
		}

		clk.Advance(119 * time.Second)

		if r := doRequest(t, srv, http.MethodPost, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusOK {
			t.Fatalf("renew inside the 2 minute lock = %d", r.StatusCode)
		}

		clk.Advance(121 * time.Second)

		for _, method := range []string{http.MethodDelete, http.MethodPut, http.MethodPost} {
			if r := doRequest(t, srv, method, lock.Header.Get("Location"), ""); r.StatusCode != http.StatusNotFound {
				t.Fatalf("%s with an expired dead-letter lock = %d, want 404", method, r.StatusCode)
			}
		}
	}
}

// TestStorageRequestWithSharedEntityName checks a queue client keeps its queue
// when a Service Bus queue has the same name.
func TestStorageRequestWithSharedEntityName(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, queueURL("q"), `{}`)

	for _, path := range []string{"/q/messages", "/" + nsName + "/q/messages"} {
		r := doRequest(t, srv, http.MethodPost, path, "x", map[string]string{"X-Ms-Version": "2024-11-04"})
		if r.StatusCode != http.StatusNotImplemented {
			t.Fatalf("storage send to %s = %d, want 501 (declined by Service Bus)", path, r.StatusCode)
		}
	}
}

// TestQuotedPropertyFilter checks the documented quoted form of a string
// property matches a SQL filter, both when first sent and when a received
// message is sent on.
func TestQuotedPropertyFilter(t *testing.T) {
	srv, _ := newTestServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, nsURL()+"/topics/t", `{}`)
	mustPut(t, srv, nsURL()+"/topics/t/subscriptions/s", `{}`)
	mustPut(t, srv, nsURL()+"/topics/t/subscriptions/s/rules/$Default",
		`{"properties":{"filterType":"SqlFilter","sqlFilter":{"sqlExpression":"Color = 'red'"}}}`)

	color := `"red"`
	for range 2 {
		mustSend(t, srv, "t", map[string]string{"Color": color})

		color = receive(t, srv, http.MethodDelete, "t/subscriptions/s", http.StatusOK).Header.Get("Color")
		if color != `"red"` {
			t.Fatalf("Color = %s, want it quoted", color)
		}
	}

	mustSend(t, srv, "t", map[string]string{"Color": `"blue"`})
	receive(t, srv, http.MethodPost, "t/subscriptions/s", http.StatusNoContent)
}

// TestPartitionKeyAndScheduledTimeReturned checks both properties come back on
// receive.
func TestPartitionKeyAndScheduledTimeReturned(t *testing.T) {
	srv, clk := newClockServer(t)
	seedNamespace(t, srv)
	mustPut(t, srv, queueURL("q"), `{}`)

	at := clk.Now().Add(time.Minute).UTC().Format(http.TimeFormat)
	mustSend(t, srv, "q", map[string]string{"BrokerProperties": `{"PartitionKey":"p1","ScheduledEnqueueTimeUtc":"` + at + `"}`})
	clk.Advance(2 * time.Minute)

	props := brokerHeader(t, receive(t, srv, http.MethodPost, "q", http.StatusCreated))
	if props["PartitionKey"] != "p1" || props["ScheduledEnqueueTimeUtc"] != at {
		t.Fatalf("BrokerProperties = %v, want PartitionKey p1 and ScheduledEnqueueTimeUtc %s", props, at)
	}
}
