package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/iam"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

const (
	registryRowRepo  = "rt/registry-auth"
	registryRowMedia = "application/vnd.oci.image.index.v1+json"
	// An empty index is the one manifest that needs no uploaded blob.
	registryRowManifest = `{"schemaVersion":2,"mediaType":"` + registryRowMedia + `","manifests":[]}`
	registryManifestURL = "/v2/" + registryRowRepo + "/manifests/v1"
)

// registryLogin returns the Basic credential docker login stores for key.
func registryLogin(ctx context.Context, inst *servetest.Instance, key awsKey) (string, error) {
	out, err := ecr.NewFromConfig(awsConfig(inst, awsRegion, key)).GetAuthorizationToken(ctx, &ecr.GetAuthorizationTokenInput{})
	if err != nil {
		return "", fmt.Errorf("GetAuthorizationToken: %w", err)
	}

	return "Basic " + aws.ToString(out.AuthorizationData[0].AuthorizationToken), nil
}

func registryCall(ctx context.Context, inst *servetest.Instance, method, path, auth, body string) (*rawResponse, error) {
	header := map[string]string{}
	if auth != "" {
		header["Authorization"] = auth
	}

	if body != "" {
		header["Content-Type"] = registryRowMedia
	}

	return rawCall(ctx, inst, method, inst.URL[servetest.AWS]+path, body, header)
}

// wantRegistry sends one registry request and checks its status.
func wantRegistry(ctx context.Context, inst *servetest.Instance, method, path, auth, body string, want int) error {
	resp, err := registryCall(ctx, inst, method, path, auth, body)
	if err != nil {
		return err
	}

	return resp.want(method+" "+path, want)
}

// awsRegistryBasic is G55: under --enforce-auth a docker login with the token
// GetAuthorizationToken issues reads and pushes, a request without one or with a
// made up password gets 401, and IAM still decides each action.
func awsRegistryBasic(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	cfg := awsConfig(inst, awsRegion, seededAWSKey)
	if _, err := ecr.NewFromConfig(cfg).CreateRepository(ctx, &ecr.CreateRepositoryInput{RepositoryName: aws.String(registryRowRepo)}); err != nil {
		return err
	}

	admin, err := registryLogin(ctx, inst, seededAWSKey)
	if err != nil {
		return err
	}

	puller, err := iamUserWithPolicy(ctx, iam.NewFromConfig(cfg), "puller", "ecr:GetAuthorizationToken", "ecr:BatchGetImage")
	if err != nil {
		return err
	}

	pull, err := registryLogin(ctx, inst, puller)
	if err != nil {
		return err
	}

	return errors.Join(
		wantRegistry(ctx, inst, http.MethodGet, "/v2/", "", "", http.StatusUnauthorized),
		wantRegistry(ctx, inst, http.MethodGet, "/v2/", "Basic QVdTOmNsb3VkZW11", "", http.StatusUnauthorized),
		wantRegistry(ctx, inst, http.MethodGet, "/v2/", admin, "", http.StatusOK),
		wantRegistry(ctx, inst, http.MethodPut, registryManifestURL, admin, registryRowManifest, http.StatusCreated),
		wantRegistry(ctx, inst, http.MethodGet, registryManifestURL, pull, "", http.StatusOK),
		wantRegistry(ctx, inst, http.MethodPut, registryManifestURL, pull, registryRowManifest, http.StatusForbidden),
	)
}

// registryPusherKey is the state row's own IAM user: the snapshot guard runs
// every enforced row on one server, where seededAWSKey can be seeded once.
var registryPusherKey = awsKey{id: "AKIAREGISTRYPUSHER00", secret: "registry-pusher-secret"}

func ecrTokenCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := seedAWSUser(ctx, e.Inst, "registry-pusher", registryPusherKey); err != nil {
		return nil, err
	}

	auth, err := registryLogin(ctx, e.Inst, registryPusherKey)

	return servetest.Ref{"auth": auth}, err
}

func ecrTokenRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	resp, err := registryCall(ctx, e.Inst, http.MethodGet, "/v2/", r["auth"], "")
	if err != nil {
		return nil, err
	}

	if resp.Status == http.StatusUnauthorized {
		return nil, servetest.ErrNotFound
	}

	return servetest.Observed{"status": strconv.Itoa(resp.Status)}, nil
}

// ecrTokenCheck pushes with the token: it still acts as the caller that asked for
// it.
func ecrTokenCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	client := ecr.NewFromConfig(awsConfig(e.Inst, awsRegion, registryPusherKey))
	if _, err := client.CreateRepository(ctx, &ecr.CreateRepositoryInput{RepositoryName: aws.String(registryRowRepo)}); err != nil {
		return err
	}

	return wantRegistry(ctx, e.Inst, http.MethodPut, registryManifestURL, r["auth"], registryRowManifest, http.StatusCreated)
}
