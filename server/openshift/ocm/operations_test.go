package ocm_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	ocmprovider "github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	ocmserver "github.com/stackshy/cloudemu/v2/server/openshift/ocm"
)

// TestOperationTimeFollowsClock: the SSO token's iat and exp claims come from
// the provider clock, not the wall clock.
func TestOperationTimeFollowsClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2023, 3, 4, 5, 6, 7, 0, time.UTC))
	srv := httptest.NewServer(ocmserver.New(ocmprovider.New(config.NewOptions(config.WithClock(fc)))))
	t.Cleanup(srv.Close)

	got := do(t, http.MethodPost, srv.URL+"/auth/realms/redhat-external/protocol/openid-connect/token",
		"grant_type=client_credentials")
	if got.status != http.StatusOK {
		t.Fatalf("token: status %d\n%s", got.status, got.body)
	}

	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}

	mustJSON(t, got.body, &resp)

	parts := strings.Split(resp.AccessToken, ".")
	if len(parts) != 3 {
		t.Fatalf("access_token is not a JWT: %s", resp.AccessToken)
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}

	var claims struct {
		Iat int64 `json:"iat"`
		Exp int64 `json:"exp"`
	}

	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}

	if want := fc.Now().Unix(); claims.Iat != want || claims.Exp != want+900 || resp.ExpiresIn != 900 {
		t.Fatalf("iat=%d exp=%d expires_in=%d, want iat=%d exp=%d expires_in=900", claims.Iat, claims.Exp, resp.ExpiresIn, want, want+900)
	}
}
