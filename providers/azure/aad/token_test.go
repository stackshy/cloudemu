package aad

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const armAudience = "https://management.azure.com"

// decodeIssued returns the claims of a token the issuer minted.
func decodeIssued(t *testing.T, token string) issuedClaims {
	t.Helper()

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("token has %d parts, want 3", len(parts))
	}

	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	var c issuedClaims
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatalf("decode claims: %v", err)
	}

	return c
}

// TestIssuerUsesClock: iat, nbf and exp come from the issuer's clock, and
// VerifyToken rejects the token once that clock passes exp.
func TestIssuerUsesClock(t *testing.T) {
	start := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	fc := config.NewFakeClock(start)
	iss := NewIssuer(fc)

	issued := iss.IssueToken(driver.AzureTokenGrant{Tenant: "tenant-1", AppID: "app-1", Audience: armAudience})
	if issued.Lifetime != time.Hour {
		t.Errorf("lifetime = %v, want 1h like Entra ID", issued.Lifetime)
	}

	token := issued.Token
	c := decodeIssued(t, token)

	if c.IssuedAt != start.Unix() || c.NotBefore != start.Unix() {
		t.Errorf("iat/nbf = %d/%d, want %d from the clock", c.IssuedAt, c.NotBefore, start.Unix())
	}

	if want := start.Add(tokenLifetime).Unix(); c.Expires != want {
		t.Errorf("exp = %d, want %d", c.Expires, want)
	}

	if c.Issuer != "https://sts.windows.net/tenant-1/" || c.TenantID != "tenant-1" {
		t.Errorf("iss/tid = %q/%q, want tenant-1", c.Issuer, c.TenantID)
	}

	if c.AppID != "app-1" || c.AZP != "app-1" || c.ObjectID != bootstrapObjectID || c.Subject != bootstrapObjectID {
		t.Errorf("appid/azp/oid/sub = %q/%q/%q/%q", c.AppID, c.AZP, c.ObjectID, c.Subject)
	}

	p, err := iss.VerifyToken(token, "127.0.0.1:4568")
	if err != nil {
		t.Fatalf("VerifyToken fresh token: %v", err)
	}

	if p != (driver.AzureTokenPrincipal{ObjectID: bootstrapObjectID, AppID: "app-1", TenantID: "tenant-1"}) {
		t.Errorf("principal = %+v", p)
	}

	fc.Advance(tokenLifetime + time.Second)

	_, err = iss.VerifyToken(token, "127.0.0.1:4568")
	if err == nil || cerrors.Message(err) != "Bearer token has expired" {
		t.Fatalf("VerifyToken after the lifetime on the clock: %v, want expired", err)
	}
}

func TestIssueDefaultAppID(t *testing.T) {
	iss := NewIssuer(config.NewFakeClock(time.Now()))

	c := decodeIssued(t, iss.IssueToken(driver.AzureTokenGrant{Tenant: "t", Audience: armAudience}).Token)
	if c.AppID != defaultAppID || c.AZP != defaultAppID {
		t.Errorf("appid/azp = %q/%q, want the default app", c.AppID, c.AZP)
	}
}

// handBuilt returns an unsigned three-part JWT with the given claims.
func handBuilt(t *testing.T, claims map[string]any) string {
	t.Helper()

	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}

	return segment(map[string]string{"alg": "RS256"}) + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func TestVerifyRejections(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	iss := NewIssuer(config.NewFakeClock(now))

	cases := []struct {
		name  string
		token string
		want  string
	}{
		{"two parts", "aaa.bbb", "Bearer token is malformed: not a three-part JWT"},
		{"wrong audience", handBuilt(t, map[string]any{"aud": "https://evil.example.com", "oid": "o"}),
			"Bearer token audience is not an accepted Azure audience"},
		{"expired", handBuilt(t, map[string]any{"aud": armAudience, "oid": "o", "exp": now.Add(-time.Minute).Unix()}),
			"Bearer token has expired"},
		{"no principal", handBuilt(t, map[string]any{"aud": armAudience}),
			"Bearer token carries no principal claim (oid, appid, azp or sub)"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := iss.VerifyToken(c.token, "127.0.0.1:4568")
			if cerrors.GetCode(err) != cerrors.PermissionDenied || cerrors.Message(err) != c.want {
				t.Fatalf("VerifyToken = %v, want PermissionDenied %q", err, c.want)
			}
		})
	}
}

func TestAcceptedAudienceOwnHost(t *testing.T) {
	cases := []struct {
		name string
		aud  string
		host string
		want bool
	}{
		{"own host with port", "https://127.0.0.1:4568/", "127.0.0.1:4568", true},
		{"own host case-insensitive", "https://LocalHost:4568", "localhost:4568", true},
		{"other port", "https://127.0.0.1:4569/", "127.0.0.1:4568", false},
		{"foreign host", "https://evil.example.com/", "127.0.0.1:4568", false},
		{"no request host", "https://127.0.0.1:4568/", "", false},
		{"real ARM audience still accepted", "https://management.azure.com", "127.0.0.1:4568", true},
		{"databricks resource GUID accepted", "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d", "127.0.0.1:4568", true},
		{"databricks resource GUID case-insensitive", "2FF814A6-3304-4AB8-85CB-CD0E6F879C1D", "127.0.0.1:4568", true},
		{"random GUID rejected", "11111111-2222-3333-4444-555555555555", "127.0.0.1:4568", false},
		{"api scheme databricks GUID rejected", "api://2ff814a6-3304-4ab8-85cb-cd0e6f879c1d", "127.0.0.1:4568", false},
		{"unstripped databricks .default scope rejected", "2ff814a6-3304-4ab8-85cb-cd0e6f879c1d/.default", "127.0.0.1:4568", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := acceptedAudience([]string{c.aud}, c.host); got != c.want {
				t.Fatalf("acceptedAudience(%q, host %q) = %v, want %v", c.aud, c.host, got, c.want)
			}
		})
	}
}

// TestIssuerConcurrent issues and verifies from many goroutines while the
// clock moves, for -race.
func TestIssuerConcurrent(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	iss := NewIssuer(fc)

	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(2)

		go func() {
			defer wg.Done()

			token := iss.IssueToken(driver.AzureTokenGrant{Tenant: "t", Audience: armAudience}).Token
			_, _ = iss.VerifyToken(token, "")
		}()

		go func() {
			defer wg.Done()
			fc.Advance(time.Second)
		}()
	}

	wg.Wait()
}

// TestVerifyTokenForOneApplication: a service with its own application takes no
// token for another one, not even for the Resource Manager.
func TestVerifyTokenForOneApplication(t *testing.T) {
	const app = "6dae42f8-4368-4678-94ff-3960e28e3630"

	clock := config.NewFakeClock(time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC))
	issuer := NewIssuer(clock)

	for audience, accepted := range map[string]bool{
		app: true, "spn:" + app: true, "SPN": false, "https://management.azure.com": false, "": false,
	} {
		token := issuer.IssueToken(driver.AzureTokenGrant{Tenant: "t", Audience: audience}).Token

		if _, err := issuer.VerifyTokenFor(token, app); (err == nil) != accepted {
			t.Errorf("audience %q: %v, want accepted %v", audience, err, accepted)
		}
	}

	token := issuer.IssueToken(driver.AzureTokenGrant{Tenant: "t", Audience: app}).Token
	clock.Advance(2 * time.Hour)

	if _, err := issuer.VerifyTokenFor(token, app); err == nil {
		t.Error("an expired token was accepted")
	}
}

func TestCheckGrantType(t *testing.T) {
	issuer := NewIssuer(config.NewFakeClock(time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)))

	for _, gt := range []string{
		"",
		"client_credentials",
		"authorization_code",
		"refresh_token",
		"password",
		"urn:ietf:params:oauth:grant-type:jwt-bearer",
		"urn:ietf:params:oauth:grant-type:device_code",
		"urn:ietf:params:oauth:grant-type:saml2-bearer",
	} {
		tok, err := issuer.RequestToken(driver.AzureTokenGrant{Tenant: "t", Audience: armAudience, GrantType: gt})
		if err != nil {
			t.Errorf("RequestToken(%q) unexpected error: %v", gt, err)
		}

		if tok.Token == "" {
			t.Errorf("RequestToken(%q) returned empty token", gt)
		}
	}

	tok, err := issuer.RequestToken(driver.AzureTokenGrant{Tenant: "t", Audience: armAudience, GrantType: "urn:example:unsupported"})
	if err == nil {
		t.Fatal("RequestToken(unsupported) returned nil, want error")
	}

	if tok != (driver.AzureAccessToken{}) {
		t.Errorf("RequestToken(unsupported) returned token %+v, want zero value", tok)
	}

	if got := cerrors.GetCode(err); got != cerrors.InvalidArgument {
		t.Errorf("code = %v, want %v", got, cerrors.InvalidArgument)
	}

	if got := cerrors.ReasonOf(err); got != "unsupported_grant_type" {
		t.Errorf("reason = %q, want %q", got, "unsupported_grant_type")
	}
}
