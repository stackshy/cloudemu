package aws

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awssts "github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	stssrv "github.com/stackshy/cloudemu/v2/server/aws/sts"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// eksToken builds the token `aws eks get-token` prints: a presigned STS
// GetCallerIdentity URL that signs the x-k8s-aws-id header, made with the real
// aws-sdk-go-v2 presigner at signedAt the way aws-iam-authenticator does.
func eksToken(t *testing.T, creds aws.Credentials, cluster string, signedAt time.Time) string {
	t.Helper()

	client := awssts.New(awssts.Options{
		Region:       "us-east-1",
		Credentials:  credentials.StaticCredentialsProvider{Value: creds},
		BaseEndpoint: aws.String("http://127.0.0.1:4566"),
	})

	presigned, err := awssts.NewPresignClient(client).PresignGetCallerIdentity(context.Background(),
		&awssts.GetCallerIdentityInput{}, func(o *awssts.PresignOptions) {
			o.ClientOptions = append(o.ClientOptions, func(so *awssts.Options) {
				so.APIOptions = append(so.APIOptions,
					smithyhttp.SetHeaderValue("x-k8s-aws-id", cluster),
					smithyhttp.SetHeaderValue("X-Amz-Expires", "60"))
			})
			o.Presigner = fixedTimePresigner{inner: o.Presigner, at: signedAt}
		})
	if err != nil {
		t.Fatalf("presign: %v", err)
	}

	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(presigned.URL))
}

// fixedTimePresigner signs at a chosen time, as a token made earlier would be.
type fixedTimePresigner struct {
	inner awssts.HTTPPresignerV4
	at    time.Time
}

func (p fixedTimePresigner) PresignHTTP(ctx context.Context, creds aws.Credentials, r *http.Request, payloadHash, service,
	region string, _ time.Time, optFns ...func(*v4.SignerOptions),
) (string, http.Header, error) {
	return p.inner.PresignHTTP(ctx, creds, r, payloadHash, service, region, p.at, optFns...)
}

func TestEKSTokenVerifier(t *testing.T) {
	ctx := context.Background()
	cloud := cloudemu.NewAWS()

	if _, err := cloud.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "ops"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	ak, err := cloud.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "ops"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	signedAt := time.Now().UTC().Truncate(time.Second)
	clock := config.NewFakeClock(signedAt)
	sessions := stssrv.NewSessionStore(clock)
	verify := EKSTokenVerifier(cloud.IAM, sessions, tempTestAccount, clock)
	cluster := k8s.ClusterCredentials{Distribution: k8s.DistributionEKS, Name: "prod"}
	creds := aws.Credentials{AccessKeyID: ak.AccessKeyID, SecretAccessKey: ak.SecretAccessKey}
	req := httptest.NewRequest(http.MethodGet, "/k8s/x/api", http.NoBody)

	token := eksToken(t, creds, "prod", signedAt)

	if !verify(req, cluster, token) {
		t.Fatal("a token for this cluster from a registered key was refused")
	}

	if verify(req, k8s.ClusterCredentials{Distribution: k8s.DistributionEKS, Name: "staging"}, token) {
		t.Fatal("a token for another cluster was accepted")
	}

	forged := aws.Credentials{AccessKeyID: ak.AccessKeyID, SecretAccessKey: "not-the-secret"}
	if verify(req, cluster, eksToken(t, forged, "prod", signedAt)) {
		t.Fatal("a token signed with the wrong secret was accepted")
	}

	unknown := aws.Credentials{AccessKeyID: "AKIAUNKNOWN000000000", SecretAccessKey: "x"}
	if verify(req, cluster, eksToken(t, unknown, "prod", signedAt)) {
		t.Fatal("a token from an unknown key was accepted")
	}

	for _, bad := range []string{"", "k8s-aws-v1.", "k8s-aws-v1.!!!", "Bearer abc", token[:len(token)-8]} {
		if verify(req, cluster, bad) {
			t.Fatalf("malformed token %q was accepted", bad)
		}
	}

	clock.Advance(14 * time.Minute)

	if !verify(req, cluster, token) {
		t.Fatal("a 14 minute old token was refused")
	}

	clock.Advance(2 * time.Minute)

	if verify(req, cluster, token) {
		t.Fatal("EKS refuses a token older than 15 minutes, whatever X-Amz-Expires says")
	}
}

func TestEKSTokenVerifierSTSSession(t *testing.T) {
	signedAt := time.Now().UTC().Truncate(time.Second)
	clock := config.NewFakeClock(signedAt)
	sessions := stssrv.NewSessionStore(clock)

	issued, err := sessions.Mint(time.Hour, stssrv.SessionOwner{})
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}

	verify := EKSTokenVerifier(cloudemu.NewAWS().IAM, sessions, tempTestAccount, clock)
	cluster := k8s.ClusterCredentials{Distribution: k8s.DistributionEKS, Name: "prod"}
	req := httptest.NewRequest(http.MethodGet, "/k8s/x/api", http.NoBody)
	creds := aws.Credentials{AccessKeyID: issued.AccessKeyID, SecretAccessKey: issued.SecretAccessKey, SessionToken: issued.SessionToken}

	if !verify(req, cluster, eksToken(t, creds, "prod", signedAt)) {
		t.Fatal("a token from a live STS session was refused")
	}

	creds.SecretAccessKey = "forged"
	if verify(req, cluster, eksToken(t, creds, "prod", signedAt)) {
		t.Fatal("a token signed with a forged session secret was accepted")
	}
}
