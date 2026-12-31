package eventgrid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// isValidation reports the validation request, which receivers that look only
// at events answer and skip.
func isValidation(r *http.Request) bool {
	return r.Header.Get("Aeg-Event-Type") == aegValidation
}

type hookRequest struct {
	header http.Header
	body   []byte
}

func recordingHook(t *testing.T) (url string, got chan hookRequest) {
	t.Helper()

	got = make(chan hookRequest, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- hookRequest{header: r.Header.Clone(), body: body}
	}))
	t.Cleanup(srv.Close)

	return srv.URL, got
}

func nextRequest(t *testing.T, got chan hookRequest) hookRequest {
	t.Helper()

	select {
	case r := <-got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no webhook request")

		return hookRequest{}
	}
}

func TestWebhookValidationAndHeaders(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestTopic(t, m, "orders")

	url, got := recordingHook(t)

	_, err := m.PutRule(ctx, &driver.RuleConfig{Name: "audit", EventBus: "orders", Description: destinationJSON(url)})
	require.NoError(t, err)

	first := nextRequest(t, got)
	assert.Equal(t, "SubscriptionValidation", first.header.Get("Aeg-Event-Type"))
	assert.Equal(t, "AUDIT", first.header.Get("Aeg-Subscription-Name"))

	var batch []struct {
		EventType string `json:"eventType"`
		Data      struct {
			ValidationCode string `json:"validationCode"`
		} `json:"data"`
	}

	require.NoError(t, json.Unmarshal(first.body, &batch))
	require.Len(t, batch, 1)
	assert.Equal(t, "Microsoft.EventGrid.SubscriptionValidationEvent", batch[0].EventType)
	assert.NotEmpty(t, batch[0].Data.ValidationCode)

	_, err = m.PutEvents(ctx, []driver.Event{{EventBus: "orders", DetailType: "Order.Made", Subject: "o/1", DataVersion: "2.0"}})
	require.NoError(t, err)

	event := nextRequest(t, got)
	for name, want := range map[string]string{
		"Aeg-Event-Type": "Notification", "Aeg-Subscription-Name": "AUDIT", "Aeg-Delivery-Count": "0",
		"Aeg-Data-Version": "2.0", "Aeg-Metadata-Version": "1",
	} {
		assert.Equal(t, want, event.header.Get(name), name)
	}
}
