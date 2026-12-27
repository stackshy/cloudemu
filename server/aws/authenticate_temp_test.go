package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	stsprovider "github.com/stackshy/cloudemu/v2/providers/aws/sts"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

const tempTestAccount = "123456789012"

// signTemp signs r with the given temporary credentials at signingTime using the
// real v4 signer, so the request carries the ASIA credential's SigV4 material and
// X-Amz-Security-Token exactly as an SDK would produce.
func signTemp(t *testing.T, r *http.Request, akid, secret, token string, signingTime time.Time) {
	t.Helper()

	creds := aws.Credentials{AccessKeyID: akid, SecretAccessKey: secret, SessionToken: token}
	if err := v4.NewSigner().SignHTTP(
		r.Context(), creds, r, hex.EncodeToString(func() []byte { s := sha256.Sum256(nil); return s[:] }()),
		"iam", "us-east-1", signingTime,
	); err != nil {
		t.Fatalf("sign: %v", err)
	}
}

// enforcedSTS is an STS that issues verifiable credentials on clock.
func enforcedSTS(clock config.Clock) *stsprovider.Mock {
	return stsprovider.New(config.NewOptions(config.WithClock(clock), config.WithEnforceAuth()))
}

// TestVerifyTempCredential exercises the STS temporary-credential branch of the
// gate directly: a signature made with the STS-issued secret verifies, a forged
// secret is rejected, an unknown key is rejected, and an expired session is
// rejected, all deterministically on a FakeClock.
func TestVerifyTempCredential(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	clock := config.NewFakeClock(now)
	store := enforcedSTS(clock)

	issued, err := store.IssueSession(t.Context(), time.Hour, iamdriver.SessionOwner{}) // Expiration = now + 1h
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}

	newReq := func() *http.Request {
		r, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			"http://example.local/", strings.NewReader(""))
		if err != nil {
			t.Fatal(err)
		}

		return r
	}

	t.Run("valid", func(t *testing.T) {
		r := newReq()
		signTemp(t, r, issued.AccessKeyID, issued.SecretAccessKey, issued.SessionToken, now)

		p, _, aerr := verifyTempCredential(r, nil, issued.AccessKeyID, tempTestAccount, store, clock)
		if aerr != nil {
			t.Fatalf("valid temp credential rejected: %v", aerr)
		}
		if p.AccessKeyID != issued.AccessKeyID {
			t.Fatalf("principal AccessKeyID = %q, want %q", p.AccessKeyID, issued.AccessKeyID)
		}
	})

	t.Run("forged-secret", func(t *testing.T) {
		r := newReq()
		signTemp(t, r, issued.AccessKeyID, "forged-secret-000000000000000000000000", issued.SessionToken, now)

		_, _, aerr := verifyTempCredential(r, nil, issued.AccessKeyID, tempTestAccount, store, clock)
		if cerrors.ReasonOf(aerr) != "SignatureDoesNotMatch" {
			t.Fatalf("want SignatureDoesNotMatch, got %v", aerr)
		}
	})

	t.Run("unknown-key", func(t *testing.T) {
		r := newReq()
		signTemp(t, r, "ASIAUNKNOWN0000000000", issued.SecretAccessKey, issued.SessionToken, now)

		_, _, aerr := verifyTempCredential(r, nil, "ASIAUNKNOWN0000000000", tempTestAccount, store, clock)
		if cerrors.ReasonOf(aerr) != "InvalidClientTokenId" {
			t.Fatalf("want InvalidClientTokenId, got %v", aerr)
		}
	})

	t.Run("no-store-fails-closed", func(t *testing.T) {
		r := newReq()
		signTemp(t, r, issued.AccessKeyID, issued.SecretAccessKey, issued.SessionToken, now)

		_, _, aerr := verifyTempCredential(r, nil, issued.AccessKeyID, tempTestAccount, nil, clock)
		if cerrors.ReasonOf(aerr) != "InvalidClientTokenId" {
			t.Fatalf("want InvalidClientTokenId (fail closed), got %v", aerr)
		}
	})

	t.Run("expired-session", func(t *testing.T) {
		shortClock := config.NewFakeClock(now)
		shortStore := enforcedSTS(shortClock)
		short, err := shortStore.IssueSession(t.Context(), 15*time.Minute, iamdriver.SessionOwner{}) // Expiration = now + 15m
		if err != nil {
			t.Fatalf("IssueSession: %v", err)
		}

		r := newReq()
		signTemp(t, r, short.AccessKeyID, short.SecretAccessKey, short.SessionToken, now)

		shortClock.Advance(time.Hour) // now past expiration
		_, _, aerr := verifyTempCredential(r, nil, short.AccessKeyID, tempTestAccount, shortStore, shortClock)
		if cerrors.ReasonOf(aerr) != "ExpiredToken" {
			t.Fatalf("want ExpiredToken, got %v", aerr)
		}
	})
}

// TestAuthGateVerifiesAssumedRoleCredential is the real-user end-to-end flow: a
// registered AKIA key assumes a role over the SDK, then the returned ASIA
// credential is used to make an authenticated request against the same server,
// proving STS and the gate share the sessions. A tampered secret is
// rejected. Uses the real clock so the SDK's own signing time is fresh.
func TestAuthGateVerifiesAssumedRoleCredential(t *testing.T) {
	cloud := cloudemu.NewAWS(config.WithEnforceAuth())
	ctx := context.Background()

	if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "dave"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	ak, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "dave"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	// The wired IAM enforces the target role's trust policy, so create AppRole
	// trusting the account root (the caller principal STS evaluates against).
	if _, err := cloud.IAM.CreateRole(ctx, iamdriver.RoleConfig{
		Name: "AppRole",
		AssumeRolePolicyDoc: `{"Statement":[{"Effect":"Allow",` +
			`"Principal":{"AWS":"arn:aws:iam::` + tempTestAccount + `:root"},"Action":"sts:AssumeRole"}]}`,
	}); err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	srv := newProbeServer(Drivers{IAM: cloud.IAM, STS: cloud.STS, AccountID: tempTestAccount, EnforceAuth: true})

	ts := httptest.NewServer(srv)
	defer ts.Close()

	// Assume a role with the long-term key; the SDK signs the AssumeRole call.
	cfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(ak.AccessKeyID, ak.SecretAccessKey, ""),
		),
	)
	if err != nil {
		t.Fatalf("aws config: %v", err)
	}

	stsc := awssts.NewFromConfig(cfg, func(o *awssts.Options) { o.BaseEndpoint = aws.String(ts.URL) })

	out, err := stsc.AssumeRole(ctx, &awssts.AssumeRoleInput{
		RoleArn:         aws.String("arn:aws:iam::123456789012:role/AppRole"),
		RoleSessionName: aws.String("e2e"),
	})
	if err != nil {
		t.Fatalf("AssumeRole: %v", err)
	}

	tempAKID := aws.ToString(out.Credentials.AccessKeyId)
	tempSecret := aws.ToString(out.Credentials.SecretAccessKey)
	tempToken := aws.ToString(out.Credentials.SessionToken)

	if !strings.HasPrefix(tempAKID, "ASIA") {
		t.Fatalf("temp AccessKeyId = %q, want ASIA prefix", tempAKID)
	}

	// Use the assumed-role credentials to make an authenticated request.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/_whoami", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	signTemp(t, req, tempAKID, tempSecret, tempToken, time.Now())

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("assumed-role request: want 200, got %d: %s", resp.StatusCode, body)
	}

	// A tampered secret on the same ASIA key id must be rejected.
	forged, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/_whoami", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	signTemp(t, forged, tempAKID, tempSecret+"tampered", tempToken, time.Now())

	fresp, err := http.DefaultClient.Do(forged)
	if err != nil {
		t.Fatalf("do forged: %v", err)
	}
	_ = fresp.Body.Close()

	if fresp.StatusCode != http.StatusForbidden {
		t.Fatalf("forged assumed-role request: want 403, got %d", fresp.StatusCode)
	}
}

// TestSTSCredentialsGatedByEnforceAuth: EnforceAuth gates the check of the
// credentials, not how they are issued. With it off, two assumed roles still
// have their own credentials, and GetCallerIdentity answers each with its own
// role, also on a server that restored the sessions.
func TestSTSCredentialsGatedByEnforceAuth(t *testing.T) {
	src, dst := cloudemu.NewAWS(), cloudemu.NewAWS()
	client := func(p *awsprovider.Provider, id, secret, token string) *awssts.Client {
		ts := httptest.NewServer(New(Drivers{STS: p.STS, AccountID: tempTestAccount}))
		t.Cleanup(ts.Close)

		return awssts.New(awssts.Options{
			Region: "us-east-1", BaseEndpoint: aws.String(ts.URL),
			Credentials: credentials.NewStaticCredentialsProvider(id, secret, token),
		})
	}

	sessions := map[string]*ststypes.Credentials{}
	keys := map[string]bool{}

	for _, role := range []string{"ra", "rb"} {
		out, err := client(src, "test", "test", "").AssumeRole(t.Context(), &awssts.AssumeRoleInput{
			RoleArn:         aws.String("arn:aws:iam::" + tempTestAccount + ":role/" + role),
			RoleSessionName: aws.String("s-" + role),
		})
		if err != nil {
			t.Fatalf("AssumeRole %s: %v", role, err)
		}

		sessions[aws.ToString(out.AssumedRoleUser.Arn)] = out.Credentials
		keys[aws.ToString(out.Credentials.AccessKeyId)] = true
	}

	if len(sessions) != 2 || len(keys) != 2 {
		t.Fatalf("two assumed roles gave %d identities and %d access key ids, want 2 and 2", len(sessions), len(keys))
	}

	seg, err := snapshottest.Take(t.Context(), src.STS, snapshot.Options{})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if err := dst.STS.Restore(t.Context(), seg); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	for name, p := range map[string]*awsprovider.Provider{"issuing": src, "restored": dst} {
		for want, c := range sessions {
			out, err := client(p, *c.AccessKeyId, *c.SecretAccessKey, *c.SessionToken).
				GetCallerIdentity(t.Context(), &awssts.GetCallerIdentityInput{})
			if err != nil {
				t.Fatalf("%s server: GetCallerIdentity: %v", name, err)
			}

			if got := aws.ToString(out.Arn); got != want {
				t.Errorf("%s server: caller = %s, want %s", name, got, want)
			}
		}
	}
}
