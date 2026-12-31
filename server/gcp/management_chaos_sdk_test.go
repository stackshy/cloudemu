package gcp_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"google.golang.org/api/cloudkms/v1"
	crm1 "google.golang.org/api/cloudresourcemanager/v1"
	crm3 "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/option"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestChaosReachesManagementServices runs one read and one write of Cloud KMS,
// Resource Manager and the shared resource IAM policies with the real SDKs: an
// outage of the service must fail both, and both must work again after it.
func TestChaosReachesManagementServices(t *testing.T) {
	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("chaos-proj"), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)

	ctx := context.Background()
	opts := []option.ClientOption{option.WithEndpoint(ts.URL), option.WithoutAuthentication()}

	kms, err := cloudkms.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	projects, err := crm3.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	policies, err := crm1.NewService(ctx, opts...)
	if err != nil {
		t.Fatal(err)
	}

	const location = "projects/chaos-proj/locations/global"

	rings := kms.Projects.Locations.KeyRings

	calls := []struct {
		native, name string
		do           func(id string) error
	}{
		{"kms", "read", func(string) error { _, e := rings.List(location).Do(); return e }},
		{"kms", "write", func(id string) error {
			_, e := rings.Create(location, &cloudkms.KeyRing{}).KeyRingId(id).Do()
			return e
		}},
		{"resourcemanager", "read", func(string) error { _, e := projects.Projects.Get("projects/chaos-proj").Do(); return e }},
		{"resourcemanager", "write", func(id string) error {
			_, e := projects.Projects.Create(&crm3.Project{ProjectId: id}).Do()
			return e
		}},
		{"resourceiam", "read", func(string) error {
			_, e := policies.Projects.GetIamPolicy("chaos-proj", &crm1.GetIamPolicyRequest{}).Do()
			return e
		}},
		{"resourceiam", "write", func(string) error {
			_, e := policies.Projects.SetIamPolicy("chaos-proj", &crm1.SetIamPolicyRequest{Policy: &crm1.Policy{}}).Do()
			return e
		}},
	}

	for _, c := range calls {
		t.Run(c.native+" "+c.name, func(t *testing.T) {
			if e := c.do("before-outage"); e != nil {
				t.Fatalf("before the outage: %v", e)
			}

			outage := engine.Apply(chaos.Only(chaos.Filter{Native: c.native}, chaos.ServiceOutage("", time.Hour)))
			e := c.do("during-outage")

			outage.Stop()

			if e == nil {
				t.Error("succeeded during an outage of the service")
			}

			if e = c.do("after-outage"); e != nil {
				t.Errorf("after the outage: %v", e)
			}
		})
	}
}

// TestLatencyReachesManagementServices checks that a latency rule on a service
// slows a real SDK call to it.
func TestLatencyReachesManagementServices(t *testing.T) {
	const extra = 150 * time.Millisecond

	engine := chaos.New(config.RealClock{})
	t.Cleanup(engine.Stop)

	ts := httptest.NewServer(gcpserver.NewFromProvider(cloudemu.NewGCP(config.WithGCPProjects("chaos-proj"), config.WithInterceptors(engine))))
	t.Cleanup(ts.Close)

	projects, err := crm3.NewService(context.Background(), option.WithEndpoint(ts.URL), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}

	engine.Apply(chaos.Only(chaos.Filter{Native: "resourcemanager"}, chaos.LatencySpike("", extra, time.Hour)))

	start := time.Now()

	if _, err = projects.Projects.Get("projects/chaos-proj").Do(); err != nil {
		t.Fatal(err)
	}

	if took := time.Since(start); took < extra {
		t.Errorf("projects.get took %v under a latency spike of %v", took, extra)
	}
}
