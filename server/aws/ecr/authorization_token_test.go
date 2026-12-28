package ecr_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// authRegistry is an AWS server that checks credentials.
type authRegistry struct {
	cloud *awsprovider.Provider
	clock *config.FakeClock
	url   string
}

func newAuthRegistry(t *testing.T) *authRegistry {
	t.Helper()

	clock := config.NewFakeClock(time.Now().UTC().Truncate(time.Second))
	cloud := cloudemu.NewAWS(config.WithClock(clock))
	d := awsserver.DriversFrom(cloud)
	d.EnforceAuth = true

	ts := httptest.NewServer(awsserver.New(d))
	t.Cleanup(ts.Close)

	return &authRegistry{cloud: cloud, clock: clock, url: ts.URL}
}

// login creates the IAM user name with one policy statement and returns the
// Basic credential GetAuthorizationToken gives it.
func (a *authRegistry) login(t *testing.T, name string, actions ...string) string {
	t.Helper()

	if _, err := a.cloud.IAM.CreateUser(t.Context(), iamdriver.UserConfig{Name: name}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	list, err := json.Marshal(append([]string{"ecr:GetAuthorizationToken"}, actions...))
	if err != nil {
		t.Fatal(err)
	}

	policy, err := a.cloud.IAM.CreatePolicy(t.Context(), iamdriver.PolicyConfig{
		Name: name, PolicyDocument: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":` + string(list) + `,"Resource":"*"}]}`,
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}

	if err = a.cloud.IAM.AttachUserPolicy(t.Context(), name, policy.ARN); err != nil {
		t.Fatalf("AttachUserPolicy: %v", err)
	}

	key, err := a.cloud.IAM.CreateAccessKey(t.Context(), iamdriver.AccessKeyConfig{UserName: name})
	if err != nil {
		t.Fatalf("CreateAccessKey: %v", err)
	}

	client := awsecr.NewFromConfig(sdkconfig.AWS(a.url, "us-east-1", key.AccessKeyID, key.SecretAccessKey, ""))

	out, err := client.GetAuthorizationToken(t.Context(), &awsecr.GetAuthorizationTokenInput{})
	if err != nil {
		t.Fatalf("GetAuthorizationToken: %v", err)
	}

	return "Basic " + aws.ToString(out.AuthorizationData[0].AuthorizationToken)
}

// call sends one registry request and returns its status and first error message.
func (a *authRegistry) call(t *testing.T, method, path, auth string) (status int, message string) {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), method, a.url+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}

	if auth != "" {
		req.Header.Set("Authorization", auth)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}

	var body struct {
		Errors []struct{ Message string } `json:"errors"`
	}

	if json.Unmarshal(raw, &body) == nil && len(body.Errors) > 0 {
		message = body.Errors[0].Message
	}

	if resp.StatusCode == http.StatusUnauthorized && !strings.HasPrefix(resp.Header.Get("WWW-Authenticate"), "Basic ") {
		t.Errorf("%s %s: 401 without a Basic challenge", method, path)
	}

	return resp.StatusCode, message
}

func TestExpiredTokenRejected(t *testing.T) {
	reg := newAuthRegistry(t)
	auth := reg.login(t, "ci")

	if status, msg := reg.call(t, http.MethodGet, "/v2/", auth); status != http.StatusOK {
		t.Fatalf("GET /v2/ with a new token = %d %s, want 200", status, msg)
	}

	reg.clock.Advance(12 * time.Hour)

	const expired = "Your authorization token has expired. Reauthenticate and try again."

	if status, msg := reg.call(t, http.MethodGet, "/v2/", auth); status != http.StatusUnauthorized || msg != expired {
		t.Fatalf("GET /v2/ with an expired token = %d %q, want 401 %q", status, msg, expired)
	}
}

func TestDeletedUserTokenRejected(t *testing.T) {
	reg := newAuthRegistry(t)
	auth := reg.login(t, "leaver")

	policies, err := reg.cloud.IAM.ListAttachedUserPolicies(t.Context(), "leaver")
	if err != nil {
		t.Fatalf("ListAttachedUserPolicies: %v", err)
	}

	for _, arn := range policies {
		if err = reg.cloud.IAM.DetachUserPolicy(t.Context(), "leaver", arn); err != nil {
			t.Fatalf("DetachUserPolicy: %v", err)
		}
	}

	keys, err := reg.cloud.IAM.ListAccessKeys(t.Context(), "leaver")
	if err != nil {
		t.Fatalf("ListAccessKeys: %v", err)
	}

	for i := range keys {
		if err = reg.cloud.IAM.DeleteAccessKey(t.Context(), "leaver", keys[i].AccessKeyID); err != nil {
			t.Fatalf("DeleteAccessKey: %v", err)
		}
	}

	if err = reg.cloud.IAM.DeleteUser(t.Context(), "leaver"); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	if status, _ := reg.call(t, http.MethodGet, "/v2/", auth); status != http.StatusUnauthorized {
		t.Fatalf("GET /v2/ with the token of a deleted user = %d, want 401", status)
	}

	if _, err = reg.cloud.IAM.CreateUser(t.Context(), iamdriver.UserConfig{Name: "leaver"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if status, _ := reg.call(t, http.MethodGet, "/v2/", auth); status != http.StatusUnauthorized {
		t.Fatalf("GET /v2/ after the name was taken again = %d, want 401", status)
	}
}

// TestRegistryActionsAuthorized: IAM decides each registry request by its ECR
// action, not by the token alone.
func TestRegistryActionsAuthorized(t *testing.T) {
	reg := newAuthRegistry(t)
	auth := reg.login(t, "puller", "ecr:ListImages")

	for path, want := range map[string]int{
		"/v2/app/tags/list":        http.StatusNotFound, // allowed: there is no such repository
		"/v2/app/manifests/latest": http.StatusForbidden,
	} {
		if status, msg := reg.call(t, http.MethodGet, path, auth); status != want {
			t.Errorf("GET %s = %d %s, want %d", path, status, msg, want)
		}
	}

	// A client asks for referrers before it falls back to the tag schema.
	reader := reg.login(t, "reader", "ecr:BatchGetImage")
	if status, msg := reg.call(t, http.MethodGet, "/v2/app/referrers/sha256:"+strings.Repeat("a", 64), reader); status != http.StatusNotFound {
		t.Errorf("GET referrers = %d %s, want 404", status, msg)
	}

	if status, _ := reg.call(t, http.MethodPost, "/v2/app/blobs/uploads/", auth); status != http.StatusForbidden {
		t.Errorf("a push of a pull-only user = %d, want 403", status)
	}
}
