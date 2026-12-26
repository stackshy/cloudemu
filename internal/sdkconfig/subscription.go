package sdkconfig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

const (
	subscriptionAPIVersion = "2022-12-01"
	subscriptionNotFound   = "SubscriptionNotFound"
	seedPath               = "/_cloudemu/seed"
	maxErrorBody           = 4 << 10
)

// ErrSubscriptionMissing means the subscription does not exist and could not
// be created.
var ErrSubscriptionMissing = errors.New("sdkconfig: Azure subscription does not exist")

// ErrUnexpectedStatus means the ARM endpoint answered neither 200 nor 404
// SubscriptionNotFound.
var ErrUnexpectedStatus = errors.New("sdkconfig: unexpected status")

// AdminTarget is where EnsureAzureSubscription seeds a missing subscription:
// the base URL of a listener that serves /_cloudemu and, under
// --enforce-auth, the admin token. A zero AdminTarget never seeds.
type AdminTarget struct{ Endpoint, Token string }

// EnsureAzureSubscription returns once GET /subscriptions/{id} on the ARM
// endpoint answers 200. A 404 SubscriptionNotFound is followed by one seed
// request {"azureSubscriptions":[id]} to the admin endpoint and a second GET.
// With a zero AdminTarget a missing subscription is an error naming the id; for
// a server in this process call EnsureAzureSubscriptionIn first.
// hc is the client that trusts the emulator's certificate; it is used for the
// admin request too.
func EnsureAzureSubscription(ctx context.Context, armEndpoint string, hc *http.Client, admin AdminTarget, id string) error {
	if hc == nil {
		hc = http.DefaultClient
	}

	status, body, err := getSubscription(ctx, armEndpoint, hc, id)
	if err != nil {
		return err
	}

	switch {
	case status == http.StatusOK:
		return nil
	case status != http.StatusNotFound || !strings.Contains(string(body), subscriptionNotFound):
		return fmt.Errorf("%w: get subscription %s: status %d: %s", ErrUnexpectedStatus, id, status, body)
	case admin.Endpoint == "":
		return fmt.Errorf("%w: %s (no admin endpoint to seed it)", ErrSubscriptionMissing, id)
	}

	if seedErr := seedSubscription(ctx, hc, admin, id); seedErr != nil {
		return seedErr
	}

	status, body, err = getSubscription(ctx, armEndpoint, hc, id)
	if err != nil {
		return err
	}

	if status != http.StatusOK {
		return fmt.Errorf("%w: %s after seeding: status %d: %s", ErrSubscriptionMissing, id, status, body)
	}

	return nil
}

// EnsureAzureSubscriptionIn is EnsureAzureSubscription for a server in this
// process: it adds the ids that do not exist to the provider's store.
func EnsureAzureSubscriptionIn(tb interface {
	Helper()
	Fatalf(format string, args ...any)
}, store driver.Subscriptions, ids ...string,
) {
	tb.Helper()

	for _, id := range ids {
		if _, err := store.CreateSubscription(context.Background(), id); err != nil && !cerrors.IsAlreadyExists(err) {
			tb.Fatalf("sdkconfig: create subscription %s: %v", id, err)
		}
	}
}

func getSubscription(ctx context.Context, armEndpoint string, hc *http.Client, id string) (status int, body []byte, err error) {
	url := strings.TrimRight(armEndpoint, "/") + "/subscriptions/" + id + "?api-version=" + subscriptionAPIVersion

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, nil, fmt.Errorf("sdkconfig: get subscription %s: %w", id, err)
	}

	return do(hc, req)
}

func seedSubscription(ctx context.Context, hc *http.Client, admin AdminTarget, id string) error {
	payload, err := json.Marshal(map[string][]string{"azureSubscriptions": {id}})
	if err != nil {
		return fmt.Errorf("sdkconfig: seed body: %w", err)
	}

	url := strings.TrimRight(admin.Endpoint, "/") + seedPath

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("sdkconfig: seed subscription %s: %w", id, err)
	}

	req.Header.Set("Content-Type", "application/json")

	if admin.Token != "" {
		req.Header.Set("Authorization", "Bearer "+admin.Token)
	}

	status, body, err := do(hc, req)
	if err != nil {
		return err
	}

	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: %s: seed answered status %d: %s", ErrSubscriptionMissing, id, status, body)
	}

	return nil
}

func do(hc *http.Client, req *http.Request) (status int, body []byte, err error) {
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("sdkconfig: %s %s: %w", req.Method, req.URL, err)
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	if err != nil {
		return 0, nil, fmt.Errorf("sdkconfig: read %s %s: %w", req.Method, req.URL, err)
	}

	return resp.StatusCode, body, nil
}
