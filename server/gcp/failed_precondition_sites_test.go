package gcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	aiplatform "google.golang.org/api/aiplatform/v1"
	"google.golang.org/api/bigquery/v2"
	"google.golang.org/api/bigtableadmin/v2"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/container/v1"
	"google.golang.org/api/datacatalog/v1"
	"google.golang.org/api/eventarc/v1"
	"google.golang.org/api/firestore/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/privateca/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

var (
	errPreconditionAnswer = errors.New("wrong answer to a failed precondition")
	errPreconditionSetup  = errors.New("setup")
)

const (
	fpProject  = "projects/demo"
	fpLocation = fpProject + "/locations/us-central1"
)

// preconditionSite is a refused call of one API and the answer Google
// documents for it: 400 for a state that forbids the call, 409 for a stale
// etag, 412 for a stale Compute fingerprint.
type preconditionSite struct {
	name   string
	http   int
	status string // google.rpc status, empty for Compute
	reason string
	gap    *servetest.Gap
	call   func(ctx context.Context, opts func(suffix string) []option.ClientOption) error
}

// TestFailedPreconditionSites: every API answers a refused state change and a
// stale etag with its own documented status, not one 409 for all.
func TestFailedPreconditionSites(t *testing.T) {
	const (
		failed = "FAILED_PRECONDITION"
		camel  = "failedPrecondition"
	)

	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `status 409`}

	for _, site := range []preconditionSite{
		{"bigquery/dataset-in-use", http.StatusBadRequest, failed, "resourceInUse", gap, bigQueryDatasetInUse},
		{"bigquery/stale-dataset-etag", http.StatusConflict, "ABORTED", "aborted", gap, bigQueryStaleDataset},
		{"bigquery/stale-table-etag", http.StatusConflict, "ABORTED", "aborted", gap, bigQueryStaleTable},
		{"bigtable/last-cluster", http.StatusBadRequest, failed, camel, gap, bigtableLastCluster},
		{"compute/disk-attached-twice", http.StatusBadRequest, "", "resourceInUseByAnotherResource", gap, computeDiskAttachedTwice},
		{"compute/stale-metadata", http.StatusPreconditionFailed, "", "conditionNotMet", nil, computeStaleMetadata},
		{"container/stale-label-fingerprint", http.StatusConflict, "ABORTED", "", gap, gkeStaleLabels},
		{"datacatalog/last-template-field", http.StatusBadRequest, failed, camel, gap, dataCatalogLastField},
		{"eventarc/stale-trigger-etag", http.StatusConflict, "ABORTED", "aborted", nil, eventarcStaleTrigger},
		{"firestore/delete-protection", http.StatusBadRequest, failed, camel, gap, firestoreProtected},
		{"firestore/stale-database-etag", http.StatusBadRequest, failed, camel, gap, firestoreStaleEtag},
		{"privateca/pool-in-use", http.StatusBadRequest, failed, camel, gap, privateCAPoolInUse},
		{"vertexai/schedule-paused-twice", http.StatusBadRequest, failed, camel, gap, vertexSchedulePausedTwice},
	} {
		t.Run(site.name, func(t *testing.T) {
			servetest.Expect(t, site.gap, site.name, func() error { return site.check(t) })
		})
	}
}

func (s preconditionSite) check(t *testing.T) error {
	t.Helper()

	ts := fullServer(t)

	err := s.call(t.Context(), func(suffix string) []option.ClientOption {
		return sdkconfig.GCP(ts.URL+suffix, ts.Client(), "")
	})

	var ge *googleapi.Error
	if !errors.As(err, &ge) {
		return fmt.Errorf("%w: %w, want a googleapi.Error", errPreconditionAnswer, err)
	}

	var body struct {
		Error struct{ Status string }
	}

	if err := json.Unmarshal([]byte(ge.Body), &body); err != nil {
		return err
	}

	var reason string
	if len(ge.Errors) > 0 {
		reason = ge.Errors[0].Reason
	}

	if ge.Code != s.http || body.Error.Status != s.status || reason != s.reason {
		return fmt.Errorf("%w: status %d %q %q, want %d %q %q (%s)", errPreconditionAnswer,
			ge.Code, body.Error.Status, reason, s.http, s.status, s.reason, ge.Message)
	}

	return nil
}

type clientOptions = func(suffix string) []option.ClientOption

// setup reports a failed preparation. It does not wrap err, so a googleapi.Error
// in it never reads as the answer of the refused call.
func setup(err error) error { return fmt.Errorf("%w: %s", errPreconditionSetup, err.Error()) }

func bigQueryWithTable(ctx context.Context, opts clientOptions) (*bigquery.Service, error) {
	svc, err := bigquery.NewService(ctx, opts("/bigquery/v2/")...)
	if err != nil {
		return nil, setup(err)
	}

	ds := &bigquery.Dataset{DatasetReference: &bigquery.DatasetReference{DatasetId: "ds"}}
	if _, err := svc.Datasets.Insert("demo", ds).Context(ctx).Do(); err != nil {
		return nil, setup(err)
	}

	tbl := &bigquery.Table{TableReference: &bigquery.TableReference{ProjectId: "demo", DatasetId: "ds", TableId: "t"}}
	if _, err := svc.Tables.Insert("demo", "ds", tbl).Context(ctx).Do(); err != nil {
		return nil, setup(err)
	}

	return svc, nil
}

func bigQueryDatasetInUse(ctx context.Context, opts clientOptions) error {
	svc, err := bigQueryWithTable(ctx, opts)
	if err != nil {
		return err
	}

	return svc.Datasets.Delete("demo", "ds").Context(ctx).Do()
}

func bigQueryStaleDataset(ctx context.Context, opts clientOptions) error {
	svc, err := bigQueryWithTable(ctx, opts)
	if err != nil {
		return err
	}

	_, err = svc.Datasets.Patch("demo", "ds", &bigquery.Dataset{Etag: "stale", Description: "d"}).Context(ctx).Do()

	return err
}

func bigQueryStaleTable(ctx context.Context, opts clientOptions) error {
	svc, err := bigQueryWithTable(ctx, opts)
	if err != nil {
		return err
	}

	_, err = svc.Tables.Patch("demo", "ds", "t", &bigquery.Table{Etag: "stale", Description: "d"}).Context(ctx).Do()

	return err
}

func bigtableLastCluster(ctx context.Context, opts clientOptions) error {
	svc, err := bigtableadmin.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	req := &bigtableadmin.CreateInstanceRequest{
		Parent: fpProject, InstanceId: "inst", Instance: &bigtableadmin.Instance{DisplayName: "inst"},
		Clusters: map[string]bigtableadmin.Cluster{"c1": {Location: fpProject + "/locations/us-central1-a", ServeNodes: 1}},
	}
	if _, err := svc.Projects.Instances.Create(fpProject, req).Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = svc.Projects.Instances.Clusters.Delete(fpProject + "/instances/inst/clusters/c1").Context(ctx).Do()

	return err
}

func computeDiskAttachedTwice(ctx context.Context, opts clientOptions) error {
	const zone = "us-central1-a"

	svc, err := compute.NewService(ctx, opts("/compute/v1/")...)
	if err != nil {
		return setup(err)
	}

	if _, err := svc.Disks.Insert("demo", zone, &compute.Disk{Name: "data", SizeGb: 10}).Context(ctx).Do(); err != nil {
		return setup(err)
	}

	for _, name := range []string{"vm1", "vm2"} {
		vm := &compute.Instance{
			Name: name, MachineType: "zones/" + zone + "/machineTypes/e2-micro",
			NetworkInterfaces: []*compute.NetworkInterface{{Network: "global/networks/default"}},
		}
		if _, err := svc.Instances.Insert("demo", zone, vm).Context(ctx).Do(); err != nil {
			return setup(err)
		}
	}

	disk := &compute.AttachedDisk{Source: fpProject + "/zones/" + zone + "/disks/data"}
	if _, err := svc.Instances.AttachDisk("demo", zone, "vm1", disk).Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = svc.Instances.AttachDisk("demo", zone, "vm2", disk).Context(ctx).Do()

	return err
}

func computeStaleMetadata(ctx context.Context, opts clientOptions) error {
	svc, err := compute.NewService(ctx, opts("/compute/v1/")...)
	if err != nil {
		return setup(err)
	}

	_, err = svc.Projects.SetCommonInstanceMetadata("demo", &compute.Metadata{Fingerprint: "c3RhbGU="}).Context(ctx).Do()

	return err
}

func gkeStaleLabels(ctx context.Context, opts clientOptions) error {
	svc, err := container.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	create := &container.CreateClusterRequest{Cluster: &container.Cluster{Name: "c1", InitialNodeCount: 1}}
	if _, err := svc.Projects.Locations.Clusters.Create(fpLocation, create).Context(ctx).Do(); err != nil {
		return setup(err)
	}

	labels := &container.SetLabelsRequest{LabelFingerprint: "stale", ResourceLabels: map[string]string{"a": "b"}}
	_, err = svc.Projects.Locations.Clusters.SetResourceLabels(fpLocation+"/clusters/c1", labels).Context(ctx).Do()

	return err
}

func dataCatalogLastField(ctx context.Context, opts clientOptions) error {
	svc, err := datacatalog.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	tpl := &datacatalog.GoogleCloudDatacatalogV1TagTemplate{
		Fields: map[string]datacatalog.GoogleCloudDatacatalogV1TagTemplateField{
			"only": {Type: &datacatalog.GoogleCloudDatacatalogV1FieldType{PrimitiveType: "STRING"}},
		},
	}
	if _, err := svc.Projects.Locations.TagTemplates.Create(fpLocation, tpl).TagTemplateId("tpl").Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = svc.Projects.Locations.TagTemplates.Fields.Delete(fpLocation + "/tagTemplates/tpl/fields/only").Force(true).Context(ctx).Do()

	return err
}

func eventarcStaleTrigger(ctx context.Context, opts clientOptions) error {
	svc, err := eventarc.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	trigger := &eventarc.Trigger{
		EventFilters: []*eventarc.EventFilter{{Attribute: "type", Value: "google.cloud.pubsub.topic.v1.messagePublished"}},
		Destination:  &eventarc.Destination{CloudRun: &eventarc.CloudRun{Service: "svc", Region: "us-central1"}},
	}
	if _, err := svc.Projects.Locations.Triggers.Create(fpLocation, trigger).TriggerId("tr").Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = svc.Projects.Locations.Triggers.Delete(fpLocation + "/triggers/tr").Etag("stale").Context(ctx).Do()

	return err
}

func firestoreDatabase(ctx context.Context, opts clientOptions, protection string) (*firestore.Service, error) {
	svc, err := firestore.NewService(ctx, opts("")...)
	if err != nil {
		return nil, setup(err)
	}

	db := &firestore.GoogleFirestoreAdminV1Database{
		LocationId: "us-central1", Type: "FIRESTORE_NATIVE", DeleteProtectionState: protection,
	}
	if _, err := svc.Projects.Databases.Create(fpProject, db).DatabaseId("other-db").Context(ctx).Do(); err != nil {
		return nil, setup(err)
	}

	return svc, nil
}

func firestoreProtected(ctx context.Context, opts clientOptions) error {
	svc, err := firestoreDatabase(ctx, opts, "DELETE_PROTECTION_ENABLED")
	if err != nil {
		return err
	}

	_, err = svc.Projects.Databases.Delete(fpProject + "/databases/other-db").Context(ctx).Do()

	return err
}

func firestoreStaleEtag(ctx context.Context, opts clientOptions) error {
	svc, err := firestoreDatabase(ctx, opts, "DELETE_PROTECTION_DISABLED")
	if err != nil {
		return err
	}

	_, err = svc.Projects.Databases.Delete(fpProject + "/databases/other-db").Etag("stale").Context(ctx).Do()

	return err
}

func privateCAPoolInUse(ctx context.Context, opts clientOptions) error {
	svc, err := privateca.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	pools := svc.Projects.Locations.CaPools
	if _, err := pools.Create(fpLocation, &privateca.CaPool{Tier: "ENTERPRISE"}).CaPoolId("pool").Context(ctx).Do(); err != nil {
		return setup(err)
	}

	ca := &privateca.CertificateAuthority{
		Type: "SELF_SIGNED", Lifetime: "86400s", KeySpec: &privateca.KeyVersionSpec{Algorithm: "RSA_PKCS1_4096_SHA256"},
		Config: &privateca.CertificateConfig{
			SubjectConfig: &privateca.SubjectConfig{Subject: &privateca.Subject{CommonName: "ca", Organization: "org"}},
			X509Config:    &privateca.X509Parameters{CaOptions: &privateca.CaOptions{IsCa: true}},
		},
	}

	create := pools.CertificateAuthorities.Create(fpLocation+"/caPools/pool", ca).CertificateAuthorityId("ca")
	if _, err := create.Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = pools.Delete(fpLocation + "/caPools/pool").Context(ctx).Do()

	return err
}

func vertexSchedulePausedTwice(ctx context.Context, opts clientOptions) error {
	svc, err := aiplatform.NewService(ctx, opts("")...)
	if err != nil {
		return setup(err)
	}

	schedules := svc.Projects.Locations.Schedules

	s, err := schedules.Create(fpLocation, &aiplatform.GoogleCloudAiplatformV1Schedule{
		DisplayName: "s", Cron: "0 * * * *", MaxConcurrentRunCount: 1,
	}).Context(ctx).Do()
	if err != nil {
		return setup(err)
	}

	pause := &aiplatform.GoogleCloudAiplatformV1PauseScheduleRequest{}
	if _, err := schedules.Pause(s.Name, pause).Context(ctx).Do(); err != nil {
		return setup(err)
	}

	_, err = schedules.Pause(s.Name, pause).Context(ctx).Do()

	return err
}
