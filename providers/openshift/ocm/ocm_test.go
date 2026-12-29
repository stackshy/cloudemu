package ocm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/providers/openshift/ocm"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	ocmdriver "github.com/stackshy/cloudemu/v2/services/ocm/driver"
)

func TestOCM_CreateGetListDelete(t *testing.T) {
	m := ocm.New(config.NewOptions())
	ctx := context.Background()

	c, err := m.CreateCluster(ctx, ocmdriver.ClusterInput{Name: "c1", Region: "us-east-1"})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if c.State != "ready" || c.Product != "rosa" || c.Version != "4.16.0" || c.CloudProvider != "aws" {
		t.Errorf("defaults wrong: %+v", c)
	}

	got, err := m.GetCluster(ctx, c.ID)
	if err != nil || got.Name != "c1" {
		t.Fatalf("GetCluster: %v %+v", err, got)
	}

	if list := m.ListClusters(ctx); len(list) != 1 {
		t.Fatalf("ListClusters: got %d, want 1", len(list))
	}

	if err := m.DeleteCluster(ctx, c.ID); err != nil {
		t.Fatalf("DeleteCluster: %v", err)
	}

	if _, err := m.GetCluster(ctx, c.ID); !cerrors.IsNotFound(err) {
		t.Errorf("GetCluster after delete: want NotFound, got %v", err)
	}
}

func TestOCM_ErrorPaths(t *testing.T) {
	m := ocm.New(config.NewOptions())
	ctx := context.Background()

	if _, err := m.CreateCluster(ctx, ocmdriver.ClusterInput{}); !cerrors.IsInvalidArgument(err) {
		t.Errorf("empty name: want InvalidArgument, got %v", err)
	}

	// ROSA cluster names are lowercase DNS labels of at most 54 characters.
	for _, name := range []string{
		"Bad Name!!", "UPPER", "1starts-with-digit", "ends-with-dash-", "dot.name", strings.Repeat("a", 55),
	} {
		if _, err := m.CreateCluster(ctx, ocmdriver.ClusterInput{Name: name}); !cerrors.IsInvalidArgument(err) {
			t.Errorf("name %q: want InvalidArgument, got %v", name, err)
		}
	}

	for _, name := range []string{"a", "my-cluster-1", strings.Repeat("a", 54)} {
		if _, err := m.CreateCluster(ctx, ocmdriver.ClusterInput{Name: name}); err != nil {
			t.Errorf("name %q: %v", name, err)
		}
	}

	if _, err := m.GetCluster(ctx, "nope"); !cerrors.IsNotFound(err) {
		t.Errorf("get missing: want NotFound, got %v", err)
	}

	if err := m.DeleteCluster(ctx, "nope"); !cerrors.IsNotFound(err) {
		t.Errorf("delete missing: want NotFound, got %v", err)
	}

	// No data plane wired -> Kubeconfig fails precondition (no api server).
	c, _ := m.CreateCluster(ctx, ocmdriver.ClusterInput{Name: "c1"})

	if _, err := m.CreateCluster(ctx, ocmdriver.ClusterInput{Name: "c1"}); !cerrors.IsAlreadyExists(err) {
		t.Errorf("duplicate name: want AlreadyExists, got %v", err)
	}

	if _, err := m.Kubeconfig(ctx, c.ID); err == nil || !strings.Contains(err.Error(), "no data plane") {
		t.Errorf("Kubeconfig without data plane: want failure, got %v", err)
	}
}

// TestOCM_SnapshotRoundTrip proves a restored mock serves the same cluster under
// the same id, with every field intact, and keeps the link to its data plane:
// the kubeconfig still names the same server, and a Delete after the restore
// still removes the data-plane cluster.
func TestOCM_SnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()

	k8s := kubernetes.NewAPIServer()
	k8s.SetBaseURL("https://127.0.0.1:4566")

	// Both mocks advertise the CA of the one data plane, as serve sets it.
	ca := config.WithClusterCA(kubernetes.NewPKI())

	src := ocm.New(config.NewOptions(ca))
	src.SetK8sAPI(k8s)

	c, err := src.CreateCluster(ctx, ocmdriver.ClusterInput{
		Name: "c1", Region: "us-east-1",
		Properties: map[string]string{"rosa_creator_arn": "arn:aws:iam::123456789012:user/alice"},
		STSRoleARN: "arn:aws:iam::123456789012:role/Installer", STSSupportRoleARN: "arn:aws:iam::123456789012:role/Support",
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	// A returned cluster is a copy: changing its properties leaves the store alone.
	c.Properties["rosa_creator_arn"] = "changed"

	if again, _ := src.GetCluster(ctx, c.ID); again.Properties["rosa_creator_arn"] != "arn:aws:iam::123456789012:user/alice" {
		t.Fatalf("stored properties changed through a returned cluster: %v", again.Properties)
	}

	c.Properties["rosa_creator_arn"] = "arn:aws:iam::123456789012:user/alice"

	wantKubeconfig, err := src.Kubeconfig(ctx, c.ID)
	if err != nil {
		t.Fatalf("Kubeconfig: %v", err)
	}

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	dst := ocm.New(config.NewOptions(ca))
	dst.SetK8sAPI(k8s)

	if err := dst.Restore(ctx, data); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	got, err := dst.GetCluster(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCluster after restore: %v", err)
	}

	if !reflect.DeepEqual(*got, *c) {
		t.Errorf("restored cluster differs:\n got  %+v\n want %+v", *got, *c)
	}

	gotKubeconfig, err := dst.Kubeconfig(ctx, c.ID)
	if err != nil || string(gotKubeconfig) != string(wantKubeconfig) {
		t.Errorf("restored kubeconfig differs (err %v):\n got  %s\n want %s", err, gotKubeconfig, wantKubeconfig)
	}

	_, uid, _ := strings.Cut(c.APIURL, "/k8s/")
	if k8s.Lookup(uid) == nil {
		t.Fatalf("precondition: data-plane cluster %s not registered", uid)
	}

	if err := dst.DeleteCluster(ctx, c.ID); err != nil {
		t.Fatalf("DeleteCluster after restore: %v", err)
	}

	if k8s.Lookup(uid) != nil {
		t.Error("DeleteCluster after restore left the data-plane cluster behind (k8sUIDs not restored)")
	}

	if err := dst.Restore(ctx, snapshot.Segment{State: []byte("{")}); err == nil {
		t.Error("Restore of a broken snapshot: want error, got nil")
	}
}

// TestOCM_ClusterReportsAWSPlatform: the data plane of a ROSA cluster says it
// runs on AWS in the cluster's own region.
func TestOCM_ClusterReportsAWSPlatform(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	m := ocm.New(config.NewOptions())
	m.SetK8sAPI(api)

	c, err := m.CreateCluster(context.Background(), ocmdriver.ClusterInput{Name: "c1", Region: "eu-west-1"})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	resp, err := http.Get(c.APIURL + "/apis/config.openshift.io/v1/infrastructures/cluster") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET infrastructure: %v", err)
	}
	defer resp.Body.Close()

	var infra struct {
		Status struct {
			Platform       string `json:"platform"`
			PlatformStatus struct {
				AWS struct {
					Region string `json:"region"`
				} `json:"aws"`
			} `json:"platformStatus"`
		} `json:"status"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&infra); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if infra.Status.Platform != "AWS" || infra.Status.PlatformStatus.AWS.Region != "eu-west-1" {
		t.Errorf("infrastructure platform %q region %q, want AWS in eu-west-1", infra.Status.Platform, infra.Status.PlatformStatus.AWS.Region)
	}
}

// TestOCM_ClusterVersionFollowsRequestedVersion: a ROSA cluster created with a
// version reports that version in its data plane's ClusterVersion, so rosa
// describe and oc get clusterversion agree.
func TestOCM_ClusterVersionFollowsRequestedVersion(t *testing.T) {
	api := kubernetes.NewAPIServer()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)
	api.SetBaseURL(ts.URL)

	m := ocm.New(config.NewOptions())
	m.SetK8sAPI(api)

	c, err := m.CreateCluster(context.Background(), ocmdriver.ClusterInput{Name: "c1", Region: "us-east-1", Version: "4.14.16"})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	resp, err := http.Get(c.APIURL + "/apis/config.openshift.io/v1/clusterversions/version") //nolint:noctx // test.
	if err != nil {
		t.Fatalf("GET clusterversion: %v", err)
	}
	defer resp.Body.Close()

	var cv struct {
		Status struct {
			Desired struct {
				Version string `json:"version"`
			} `json:"desired"`
			History []struct {
				Version string `json:"version"`
			} `json:"history"`
		} `json:"status"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&cv); err != nil {
		t.Fatalf("decode clusterversion: %v", err)
	}

	if cv.Status.Desired.Version != "4.14.16" || len(cv.Status.History) != 1 || cv.Status.History[0].Version != "4.14.16" {
		t.Errorf("clusterversion: desired %q history %+v, want 4.14.16 with one 4.14.16 entry", cv.Status.Desired.Version, cv.Status.History)
	}
}

// TestOperationTimeUsesClock: a minted SSO token and a created cluster take
// their times from the provider clock.
func TestOperationTimeUsesClock(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2023, 3, 4, 5, 6, 7, 0, time.UTC))
	m := ocm.New(config.NewOptions(config.WithClock(fc)))

	tok := m.MintToken()
	if !tok.IssuedAt.Equal(fc.Now()) || !tok.ExpiresAt.Equal(fc.Now().Add(900*time.Second)) || tok.ID == "" {
		t.Fatalf("token = %+v, want issued at %v for 900s", tok, fc.Now())
	}

	fc.Advance(time.Hour)

	c, err := m.CreateCluster(context.Background(), ocmdriver.ClusterInput{Name: "clock", Region: "us-east-1"})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	if !c.CreatedAt.Equal(fc.Now()) {
		t.Fatalf("CreatedAt = %v, want %v", c.CreatedAt, fc.Now())
	}
}
