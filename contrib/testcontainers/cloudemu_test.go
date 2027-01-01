package cloudemu_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"

	cloudemu "github.com/stackshy/cloudemu/contrib/testcontainers"
)

// testImage is built once from the repo Dockerfile so the test doesn't depend
// on a published image. Override with CLOUDEMU_TEST_IMAGE to use another tag.
const testImage = "cloudemu:tctest"

// requireDocker fails a container test on a host without Docker. It does not
// skip: a skipped test would leave the CI job green with no container started.
func requireDocker(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatalf("this test needs Docker: %v. Without it, run only go test -run TestWithEnforceAuth", err)
	}
}

func TestMain(m *testing.M) {
	if _, err := exec.LookPath("docker"); err == nil && os.Getenv("CLOUDEMU_TEST_IMAGE") == "" {
		build := exec.Command("docker", "build", "-t", testImage, "../..")
		build.Stdout, build.Stderr = os.Stderr, os.Stderr
		if err := build.Run(); err != nil {
			os.Stderr.WriteString("docker build failed: " + err.Error() + "\n")
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func image() string {
	if v := os.Getenv("CLOUDEMU_TEST_IMAGE"); v != "" {
		return v
	}
	return testImage
}

// TestRunResetSeed is the #248 acceptance: start the container, drive it over
// its mapped endpoint, and exercise the reset/seed control plane.
func TestRunResetSeed(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()

	ctr, err := cloudemu.Run(ctx, cloudemu.WithImage(image()))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = ctr.Terminate(ctx)
	})

	ep, err := ctr.AWSEndpoint(ctx)
	if err != nil {
		t.Fatalf("AWSEndpoint: %v", err)
	}

	// Drive the S3 wire against the container: create a bucket + object, read back.
	put(t, ep+"/tc-bucket", "")
	put(t, ep+"/tc-bucket/hello.txt", "hi from testcontainers")
	if body := get(t, ep+"/tc-bucket/hello.txt"); body != "hi from testcontainers" {
		t.Fatalf("object body = %q, want %q", body, "hi from testcontainers")
	}

	// Reset clears it.
	if err := ctr.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if code := status(t, ep+"/tc-bucket/hello.txt"); code == http.StatusOK {
		t.Fatal("object still present after Reset")
	}

	// Seed loads a fixture, readable back over the wire.
	fixture := map[string]any{
		"buckets": []map[string]any{
			{"name": "seeded", "objects": []map[string]any{{"key": "k.txt", "body": "from seed"}}},
		},
	}
	if err := ctr.Seed(ctx, fixture); err != nil {
		t.Fatalf("Seed: %v", err)
	}
	if body := get(t, ep+"/seeded/k.txt"); body != "from seed" {
		t.Fatalf("seeded object = %q, want %q", body, "from seed")
	}
}

// TestEnforceAuthAdminToken runs the container with --enforce-auth: Reset and
// Seed carry the admin token, an unauthenticated reset is refused, and health
// (the readiness probe) stays open.
func TestEnforceAuthAdminToken(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()

	ctr, err := cloudemu.Run(ctx, cloudemu.WithImage(image()), cloudemu.WithEnforceAuth("tc-admin-token"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = ctr.Terminate(ctx)
	})

	ep, err := ctr.AWSEndpoint(ctx)
	if err != nil {
		t.Fatalf("AWSEndpoint: %v", err)
	}

	if code := status(t, ep+"/_cloudemu/health"); code != http.StatusOK {
		t.Fatalf("health = %d, want 200", code)
	}
	if code := status(t, ep+"/_cloudemu/snapshot"); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated snapshot = %d, want 401", code)
	}

	if err := ctr.Reset(ctx); err != nil {
		t.Fatalf("Reset with the token: %v", err)
	}

	fixture := map[string]any{"iamUsers": []map[string]any{{
		"name":       "boot",
		"accessKeys": []map[string]any{{"accessKeyId": "AKIATESTCONTAINERS01", "secretAccessKey": "tc-secret"}},
	}}}
	if err := ctr.Seed(ctx, fixture); err != nil {
		t.Fatalf("Seed with the token: %v", err)
	}
}

// TestOCIEndpoint starts OCI, which is off by default, and reads its Object
// Storage namespace at OCIEndpoint.
func TestOCIEndpoint(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()

	ctr, err := cloudemu.Run(ctx, cloudemu.WithImage(image()),
		testcontainers.WithCmd("serve", "--host", "0.0.0.0", "--providers", "aws,azure,gcp,oci"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = ctr.Terminate(ctx)
	})

	oci, err := ctr.OCIEndpoint(ctx)
	if err != nil {
		t.Fatalf("OCIEndpoint: %v", err)
	}
	resp, err := http.Get(oci + "/n/")
	if err != nil {
		t.Fatalf("GET %s/n/: %v", oci, err)
	}
	defer resp.Body.Close()

	var namespace string
	if err := json.NewDecoder(resp.Body).Decode(&namespace); err != nil || namespace == "" || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s/n/ = %d, namespace %q, %v; want 200 and a namespace", oci, resp.StatusCode, namespace, err)
	}
}

// TestKubernetesEndpoint reads the API of an EKS cluster at KubernetesEndpoint
// and the path of the cluster, and trusts only the CA that EKS returns.
func TestKubernetesEndpoint(t *testing.T) {
	requireDocker(t)
	ctx := context.Background()

	ctr, err := cloudemu.Run(ctx, cloudemu.WithImage(image()))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = ctr.Terminate(ctx)
	})

	aws, err := ctr.AWSEndpoint(ctx)
	if err != nil {
		t.Fatalf("AWSEndpoint: %v", err)
	}
	k8s, err := ctr.KubernetesEndpoint(ctx)
	if err != nil {
		t.Fatalf("KubernetesEndpoint: %v", err)
	}

	path, ca := createCluster(t, aws)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		t.Fatalf("EKS returned no CA certificate: %q", ca)
	}
	client := &http.Client{Transport: &http.Transport{
		// The name is in the certificate; the address of a Docker host may not be.
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool, ServerName: "localhost"},
	}}

	resp, err := client.Get(k8s + path + "/api/v1/namespaces/default")
	if err != nil {
		t.Fatalf("GET the default namespace: %v", err)
	}
	defer resp.Body.Close()
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", resp.Request.URL, resp.StatusCode, body)
	}
}

// createCluster makes an EKS cluster and returns the path of its API and its CA.
func createCluster(t *testing.T, aws string) (path string, ca []byte) {
	t.Helper()
	resp, err := http.Post(aws+"/clusters", "application/json", strings.NewReader(`{
		"name": "tc", "roleArn": "arn:aws:iam::000000000000:role/eks",
		"resourcesVpcConfig": {"subnetIds": ["subnet-a", "subnet-b"]}}`))
	if err != nil {
		t.Fatalf("create the cluster: %v", err)
	}
	defer resp.Body.Close()

	var out struct {
		Cluster struct {
			Endpoint             string
			CertificateAuthority struct{ Data []byte }
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("create the cluster = %d, decode: %v", resp.StatusCode, err)
	}

	u, err := url.Parse(out.Cluster.Endpoint)
	if err != nil {
		t.Fatalf("cluster endpoint: %v", err)
	}
	return u.Path, out.Cluster.CertificateAuthority.Data
}

func put(t *testing.T, url, body string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", url, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT %s = %d", url, resp.StatusCode)
	}
}

func get(t *testing.T, url string) string {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func status(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	resp.Body.Close()
	return resp.StatusCode
}
