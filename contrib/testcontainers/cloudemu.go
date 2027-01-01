// Package cloudemu is a Testcontainers-Go module that runs the cloudemu
// standalone server in a container for out-of-process integration tests.
//
//	ctr, err := cloudemu.Run(ctx)
//	defer ctr.Terminate(ctx)
//	endpoint, _ := ctr.AWSEndpoint(ctx) // point your aws-sdk-go-v2 client here
//	ctr.Reset(ctx)                      // clean slate between tests
//
// It lives in its own module so testcontainers-go (and the Docker client it
// pulls in) never becomes a dependency of the core cloudemu module.
package cloudemu

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// DefaultImage is the published image used unless overridden with WithImage.
const DefaultImage = "ghcr.io/stackshy/cloudemu:latest"

const (
	awsPort   = "4566/tcp"
	azurePort = "4568/tcp"
	gcpPort   = "4569/tcp"
	k8sPort   = "4570/tcp"
	ociPort   = "4571/tcp"
)

// adminTokenEnv is the server's environment fallback for --admin-token.
const adminTokenEnv = "CLOUDEMU_ADMIN_TOKEN"

const startupTimeout = 90 * time.Second

// Container is a running cloudemu server. It embeds the testcontainers
// container, so Terminate and the rest of that API are available directly.
type Container struct {
	*testcontainers.DockerContainer

	// adminToken is sent with Reset and Seed when the server runs with
	// --enforce-auth ("" otherwise).
	adminToken string
}

// WithImage overrides the image (default DefaultImage), e.g. to pin a version
// or use a locally-built tag.
func WithImage(image string) testcontainers.ContainerCustomizer {
	return testcontainers.WithImage(image)
}

// defaultCmd mirrors the image's CMD, used as the base when WithEnforceAuth
// adds its flag and no command was set yet.
func defaultCmd() []string { return []string{"serve", "--host", "0.0.0.0"} }

// WithEnforceAuth starts the server with --enforce-auth. The /_cloudemu
// control plane then needs adminToken, which Reset and Seed send for you; an
// empty adminToken gets a random one generated here and passed to the
// container. Seed your first IAM user (with a known access key) through Seed
// before making signed calls. --enforce-auth is appended to any command set by
// an earlier option (the image's default command otherwise). Readiness waits
// on /_cloudemu/health, which stays open.
func WithEnforceAuth(adminToken string) testcontainers.CustomizeRequestOption {
	// Generate once, outside the closure: Run applies the options twice (once
	// to learn the token), and both passes must agree on it.
	if adminToken == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return func(*testcontainers.GenericContainerRequest) error {
				return fmt.Errorf("generate admin token: %w", err)
			}
		}
		adminToken = hex.EncodeToString(buf)
	}

	return func(req *testcontainers.GenericContainerRequest) error {
		if len(req.Cmd) == 0 {
			req.Cmd = defaultCmd()
		}
		if !slices.Contains(req.Cmd, "--enforce-auth") {
			req.Cmd = append(req.Cmd, "--enforce-auth")
		}

		if req.Env == nil {
			req.Env = map[string]string{}
		}

		req.Env[adminTokenEnv] = adminToken
		req.WaitingFor = wait.ForHTTP("/_cloudemu/health").WithPort(awsPort).WithStartupTimeout(startupTimeout)

		return nil
	}
}

// Run starts a cloudemu container and waits until the AWS endpoint answers.
func Run(ctx context.Context, opts ...testcontainers.ContainerCustomizer) (*Container, error) {
	base := []testcontainers.ContainerCustomizer{
		testcontainers.WithExposedPorts(awsPort, azurePort, gcpPort, k8sPort, ociPort),
		testcontainers.WithWaitStrategy(
			wait.ForHTTP("/").WithPort(awsPort).WithStartupTimeout(startupTimeout),
		),
	}

	ctr, err := testcontainers.Run(ctx, DefaultImage, append(base, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("run cloudemu: %w", err)
	}
	return &Container{DockerContainer: ctr, adminToken: adminTokenFrom(opts)}, nil
}

// adminTokenFrom finds the admin token the options hand the server, whether it
// came from WithEnforceAuth or a plain WithEnv, by applying them to a scratch
// request.
func adminTokenFrom(opts []testcontainers.ContainerCustomizer) string {
	var req testcontainers.GenericContainerRequest
	for _, o := range opts {
		_ = o.Customize(&req)
	}
	return req.Env[adminTokenEnv]
}

// AWSEndpoint is the host URL for the AWS surface (point aws-sdk-go-v2 here with
// BaseEndpoint + path-style).
func (c *Container) AWSEndpoint(ctx context.Context) (string, error) {
	return c.PortEndpoint(ctx, awsPort, "http")
}

// AzureEndpoint is the host URL for the Azure surface (HTTPS, self-signed cert).
func (c *Container) AzureEndpoint(ctx context.Context) (string, error) {
	return c.PortEndpoint(ctx, azurePort, "https")
}

// GCPEndpoint is the host URL for the GCP surface.
func (c *Container) GCPEndpoint(ctx context.Context) (string, error) {
	return c.PortEndpoint(ctx, gcpPort, "http")
}

// OCIEndpoint is the host URL for the OCI surface. OCI is off by default: start
// the container with testcontainers.WithCmd("serve", "--host", "0.0.0.0",
// "--providers", "aws,azure,gcp,oci").
func (c *Container) OCIEndpoint(ctx context.Context) (string, error) {
	return c.PortEndpoint(ctx, ociPort, "http")
}

// KubernetesEndpoint is the host URL for the shared Kubernetes data-plane
// (HTTPS). A cluster is at this URL plus /k8s/<id>, the path of the endpoint
// that EKS, AKS or GKE gives for it: the port in that endpoint is the one inside
// the container. The CA to trust comes with the cluster, and the certificate is
// valid for the name localhost.
func (c *Container) KubernetesEndpoint(ctx context.Context) (string, error) {
	return c.PortEndpoint(ctx, k8sPort, "https")
}

// Reset wipes all emulator state. Call it between tests for a clean slate.
func (c *Container) Reset(ctx context.Context) error {
	return c.control(ctx, "reset", nil)
}

// Seed bulk-loads a fixture into the AWS provider. fixture is marshalled to
// JSON, so pass a seed.Fixtures value or any equivalent structure.
func (c *Container) Seed(ctx context.Context, fixture any) error {
	body, err := json.Marshal(fixture)
	if err != nil {
		return fmt.Errorf("marshal fixture: %w", err)
	}
	return c.control(ctx, "seed", body)
}

func (c *Container) control(ctx context.Context, op string, body []byte) error {
	base, err := c.AWSEndpoint(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/_cloudemu/"+op, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.adminToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.adminToken)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("_cloudemu/%s: status %d: %s", op, resp.StatusCode, msg)
	}
	return nil
}
