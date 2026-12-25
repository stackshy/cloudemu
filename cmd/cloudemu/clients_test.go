//go:build unix

package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	awseks "github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// Thin client wrappers for the real-user tests. Each one builds its client
// with internal/sdkconfig against a servetest instance, so no test builds an
// SDK configuration by hand.

func awsS3(inst *servetest.Instance) *s3.Client {
	return s3.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""), func(o *s3.Options) {
		o.UsePathStyle = true
	})
}

func awsIAM(inst *servetest.Instance) *iam.Client {
	return iam.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "test", "test", ""))
}

func awsEKS(inst *servetest.Instance) *awseks.Client {
	return awseks.NewFromConfig(sdkconfig.AWS(inst.URL[servetest.AWS], "us-east-1", "k", "s", ""))
}

func gcpStorage(t *testing.T, inst *servetest.Instance) *storage.Client {
	t.Helper()

	c, err := storage.NewClient(context.Background(), sdkconfig.GCP(inst.URL[servetest.GCP]+"/storage/v1/", nil, "")...)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// azureBlob builds an azblob service client for the Azure listener with
// anonymous credentials (the emulator does not verify SAS or SharedKey
// signatures), trusting the certificate the listener presents.
func azureBlob(t *testing.T, inst *servetest.Instance) *azblob.Client {
	t.Helper()

	endpoint := inst.URL[servetest.Azure]
	opts := sdkconfig.AzureClientOptions(endpoint, inst.HTTPClient())

	c, err := azblob.NewClientWithNoCredential(endpoint+"/", &azblob.ClientOptions{ClientOptions: opts.ClientOptions})
	if err != nil {
		t.Fatalf("azblob client: %v", err)
	}

	return c
}

// azureARM sends one ARM request to the Azure listener and fails the test
// unless it answers want.
func azureARM(t *testing.T, inst *servetest.Instance, method, path, body string, want int) {
	t.Helper()

	req, err := http.NewRequestWithContext(context.Background(), method,
		inst.URL[servetest.Azure]+path+"?api-version=2023-01-31", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := inst.HTTPClient().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
}

// k8sClient trusts the chain the Kubernetes listener presents. Build a new
// one after every restart: the serving CA changes on each start until A12 is
// fixed.
func k8sClient(t *testing.T, inst *servetest.Instance) *http.Client {
	t.Helper()

	ca, err := inst.K8sPresentedCA(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	hc, err := rest.HTTPClientFor(sdkconfig.K8s(inst.URL[servetest.K8s], ca, ""))
	if err != nil {
		t.Fatal(err)
	}

	return hc
}
