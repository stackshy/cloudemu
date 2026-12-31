package ocm_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	"github.com/stackshy/cloudemu/v2/server/openshift"
)

const (
	tokenPath    = "/auth/realms/redhat-external/protocol/openid-connect/token"
	clustersPath = "/api/clusters_mgmt/v1/clusters"
	adminToken   = "admin-token"
)

var errAnswer = errors.New("wrong answer")

// tokenServer is the AWS port with the OCM server mounted and authentication on.
func tokenServer(t *testing.T, clock config.Clock) string {
	t.Helper()

	p := cloudemu.NewAWS(config.WithEnforceAuth(), config.WithClock(clock))
	if err := p.OCM.SeedOfflineToken("offline"); err != nil {
		t.Fatal(err)
	}

	d := awsserver.DriversFrom(p)
	d.OCM = openshift.NewServer(p.OCM, p.Clock, openshift.Access{EnforceAuth: true, AdminToken: adminToken})

	ts := httptest.NewServer(awsserver.New(d))
	t.Cleanup(ts.Close)

	return ts.URL
}

// login posts a token request and returns the answer and its JSON body.
func login(t *testing.T, base string, form url.Values, basicPassword string) (status int, body map[string]any) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+tokenPath, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	if basicPassword != "" {
		req.SetBasicAuth("service-account", basicPassword)
	}

	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	return r.StatusCode, body
}

// listClusters lists the clusters with a bearer token and compares the status;
// a refusal must be an OCM error.
func listClusters(t *testing.T, base, token string, want int) error {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+clustersPath, http.NoBody)
	if err != nil {
		return err
	}

	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()

	var body struct {
		Kind string `json:"kind"`
		Code string `json:"code"`
	}

	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return err
	}

	if r.StatusCode != want || (want == http.StatusUnauthorized && (body.Kind != "Error" || body.Code != "CLUSTERS-MGMT-401")) {
		return fmt.Errorf("%w: list with token %.12q = %d %+v, want %d", errAnswer, token, r.StatusCode, body, want)
	}

	return nil
}

// TestTokenEndpointRejectsRandomToken: under --enforce-auth the token endpoint
// takes only the admin token and seeded offline tokens, in each form rosa sends
// them, and refuses the rest with an RFC 6749 error.
func TestTokenEndpointRejectsRandomToken(t *testing.T) {
	base := tokenServer(t, config.RealClock{})

	refresh := func(token string) url.Values {
		return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}}
	}
	secret := func(s string) url.Values {
		return url.Values{"grant_type": {"client_credentials"}, "client_id": {"sa"}, "client_secret": {s}}
	}

	for _, tt := range []struct {
		name, basic string
		form        url.Values
		status      int
		err         any
	}{
		{"offline token", "", refresh("offline"), http.StatusOK, nil},
		{"admin token", "", refresh(adminToken), http.StatusOK, nil},
		{"client secret", "", secret("offline"), http.StatusOK, nil},
		{"basic", "offline", url.Values{"grant_type": {"client_credentials"}}, http.StatusOK, nil},
		{"random refresh token", "", refresh("random"), http.StatusBadRequest, "invalid_grant"},
		{"random secret", "", secret("random"), http.StatusUnauthorized, "unauthorized_client"},
		{"random basic", "random", url.Values{"grant_type": {"client_credentials"}}, http.StatusUnauthorized, "unauthorized_client"},
		{"nothing", "", url.Values{}, http.StatusUnauthorized, "unauthorized_client"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, body := login(t, base, tt.form, tt.basic)
			if status != tt.status || body["error"] != tt.err {
				t.Fatalf("answer = %d %v, want %d %v", status, body, tt.status, tt.err)
			}

			if token, _ := body["access_token"].(string); status == http.StatusOK {
				if err := listClusters(t, base, token, http.StatusOK); err != nil {
					t.Error(err)
				}
			}
		})
	}
}

// TestAPINeedsToken: the OCM API takes the admin token or an access token until
// it expires, and refuses the rest with an OCM error.
func TestAPINeedsToken(t *testing.T) {
	clock := config.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	base := tokenServer(t, clock)

	_, body := login(t, base, url.Values{"refresh_token": {"offline"}}, "")
	access, _ := body["access_token"].(string)

	for token, want := range map[string]int{
		access: http.StatusOK, adminToken: http.StatusOK, "": http.StatusUnauthorized, "random": http.StatusUnauthorized,
		"offline": http.StatusUnauthorized, "a.b.c": http.StatusUnauthorized,
	} {
		if err := listClusters(t, base, token, want); err != nil {
			t.Error(err)
		}
	}

	clock.Advance(time.Hour)

	if err := listClusters(t, base, access, http.StatusUnauthorized); err != nil {
		t.Errorf("after the token expired: %v", err)
	}
}
