package servicebus_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
)

// TestEntityNameValidationHTTP verifies raw ARM PUT requests with encoded
// forbidden characters return 400 Bad Request, matching issue #2700.
func TestEntityNameValidationHTTP(t *testing.T) {
	ts := pubsubServer(t)
	cf := newClientFactory(t, ts)
	ctx := context.Background()

	createNS(t, cf.NewNamespacesClient(), rgName, "nmns001", nil)

	nsBase := ts.URL + "/subscriptions/" + subID + "/resourceGroups/" + rgName +
		"/providers/Microsoft.ServiceBus/namespaces/nmns001"
	ver := "?api-version=2022-10-01-preview"

	putRaw := func(rawPath string) int {
		t.Helper()

		req, err := http.NewRequestWithContext(ctx, http.MethodPut, nsBase+rawPath+ver, strings.NewReader(`{}`))
		if err != nil {
			t.Fatalf("new request %s: %v", rawPath, err)
		}

		req.Header.Set("Authorization", "Bearer x")
		req.Header.Set("Content-Type", "application/json")

		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT %s: %v", rawPath, err)
		}
		defer func() { _ = resp.Body.Close() }()

		if resp.StatusCode == http.StatusBadRequest {
			var body struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("PUT %s: decode error: %v", rawPath, err)
			}

			if body.Error.Code != "BadRequest" {
				t.Errorf("PUT %s: error code = %q, want BadRequest", rawPath, body.Error.Code)
			}
		}

		return resp.StatusCode
	}

	// Setup valid parent topic and subscription for child entity checks.
	if code := putRaw("/topics/valid-topic"); code != http.StatusOK {
		t.Fatalf("PUT valid topic = %d, want 200", code)
	}

	if code := putRaw("/topics/valid-topic/subscriptions/valid-sub"); code != http.StatusOK {
		t.Fatalf("PUT valid subscription = %d, want 200", code)
	}

	// Forbidden characters in queues, topics, subscriptions, and rules must return 400.
	badPaths := []string{
		"/queues/t%23x",
		"/queues/bad%20na%2Ame",
		"/queues/-leading",
		"/queues/trailing.",
		"/topics/t%23x",
		"/topics/bad%20na%2Ame",
		"/topics/valid-topic/subscriptions/t%23x",
		"/topics/valid-topic/subscriptions/bad%20na%2Ame",
		"/topics/valid-topic/subscriptions/valid-sub/rules/t%23x",
		"/topics/valid-topic/subscriptions/valid-sub/rules/bad%20na%2Ame",
		"/topics/valid-topic/subscriptions/valid-sub/rules/$Custom",
	}

	for _, p := range badPaths {
		if code := putRaw(p); code != http.StatusBadRequest {
			t.Errorf("PUT %s = %d, want 400", p, code)
		}
	}

	// Valid names including $Default rule must return 200.
	goodPaths := []string{
		"/queues/orders.v1-a_b",
		"/queues/orders~us~west",
		"/topics/events.v1-a_b",
		"/topics/events~billing",
		"/topics/valid-topic/subscriptions/sub.v1-a_b",
		"/topics/valid-topic/subscriptions/valid-sub/rules/$Default",
		"/topics/valid-topic/subscriptions/valid-sub/rules/rule.v1-a_b",
	}

	for _, p := range goodPaths {
		if code := putRaw(p); code != http.StatusOK {
			t.Errorf("PUT %s = %d, want 200", p, code)
		}
	}
}

// TestSDKEntityNameRules checks length and character validation through the
// armservicebus SDK clients.
func TestSDKEntityNameRules(t *testing.T) {
	cf := newClientFactory(t, pubsubServer(t))
	ctx := context.Background()

	createNS(t, cf.NewNamespacesClient(), rgName, "ns-entnames", nil)

	wantBadRequest := func(err error) {
		t.Helper()

		var re *azcore.ResponseError
		if !errors.As(err, &re) || re.StatusCode != http.StatusBadRequest || re.ErrorCode != "BadRequest" {
			t.Fatalf("want HTTP 400 BadRequest, got %v", err)
		}
	}

	queues := cf.NewQueuesClient()
	topics := cf.NewTopicsClient()
	subs := cf.NewSubscriptionsClient()
	rules := cf.NewRulesClient()

	if _, err := topics.CreateOrUpdate(ctx, rgName, "ns-entnames", "t1", armservicebus.SBTopic{}, nil); err != nil {
		t.Fatalf("create topic: %v", err)
	}

	if _, err := subs.CreateOrUpdate(ctx, rgName, "ns-entnames", "t1", "s1", armservicebus.SBSubscription{}, nil); err != nil {
		t.Fatalf("create subscription: %v", err)
	}

	for _, bad := range []string{"t#x", "bad na*me", "-bad", "bad.", strings.Repeat("a", 261)} {
		_, err := queues.CreateOrUpdate(ctx, rgName, "ns-entnames", bad, armservicebus.SBQueue{}, nil)
		wantBadRequest(err)

		_, err = topics.CreateOrUpdate(ctx, rgName, "ns-entnames", bad, armservicebus.SBTopic{}, nil)
		wantBadRequest(err)
	}

	for _, bad := range []string{"t#x", "bad na*me", "-bad", "bad_", strings.Repeat("s", 51)} {
		_, err := subs.CreateOrUpdate(ctx, rgName, "ns-entnames", "t1", bad, armservicebus.SBSubscription{}, nil)
		wantBadRequest(err)

		_, err = rules.CreateOrUpdate(ctx, rgName, "ns-entnames", "t1", "s1", bad, armservicebus.Rule{}, nil)
		wantBadRequest(err)
	}

	if _, err := rules.CreateOrUpdate(ctx, rgName, "ns-entnames", "t1", "s1", "$Default", armservicebus.Rule{}, nil); err != nil {
		t.Fatalf("PUT $Default rule failed: %v", err)
	}
}

// TestAtomEntityNameRules checks that the Atom administration API applies the
// same name rules as ARM.
func TestAtomEntityNameRules(t *testing.T) {
	ts := newAtomServer(t)
	put := func(path, body string, want int) {
		t.Helper()

		resp, out := atomDo(t, ts, atomHost, http.MethodPut, path+"?api-version=2021-05", body, nil, want)
		if want == http.StatusBadRequest {
			assertAtomXMLError(t, resp, out, want)
		}
	}

	put("/valid-topic", topicEntryXML, http.StatusCreated)
	put("/valid-topic/subscriptions/valid-sub", subEntryXML, http.StatusCreated)
	put("/nested/queue.1_2-3", queueEntryXML, http.StatusCreated)

	for _, bad := range []string{"t%23x", "bad%20na%2Ame", "-bad", "bad.", "orders~us"} {
		put("/"+bad, queueEntryXML, http.StatusBadRequest)
		put("/"+bad, topicEntryXML, http.StatusBadRequest)
		put("/valid-topic/subscriptions/"+bad, subEntryXML, http.StatusBadRequest)
		put("/valid-topic/subscriptions/valid-sub/rules/"+bad, ruleEntryXML, http.StatusBadRequest)
	}
}
