package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/authctx"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// principalProbe is a server.Handler that answers /_whoami by writing the
// authenticated principal's user name from the request context, so a test can
// assert the SigV4 gate resolved and propagated it.
type principalProbe struct{}

func (principalProbe) Matches(r *http.Request) bool { return r.URL.Path == "/_whoami" }

// IAMChecks makes the probe a whoami call: like sts:GetCallerIdentity it
// needs no permission, so the tests exercise authentication alone.
func (principalProbe) IAMChecks(*http.Request, awsauthz.Scope) ([]awsauthz.Check, bool) {
	return []awsauthz.Check{}, true
}

func (principalProbe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, ok := authctx.PrincipalFrom(r.Context())
	if !ok {
		http.Error(w, "no principal", http.StatusInternalServerError)
		return
	}

	_, _ = io.WriteString(w, p.UserName+"|"+p.ARN)
}

// newProbeServer builds the AWS server for d the way New does, with
// principalProbe after the built-in handlers.
//
//nolint:gocritic // by-value Drivers like New's.
func newProbeServer(d Drivers) *server.Server {
	if d.STSSessions == nil && d.EnforceAuth {
		d.STSSessions = stssrv.NewSessionStore(config.RealClock{})
	}

	hs, sets := handlers(d)

	return assemble(d, config.RealClock{}, append(hs, principalProbe{}), sets)
}

// TestAuthGatePropagatesPrincipal signs a request with the real aws-sdk-go-v2
// v4 signer using a registered access key, and asserts the gate verified it and
// placed the resolved principal on the request context that the handler sees.
func TestAuthGatePropagatesPrincipal(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ctx := context.Background()

	if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "carol"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	ak, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "carol"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	srv := newProbeServer(Drivers{IAM: cloud.IAM, EnforceAuth: true})

	ts := httptest.NewServer(srv)
	defer ts.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/_whoami", strings.NewReader(""))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	emptyHash := sha256.Sum256(nil)
	creds := aws.Credentials{AccessKeyID: ak.AccessKeyID, SecretAccessKey: ak.SecretAccessKey}

	if err := v4.NewSigner().SignHTTP(
		ctx, creds, req, hex.EncodeToString(emptyHash[:]), "iam", "us-east-1", time.Now(),
	); err != nil {
		t.Fatalf("sign: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", resp.StatusCode, body)
	}

	if got := string(body); !strings.HasPrefix(got, "carol|") ||
		!strings.Contains(got, ":user/carol") {
		t.Fatalf("handler did not see the resolved principal: %q", got)
	}
}

// currentTimePolicy allows iam:ListUsers only while aws:CurrentTime is before
// 2021, so it allows on a FakeClock at 2020 and denies on the real clock.
const currentTimePolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"iam:ListUsers",` +
	`"Resource":"*","Condition":{"DateLessThan":{"aws:CurrentTime":"2021-01-01T00:00:00Z"}}}]}`

// signedQueryAt sends a query-protocol POST signed by the aws-sdk-go-v2 v4
// signer at signedAt and returns the status and the body.
func signedQueryAt(ctx context.Context, t *testing.T, endpoint string, cfg aws.Config, service, form string,
	signedAt time.Time,
) (int, string) {
	t.Helper()

	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/", strings.NewReader(form))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	hash := sha256.Sum256([]byte(form))
	if err := v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(hash[:]), service, cfg.Region, signedAt); err != nil {
		t.Fatalf("sign: %v", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)

	return resp.StatusCode, string(body)
}

// TestSigV4SkewFollowsProviderClock: under --enforce-auth the SigV4 skew check
// and the authorizer's aws:CurrentTime both read the provider's clock. A request
// signed at the FakeClock's time (2020-01-01) is not skewed, and a policy that
// allows only before 2021 allows it.
func TestSigV4SkewFollowsProviderClock(t *testing.T) {
	ctx := context.Background()
	fc := config.NewFakeClock(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	cloud := cloudemu.NewAWS(config.WithClock(fc), config.WithEnforceAuth())

	if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "carol"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	pol, err := cloud.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{Name: "before-2021", PolicyDocument: currentTimePolicy})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}

	if err := cloud.IAM.AttachUserPolicy(ctx, "carol", pol.ARN); err != nil {
		t.Fatalf("AttachUserPolicy: %v", err)
	}

	ak, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "carol"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	ts := httptest.NewServer(NewFromProvider(cloud))
	t.Cleanup(ts.Close)

	cfg := sdkconfig.AWS(ts.URL, "us-east-1", ak.AccessKeyID, ak.SecretAccessKey, "")

	t.Run("sigv4-skew", func(t *testing.T) {
		code, body := signedQueryAt(ctx, t, ts.URL, cfg, "sts", "Action=GetCallerIdentity&Version=2011-06-15", fc.Now())
		if code != http.StatusOK {
			t.Fatalf("GetCallerIdentity signed at the provider clock: status %d, want 200: %s", code, body)
		}
	})

	t.Run("current-time", func(t *testing.T) {
		servetest.Expect(t, &servetest.Gap{Issues: []string{"G1"}, Symptom: "AccessDenied"},
			"aws:CurrentTime from the provider clock", func() error {
				code, body := signedQueryAt(ctx, t, ts.URL, cfg, "iam", "Action=ListUsers&Version=2010-05-08", fc.Now())
				if code != http.StatusOK {
					return fmt.Errorf("ListUsers: status %d, want 200: %s", code, body)
				}

				return nil
			})
	})
}
