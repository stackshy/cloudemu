package s3_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // Signature Version 2 is HMAC-SHA1
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// postServer is an --enforce-auth server with the bucket "uploads", its clock,
// and a function that makes a client for a new user with a policy.
func postServer(t *testing.T) (string, *config.FakeClock, func(user, doc string) *s3.Client) {
	t.Helper()

	clock := config.NewFakeClock(time.Now().UTC())
	cloud := cloudemu.NewAWS(config.WithEnforceAuth(), config.WithClock(clock))
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	require.NoError(t, cloud.S3.CreateBucket(t.Context(), "uploads"))

	return ts.URL, clock, func(user, doc string) *s3.Client {
		t.Helper()

		_, err := cloud.IAM.CreateUser(t.Context(), iamdriver.UserConfig{Name: user})
		require.NoError(t, err)

		pol, err := cloud.IAM.CreatePolicy(t.Context(), iamdriver.PolicyConfig{Name: user, PolicyDocument: doc})
		require.NoError(t, err)
		require.NoError(t, cloud.IAM.AttachUserPolicy(t.Context(), user, pol.ARN))

		key, err := cloud.IAM.CreateAccessKey(t.Context(), iamdriver.AccessKeyConfig{UserName: user})
		require.NoError(t, err)

		return s3.NewFromConfig(sdkconfig.AWS("", "us-east-1", key.AccessKeyID, key.SecretAccessKey, ""), func(o *s3.Options) {
			o.BaseEndpoint, o.UsePathStyle = aws.String(ts.URL), true
		})
	}
}

// signForm signs a form for the key, valid for five minutes.
func signForm(t *testing.T, c *s3.Client, key string, conditions ...any) map[string]string {
	t.Helper()

	form, err := s3.NewPresignClient(c).PresignPostObject(t.Context(),
		&s3.PutObjectInput{Bucket: aws.String("uploads"), Key: aws.String(key)}, func(o *s3.PresignPostOptions) {
			o.Expires, o.Conditions = 5*time.Minute, conditions
		})
	require.NoError(t, err)

	return form.Values
}

// upload posts a form with a file, as a browser does, and returns the status,
// and the Location and body in one string.
func upload(t *testing.T, url string, fields map[string]string, file string) (int, string) {
	t.Helper()

	var body bytes.Buffer

	form := multipart.NewWriter(&body)
	for name, value := range fields {
		require.NoError(t, form.WriteField(name, value))
	}

	part, err := form.CreateFormFile("file", "cat.txt")
	require.NoError(t, err)

	_, err = io.WriteString(part, file)
	require.NoError(t, err)
	require.NoError(t, form.Close())

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, &body)
	require.NoError(t, err)
	req.Header.Set("Content-Type", form.FormDataContentType())
	// A header is not covered by the policy, so it must not count.
	req.Header.Set("X-Amz-Copy-Source", "/uploads/other")

	resp, err := http.DefaultTransport.RoundTrip(req)
	require.NoError(t, err)

	defer resp.Body.Close()

	out, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	return resp.StatusCode, resp.Header.Get("Location") + string(out)
}

const allowS3 = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`

// TestPostObjectUnderEnforcedAuth: a browser upload is checked by the signature
// of its policy, what the policy allows, and the permissions of the signer.
func TestPostObjectUnderEnforcedAuth(t *testing.T) {
	url, clock, client := postServer(t)
	owner := client("owner", allowS3)
	bucket := url + "/uploads"

	fields := signForm(t, owner, "in/a.txt", []any{"content-length-range", 1, 10},
		map[string]string{"success_action_status": "201"}, []any{"starts-with", "$x-amz-meta-from", ""})
	fields["success_action_status"], fields["x-amz-meta-from"] = "201", "browser"

	status, body := upload(t, bucket, fields, "hello")
	require.Equal(t, http.StatusCreated, status, body)
	require.Contains(t, body, "<Key>in/a.txt</Key>")

	got, err := owner.GetObject(t.Context(), &s3.GetObjectInput{Bucket: aws.String("uploads"), Key: aws.String("in/a.txt")})
	require.NoError(t, err)

	data, err := io.ReadAll(got.Body)
	require.NoError(t, err)
	require.Equal(t, "hello", string(data))
	require.Equal(t, map[string]string{"from": "browser"}, got.Metadata)

	with := func(name, value string) map[string]string {
		changed := map[string]string{name: value}
		for k, v := range fields {
			if !strings.EqualFold(k, name) {
				changed[k] = v
			}
		}

		return changed
	}

	forLambda := with("key", "functions/f/code")
	forLambda["X-Amz-Credential"] = strings.Replace(fields["X-Amz-Credential"], "/s3/", "/lambda/", 1)
	require.NotEqual(t, fields["X-Amz-Credential"], forLambda["X-Amz-Credential"])

	reader := client("reader", strings.ReplaceAll(allowS3, "s3:*", "s3:GetObject"))

	for name, tc := range map[string]struct {
		url    string
		fields map[string]string
		file   string
		want   string
	}{
		"another key":        {bucket, with("key", "in/b.txt"), "hello", "AccessDenied"},
		"another bucket":     {url + "/elsewhere", fields, "hello", "AccessDenied"},
		"a field not signed": {bucket, with("x-amz-storage-class", "GLACIER"), "hello", "Extra input fields"},
		"a file too large":   {bucket, fields, "hello hello hello", "EntityTooLarge"},
		"another signature":  {bucket, with("x-amz-signature", strings.Repeat("0", 64)), "hello", "SignatureDoesNotMatch"},
		"another policy":     {bucket, with("policy", "e30="), "hello", "SignatureDoesNotMatch"},
		"no signature":       {bucket, map[string]string{"key": "a", "policy": fields["policy"]}, "hello", "AccessDenied"},
		"no permission":      {bucket, signForm(t, reader, "in/a.txt"), "hello", "AccessDenied"},
		// The upload is the PUT /2015-03-31/functions/f/code of Lambda. Signed
		// for S3 it is a bucket S3 does not find in the policy.
		"path of another service":    {url + "/2015-03-31", with("key", "functions/f/code"), "hello", "AccessDenied"},
		"signed for another service": {url + "/2015-03-31", forLambda, "hello", "missing Authentication Token"},
	} {
		status, body := upload(t, tc.url, tc.fields, tc.file)
		require.GreaterOrEqual(t, status, http.StatusBadRequest, name)
		require.Contains(t, body, tc.want, name)
	}

	clock.Advance(6 * time.Minute)

	status, body = upload(t, bucket, fields, "hello")
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "Policy expired")
}

// TestPostObjectResponse: without a status the answer is 204, and a redirect
// names the object. The file name fills in ${filename}.
func TestPostObjectResponse(t *testing.T) {
	url, _, client := postServer(t)
	owner := client("owner", allowS3)

	fields := signForm(t, owner, "a.txt")
	status, body := upload(t, url+"/uploads", fields, "x")
	require.Equal(t, http.StatusNoContent, status, body)

	fields = signForm(t, owner, "dir/${filename}", []any{"starts-with", "$key", "dir/"},
		[]any{"eq", "$success_action_redirect", "http://app.test/done"})
	fields["success_action_redirect"] = "http://app.test/done"
	status, body = upload(t, url+"/uploads", fields, "x")
	require.Equal(t, http.StatusSeeOther, status, body)
	require.True(t, strings.HasPrefix(body, "http://app.test/done?bucket=uploads&etag="), body)
	require.True(t, strings.HasSuffix(body, "&key=dir%2Fcat.txt"), body)
}

// TestPostObjectWithoutAuth: the policy counts without --enforce-auth too, the
// signature does not.
func TestPostObjectWithoutAuth(t *testing.T) {
	cloud := cloudemu.NewAWS()
	ts := httptest.NewServer(awsserver.New(awsserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	require.NoError(t, cloud.S3.CreateBucket(t.Context(), "uploads"))

	fields := signForm(t, s3.NewFromConfig(sdkconfig.AWS("", "us-east-1", "test", "test", "")), "a.txt")
	status, body := upload(t, ts.URL+"/uploads", fields, "x")
	require.Equal(t, http.StatusNoContent, status, body)

	status, body = upload(t, ts.URL+"/uploads", formV2(t, s3.NewFromConfig(sdkconfig.AWS("", "us-east-1", "test", "test", "")), "a.txt"), "x")
	require.Equal(t, http.StatusNoContent, status, body)

	fields["key"] = "b.txt"
	status, body = upload(t, ts.URL+"/uploads", fields, "x")
	require.Equal(t, http.StatusForbidden, status, body)
}

// formV2 is the form that generate_presigned_post of boto3 makes by default for
// us-east-1: Signature Version 2, with the key and the signature in fields that
// the policy doesn't name.
func formV2(t *testing.T, c *s3.Client, key string) map[string]string {
	t.Helper()

	creds, err := c.Options().Credentials.Retrieve(t.Context())
	require.NoError(t, err)

	policy := base64.StdEncoding.EncodeToString([]byte(`{"expiration": "` + time.Now().UTC().Add(time.Minute).Format(time.RFC3339) +
		`", "conditions": [{"bucket": "uploads"}, {"key": "` + key + `"}]}`))
	mac := hmac.New(sha1.New, []byte(creds.SecretAccessKey))
	mac.Write([]byte(policy))

	return map[string]string{
		"key": key, "AWSAccessKeyId": creds.AccessKeyID, "policy": policy, "signature": base64.StdEncoding.EncodeToString(mac.Sum(nil)),
	}
}

func TestPostObjectSignatureVersion2(t *testing.T) {
	url, clock, client := postServer(t)
	owner := client("owner", allowS3)
	reader := client("reader", strings.ReplaceAll(allowS3, "s3:*", "s3:GetObject"))
	other := formV2(t, reader, "a.txt")

	with := func(name, value string) map[string]string {
		fields := formV2(t, owner, "a.txt")
		fields[name] = value

		return fields
	}

	for name, tc := range map[string]struct {
		fields map[string]string
		want   string
	}{
		"another signature": {with("signature", other["signature"]), "SignatureDoesNotMatch"},
		"no signature":      {with("signature", ""), "SignatureDoesNotMatch"},
		"another policy":    {with("policy", "e30="), "SignatureDoesNotMatch"},
		"unknown key":       {with("AWSAccessKeyId", "AKIAUNKNOWN"), "InvalidAccessKeyId"},
		"another file name": {with("key", "b.txt"), "Policy Condition failed"},
		"field not signed":  {with("x-amz-storage-class", "GLACIER"), "Extra input fields"},
		"no permission":     {other, "AccessDenied"},
	} {
		status, body := upload(t, url+"/uploads", tc.fields, "x")
		require.GreaterOrEqual(t, status, http.StatusBadRequest, name)
		require.Contains(t, body, tc.want, name)
	}

	status, body := upload(t, url+"/uploads", formV2(t, owner, "a.txt"), "x")
	require.Equal(t, http.StatusNoContent, status, body)

	clock.Advance(2 * time.Minute)

	status, body = upload(t, url+"/uploads", formV2(t, owner, "a.txt"), "x")
	require.Equal(t, http.StatusForbidden, status)
	require.Contains(t, body, "Policy expired")
}
