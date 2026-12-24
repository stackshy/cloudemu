package aws_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// sendPresigned sends a presigned request to the emulator at base, keeping the
// Host and headers the signature covers.
func sendPresigned(t *testing.T, base string, p *v4.PresignedHTTPRequest, body string) (status int, got string) {
	t.Helper()

	u, err := url.Parse(p.URL)
	if err != nil {
		t.Fatalf("parse %s: %v", p.URL, err)
	}

	req, err := http.NewRequestWithContext(context.Background(), p.Method, base+u.RequestURI(), strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	for name, values := range p.SignedHeader {
		req.Header[name] = values
	}

	req.Host = u.Host

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", p.Method, p.URL, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	return resp.StatusCode, string(raw)
}

// presignRoundTrip puts, reads, heads and deletes an object of a bucket in
// region through presigned URLs only, then checks with a signed call that the
// object is gone.
func presignRoundTrip(t *testing.T, base string, cfg aws.Config, pathStyle bool) {
	t.Helper()

	ctx := context.Background()
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })
	bucket := aws.String("presign-" + cfg.Region)

	if _, err := client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: bucket}); err != nil {
		t.Fatalf("CreateBucket: %v", err)
	}

	signer := awss3.NewPresignClient(awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.UsePathStyle = pathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired

		if !pathStyle {
			o.BaseEndpoint = nil // <bucket>.s3.<region>.amazonaws.com
		}
	}))
	key := aws.String("dir/key")

	put, err := signer.PresignPutObject(ctx, &awss3.PutObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("PresignPutObject: %v", err)
	}

	get, err := signer.PresignGetObject(ctx, &awss3.GetObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("PresignGetObject: %v", err)
	}

	head, err := signer.PresignHeadObject(ctx, &awss3.HeadObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("PresignHeadObject: %v", err)
	}

	del, err := signer.PresignDeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("PresignDeleteObject: %v", err)
	}

	steps := []struct {
		req        *v4.PresignedHTTPRequest
		body       string
		wantStatus int
		wantBody   string
	}{
		{put, "hello", http.StatusOK, ""},
		{get, "", http.StatusOK, "hello"},
		{head, "", http.StatusOK, ""},
		{del, "", http.StatusNoContent, ""},
	}

	for _, s := range steps {
		if status, body := sendPresigned(t, base, s.req, s.body); status != s.wantStatus || body != s.wantBody {
			t.Errorf("presigned %s = %d %q, want %d %q", s.req.Method, status, body, s.wantStatus, s.wantBody)
		}
	}

	list, err := client.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: bucket})
	if err != nil {
		t.Fatalf("ListObjectsV2: %v", err)
	}

	if len(list.Contents) != 0 {
		t.Errorf("%d objects left after the presigned DELETE, want 0", len(list.Contents))
	}
}

// TestWirePresignedS3ReachesItsRegion proves presigned S3 URLs work for a
// bucket in the default region and in another one, in both addressing styles.
func TestWirePresignedS3ReachesItsRegion(t *testing.T) {
	for _, region := range []string{regionEast, regionWest} {
		for style, pathStyle := range map[string]bool{"path": true, "virtual host": false} {
			t.Run(region+" "+style, func(t *testing.T) {
				ts := newMuxServer(t)
				presignRoundTrip(t, ts.URL, regionCfg(t, ts.URL, region), pathStyle)
			})
		}
	}
}

// TestWirePresignedS3EnforceAuth proves the same with signature checks on, and
// that a URL whose region was edited is refused.
func TestWirePresignedS3EnforceAuth(t *testing.T) {
	ctx := context.Background()
	base := cloudemu.NewAWS()

	build := func(p *awsprovider.Provider) http.Handler {
		d := awsserver.DriversFrom(p)
		d.EnforceAuth = true

		return awsserver.New(d)
	}

	ts := httptest.NewServer(awsserver.NewRegionMux(base.Region,
		awsserver.RegionEntry{Server: build(base), Provider: base},
		func(region string) awsserver.RegionEntry {
			p := awsprovider.NewRegional(base.Globals(), config.WithRegion(region))

			return awsserver.RegionEntry{Server: build(p), Provider: p}
		}))
	t.Cleanup(ts.Close)

	if _, err := base.IAM.CreateUser(ctx, iamdriver.UserConfig{Name: "carol"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	policy, err := base.IAM.CreatePolicy(ctx, iamdriver.PolicyConfig{
		Name:           "s3",
		PolicyDocument: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}

	if err := base.IAM.AttachUserPolicy(ctx, "carol", policy.ARN); err != nil {
		t.Fatalf("AttachUserPolicy: %v", err)
	}

	ak, err := base.IAM.CreateAccessKey(ctx, iamdriver.AccessKeyConfig{UserName: "carol"})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	cfg := regionCfg(t, ts.URL, regionWest)
	cfg.Credentials = credentials.NewStaticCredentialsProvider(ak.AccessKeyID, ak.SecretAccessKey, "")

	presignRoundTrip(t, ts.URL, cfg, true)

	signer := awss3.NewPresignClient(awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true }))

	get, err := signer.PresignGetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("presign-" + regionWest), Key: aws.String("k")})
	if err != nil {
		t.Fatalf("PresignGetObject: %v", err)
	}

	get.URL = strings.Replace(get.URL, regionWest+"%2Fs3", "eu-west-1%2Fs3", 1)

	if status, body := sendPresigned(t, ts.URL, get, ""); status != http.StatusForbidden || !strings.Contains(body, "SignatureDoesNotMatch") {
		t.Errorf("edited region = %d %s, want 403 SignatureDoesNotMatch", status, body)
	}
}

// TestWirePresignedSNSReachesItsRegion proves the region of a presigned URL
// holds for a service other than S3.
func TestWirePresignedSNSReachesItsRegion(t *testing.T) {
	ts := newMuxServer(t)
	ctx := context.Background()

	topic, err := awssns.NewFromConfig(regionCfg(t, ts.URL, regionWest)).CreateTopic(ctx, &awssns.CreateTopicInput{Name: aws.String("jobs")})
	if err != nil {
		t.Fatalf("CreateTopic: %v", err)
	}

	for _, region := range []string{regionWest, regionEast} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/", http.NoBody)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}

		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		signed, headers, err := v4.NewSigner().PresignHTTP(ctx, aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
			req, "UNSIGNED-PAYLOAD", "sns", region, time.Now())
		if err != nil {
			t.Fatalf("presign: %v", err)
		}

		status, body := sendPresigned(t, ts.URL,
			&v4.PresignedHTTPRequest{Method: http.MethodPost, URL: signed, SignedHeader: headers}, "Action=ListTopics&Version=2010-03-31")
		if listed := strings.Contains(body, aws.ToString(topic.TopicArn)); status != http.StatusOK || listed != (region == regionWest) {
			t.Errorf("ListTopics presigned for %s = %d, lists the us-west-2 topic: %v\n%s", region, status, listed, body)
		}
	}
}

// TestMuxPresignedRouting covers which region a query string selects: only a
// complete SigV4 presigned URL names one, and an Authorization scope wins.
func TestMuxPresignedRouting(t *testing.T) {
	mux := awsserver.NewRegionMux(regionEast,
		awsserver.RegionEntry{Server: regionHandler(regionEast)},
		func(region string) awsserver.RegionEntry { return awsserver.RegionEntry{Server: regionHandler(region)} },
	)

	presigned := func(credential string) string {
		return url.Values{
			"X-Amz-Algorithm":     {"AWS4-HMAC-SHA256"},
			"X-Amz-Credential":    {credential},
			"X-Amz-Date":          {"20260101T000000Z"},
			"X-Amz-Expires":       {"300"},
			"X-Amz-SignedHeaders": {"host"},
			"X-Amz-Signature":     {"deadbeef"},
		}.Encode()
	}
	west := presigned("AKID/20260101/" + regionWest + "/s3/aws4_request")

	cases := []struct {
		name, query, auth, want string
	}{
		{"another region", west, "", regionWest},
		{"default region", presigned("AKID/20260101/" + regionEast + "/s3/aws4_request"), "", regionEast},
		{"Authorization scope wins", west, signedFor("eu-west-1").Header.Get("Authorization"), "eu-west-1"},
		{"empty credential", presigned(""), "", regionEast},
		{"only slashes", presigned("////"), "", regionEast},
		{"truncated scope", presigned("AKID/20260101/" + regionWest), "", regionEast},
		{"empty region", presigned("AKID/20260101//s3/aws4_request"), "", regionEast},
		{"credential without signature", "X-Amz-Credential=AKID%2F20260101%2Fus-west-2%2Fs3%2Faws4_request", "", regionEast},
		{"bad escape", "X-Amz-Signature=deadbeef&X-Amz-Credential=%zz", "", regionEast},
		{"SigV2 names no region", "AWSAccessKeyId=AKID&Expires=1893456000&Signature=c2ln", "", regionEast},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, "/bucket/key?"+tc.query, http.NoBody)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Body.String() != tc.want {
			t.Errorf("%s: routed to %q, want %q", tc.name, rec.Body.String(), tc.want)
		}
	}
}
