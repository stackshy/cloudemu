package azure

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/messaging/eventgrid/azeventgrid"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

const (
	gridTestPath     = "/providers/Microsoft.EventGrid/topics/keyed-topic"
	gridTestAPI      = "2022-06-15"
	gridTestEndpoint = "https://keyed-topic.eastus-1.eventgrid.azure.net/api/events"
)

// gridTopic creates the topic and returns its first key.
func (e *dataPlaneAuthEnv) gridTopic(properties string) string {
	e.t.Helper()

	e.arm(http.MethodPut, gridTestPath, gridTestAPI, `{"location":"eastus","properties":{`+properties+`}}`)
	key, _ := e.arm(http.MethodPost, gridTestPath+"/listKeys", gridTestAPI, "")["key1"].(string)

	return key
}

func (e *dataPlaneAuthEnv) gridOptions() *azeventgrid.ClientOptions {
	return &azeventgrid.ClientOptions{ClientOptions: azcore.ClientOptions{Transport: e, Retry: policy.RetryOptions{MaxRetries: -1}}}
}

func publishOne(c *azeventgrid.Client, err error) error {
	if err != nil {
		return err
	}

	_, err = c.PublishEvents(context.Background(), []azeventgrid.Event{{
		ID: to.Ptr("e1"), Subject: to.Ptr("orders/1"), EventType: to.Ptr("Order.Created"),
		EventTime: to.Ptr(time.Now()), Data: map[string]int{"total": 1}, DataVersion: to.Ptr("1.0"),
	}}, nil)

	return err
}

func (e *dataPlaneAuthEnv) publishWithKey(key string) error {
	return publishOne(azeventgrid.NewClientWithSharedKeyCredential(gridTestEndpoint, azcore.NewKeyCredential(key), e.gridOptions()))
}

func (e *dataPlaneAuthEnv) publishWithSAS(token string) error {
	return publishOne(azeventgrid.NewClientWithSAS(gridTestEndpoint, azcore.NewSASCredential(token), e.gridOptions()))
}

func (e *dataPlaneAuthEnv) publishWithToken(audience string) error {
	return publishOne(azeventgrid.NewClient(gridTestEndpoint, sdkconfig.AzureTokenCredential(e.token(audience)), e.gridOptions()))
}

// gridSAS signs a SAS token with expiry written as the caller formats it.
func gridSAS(t *testing.T, key, expiry string) string {
	t.Helper()

	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		t.Fatal(err)
	}

	unsigned := "r=" + url.QueryEscape(gridTestEndpoint+"?apiVersion=2018-01-01")
	if expiry != "" {
		unsigned += "&e=" + url.QueryEscape(expiry)
	}

	mac := hmac.New(sha256.New, raw)
	mac.Write([]byte(unsigned))

	return unsigned + "&s=" + url.QueryEscape(base64.StdEncoding.EncodeToString(mac.Sum(nil)))
}

// TestEventGridSASExpiry: the expiry counts in the form of every SDK, and a
// token whose expiry cannot be read is refused.
func TestEventGridSASExpiry(t *testing.T) {
	e := newDataPlaneAuthEnv(t, true)
	key := e.gridTopic("")

	for _, tc := range []struct{ name, layout string }{
		{".NET DateTimeOffset", "1/2/2006 3:04:05 PM -07:00"},
		{".NET with a narrow space", "1/2/2006 3:04:05\u202fPM -07:00"},
		{"JavaScript", "1/2/2006 3:04:05 PM"},
		{"Java", "1/2/2006 3:4:5 PM"},
		{"Python", "2006-01-02 15:04:05"},
		{"Python with a time zone", "2006-01-02 15:04:05.000000-07:00"},
		{"ISO 8601", time.RFC3339},
	} {
		now := time.Now().UTC()

		if err := e.publishWithSAS(gridSAS(t, key, now.Add(2*time.Hour).Format(tc.layout))); err != nil {
			t.Errorf("%s, valid: %v", tc.name, err)
		}

		if got := sdkStatus(e.publishWithSAS(gridSAS(t, key, now.Add(-2*time.Hour).Format(tc.layout)))); got != http.StatusUnauthorized {
			t.Errorf("%s, expired: status = %d, want 401", tc.name, got)
		}
	}

	east := time.Now().In(time.FixedZone("", 5*60*60)).Add(-time.Hour).Format("2006-01-02 15:04:05-07:00")

	for name, expiry := range map[string]string{"no expiry": "", "unreadable": "tomorrow", "expired in another time zone": east} {
		if got := sdkStatus(e.publishWithSAS(gridSAS(t, key, expiry))); got != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, got)
		}
	}
}

// TestEventGridTokenAudience: a topic takes an Entra token for Event Grid only.
func TestEventGridTokenAudience(t *testing.T) {
	e := newDataPlaneAuthEnv(t, true)
	e.gridTopic("")

	if err := e.publishWithToken("https://eventgrid.azure.net"); err != nil {
		t.Errorf("token for Event Grid: %v", err)
	}

	for _, aud := range []string{vaultAudience, armTokenAudience} {
		if got := sdkStatus(e.publishWithToken(aud)); got != http.StatusUnauthorized {
			t.Errorf("token for %s: status = %d, want 401", aud, got)
		}
	}
}

// TestEventGridDisableLocalAuth: a topic with disableLocalAuth refuses its keys
// and SAS tokens and takes an Entra token, until the property is off again.
func TestEventGridDisableLocalAuth(t *testing.T) {
	e := newDataPlaneAuthEnv(t, true)
	key := e.gridTopic(`"disableLocalAuth":true`)
	sas := gridSAS(t, key, time.Now().UTC().Add(time.Hour).Format(sasExpiryLayout))

	if got := sdkStatus(e.publishWithKey(key)); got != http.StatusUnauthorized {
		t.Errorf("key: status = %d, want 401", got)
	}

	if got := sdkStatus(e.publishWithSAS(sas)); got != http.StatusUnauthorized {
		t.Errorf("SAS token: status = %d, want 401", got)
	}

	if err := e.publishWithToken("https://eventgrid.azure.net"); err != nil {
		t.Errorf("Entra token: %v", err)
	}

	e.arm(http.MethodPatch, gridTestPath, gridTestAPI, `{"tags":{"a":"b"}}`)

	if got := e.localAuthDisabled(gridTestPath, gridTestAPI); got != true {
		t.Errorf("disableLocalAuth after an unrelated PATCH = %v, want true", got)
	}

	e.arm(http.MethodPatch, gridTestPath, gridTestAPI, `{"properties":{"disableLocalAuth":false}}`)

	if err := e.publishWithKey(key); err != nil {
		t.Errorf("key after local auth is back: %v", err)
	}

	open := newDataPlaneAuthEnv(t, false)
	if err := open.publishWithKey(open.gridTopic(`"disableLocalAuth":true`)); err != nil {
		t.Errorf("without EnforceAuth: %v", err)
	}
}
