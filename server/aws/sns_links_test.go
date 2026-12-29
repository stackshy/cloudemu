package aws_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSNSUnsubscribeLink opens the UnsubscribeURL of a message on the full
// AWS server: an unsigned GET without a Version, which ends the subscription.
func TestSNSUnsubscribeLink(t *testing.T) {
	ts := fullAWSServer(t)

	call := func(form url.Values) string {
		form.Set("Version", "2010-03-31")

		status, body := doRequest(t, ts, http.MethodPost, "/", form.Encode(), map[string]string{"Content-Type": formContentType})
		require.Equal(t, http.StatusOK, status, body)

		return body
	}

	between := func(s, open, end string) string {
		_, rest, _ := strings.Cut(s, open)
		v, _, _ := strings.Cut(rest, end)

		return v
	}

	topic := between(call(url.Values{"Action": {"CreateTopic"}, "Name": {"t1"}}), "<TopicArn>", "</TopicArn>")
	sub := between(call(url.Values{
		"Action": {"Subscribe"}, "TopicArn": {topic}, "Protocol": {"sqs"},
		"Endpoint": {"arn:aws:sqs:us-east-1:000000000000:q1"}, "ReturnSubscriptionArn": {"true"},
	}), "<SubscriptionArn>", "</SubscriptionArn>")
	require.NotEmpty(t, sub)

	status, body := doRequest(t, ts, http.MethodGet, "/?Action=Unsubscribe&SubscriptionArn="+url.QueryEscape(sub), "", nil)
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, "UnsubscribeResponse")

	assert.NotContains(t, call(url.Values{"Action": {"ListSubscriptions"}}), sub)
}
