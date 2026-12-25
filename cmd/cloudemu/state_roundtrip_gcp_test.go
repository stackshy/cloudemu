//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"

	btadminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	gcpfirestore "cloud.google.com/go/firestore"
	fsadmin "cloud.google.com/go/firestore/apiv1/admin"
	"cloud.google.com/go/firestore/apiv1/admin/adminpb"
	"cloud.google.com/go/longrunning/autogen/longrunningpb"
	"cloud.google.com/go/storage"
	crm "google.golang.org/api/cloudresourcemanager/v3"
	"google.golang.org/api/compute/v1"
	"google.golang.org/api/container/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/pubsub/v1"
	spanner "google.golang.org/api/spanner/v1"
	"google.golang.org/api/sqladmin/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/stackshy/cloudemu/v2/internal/ipalloc"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// gcpRows are the GCP and gRPC state round-trip rows (plan 6.1). They use
// serve's --project-id (the default cloudemu-local, or the one a row passes)
// and make sure it exists with sdkconfig.EnsureGCPProject first. S76
// (gcp/operation/firestore-admin) is not here: the createDatabase operation
// is 404 after every round trip today, so it lands with WS2-47t.
func gcpRows() []servetest.Case {
	return []servetest.Case{
		{Name: "gcp/gcs/bucket+object", Create: gcsCreate, Read: gcsRead, Check: gcsCheck},
		{Name: "gcp/pubsub/topic+subscription", Create: pubsubCreate, Read: pubsubRead},
		{Name: "gcp/firestore/database+document", Create: firestoreCreate, Read: firestoreRead},
		{Name: "gcp/sql/instance", Create: sqlCreate, Read: sqlRead},
		{Name: "gcp/compute/network", Create: networkCreate, Read: networkRead},
		{Name: "gcp/operation/gke", Create: gkeOpCreate, Read: gkeOpRead},
		{Name: "gcp/operation/resourcemanager", Create: crmOpCreate, Read: crmOpRead},
		{Name: "gcp/operation/spanner", Create: spannerOpCreate, Read: spannerOpRead},
		{
			Name: "gcp/bigtable/table-grpc", Clouds: []servetest.Cloud{servetest.GCPGRPC},
			Create: bigtableTableCreate, Read: bigtableTableRead,
		},
		{
			Name: "gcp/operation/bigtable-grpc", Clouds: []servetest.Cloud{servetest.GCPGRPC},
			Create: bigtableOpCreate, Read: bigtableOpRead,
		},
		{
			// Its own project, so its own instance: Check resets the server.
			Name: "gcp/compute/ip-after-reset", Flags: []string{"--project-id", s108Project},
			Create: ipCreate, Read: ipRead, Check: ipCheck,
		},
		{Name: "gcp/compute/ip-not-reused-after-restore", Create: ipRestoreCreate, Read: ipRestoreRead, Check: ipRestoreCheck},
	}
}

const (
	gcpProject = "cloudemu-local"
	gcpRegion  = "us-central1"
	gcpZone    = "us-central1-a"
)

// gcpOpts points a REST client at the GCP listener plus the API's path
// prefix.
func gcpOpts(inst *servetest.Instance, suffix string) []option.ClientOption {
	return sdkconfig.GCP(inst.URL[servetest.GCP]+suffix, inst.HTTPClient(), "")
}

func gcpEnsureProject(ctx context.Context, inst *servetest.Instance, project string) error {
	return sdkconfig.EnsureGCPProject(ctx, gcpOpts(inst, "/"), project)
}

// observeProto adds every leaf of a proto message to obs under prefix.
func observeProto(obs servetest.Observed, prefix string, m proto.Message) error {
	b, err := protojson.Marshal(m)
	if err != nil {
		return err
	}

	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}

	return observe(obs, prefix, v)
}

const (
	s60Bucket = "rt-gcs-bucket"
	s60Object = "kept/object.txt"
	s60Body   = "gcs body kept across the round trip"
)

func gcsClient(ctx context.Context, inst *servetest.Instance) (*storage.Client, error) {
	return storage.NewClient(ctx, gcpOpts(inst, "/storage/v1/")...)
}

func gcsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	b := c.Bucket(s60Bucket)
	if err := b.Create(ctx, gcpProject, &storage.BucketAttrs{Location: "US", Labels: map[string]string{"env": "prod"}}); err != nil {
		return nil, err
	}

	w := b.Object(s60Object).NewWriter(ctx)
	w.ContentType = "text/plain"
	w.Metadata = map[string]string{"owner": "rt"}

	if _, err := io.WriteString(w, s60Body); err != nil {
		return nil, err
	}

	if err := w.Close(); err != nil {
		return nil, err
	}

	return servetest.Ref{"bucket": s60Bucket, "object": s60Object}, nil
}

func gcsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	ba, err := c.Bucket(r["bucket"]).Attrs(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	oa, err := c.Bucket(r["bucket"]).Object(r["object"]).Attrs(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"bucket.created": fmtTime(&ba.Created), "bucket.location": ba.Location, "bucket.storageClass": ba.StorageClass,
		"bucket.metageneration": fmt.Sprint(ba.MetaGeneration), "bucket.projectNumber": fmt.Sprint(ba.ProjectNumber),
		"object.generation": fmt.Sprint(oa.Generation), "object.metageneration": fmt.Sprint(oa.Metageneration),
		"object.size": fmt.Sprint(oa.Size), "object.md5": fmt.Sprintf("%x", oa.MD5), "object.crc32c": fmt.Sprint(oa.CRC32C),
		"object.created": fmtTime(&oa.Created), "object.updated": fmtTime(&oa.Updated), "object.contentType": oa.ContentType,
		"object.etag": oa.Etag,
	}

	for k, v := range ba.Labels {
		obs["bucket.label."+k] = v
	}

	for k, v := range oa.Metadata {
		obs["object.meta."+k] = v
	}

	return obs, nil
}

func gcsCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := gcsClient(ctx, e.Inst)
	if err != nil {
		return err
	}

	defer c.Close()

	rd, err := c.Bucket(r["bucket"]).Object(r["object"]).NewReader(ctx)
	if err != nil {
		return err
	}

	defer rd.Close()

	b, err := io.ReadAll(rd)
	if err != nil {
		return err
	}

	if string(b) != s60Body {
		return fmt.Errorf("%w: object body %q, want %q", errMismatch, b, s60Body)
	}

	return nil
}

const (
	s61Topic = "projects/" + gcpProject + "/topics/rt-topic"
	s61Sub   = "projects/" + gcpProject + "/subscriptions/rt-subscription"
)

func pubsubCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := pubsub.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Topics.Create(s61Topic, &pubsub.Topic{Labels: map[string]string{"env": "prod"}}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Projects.Subscriptions.Create(s61Sub, &pubsub.Subscription{
		Topic: s61Topic, AckDeadlineSeconds: 45, Labels: map[string]string{"team": "events"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"topic": s61Topic, "subscription": s61Sub}, nil
}

func pubsubRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := pubsub.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	t, err := svc.Projects.Topics.Get(r["topic"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	s, err := svc.Projects.Subscriptions.Get(r["subscription"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "topic", t); err != nil {
		return nil, err
	}

	return obs, observe(obs, "subscription", s)
}

const (
	s62Database   = "projects/" + gcpProject + "/databases/rt-firestore"
	s62Collection = "rt-cities"
	s62Doc        = "sf"
)

func firestoreAdmin(ctx context.Context, inst *servetest.Instance) (*fsadmin.FirestoreAdminClient, error) {
	return fsadmin.NewFirestoreAdminRESTClient(ctx, gcpOpts(inst, "")...)
}

func firestoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	op, err := ac.CreateDatabase(ctx, &adminpb.CreateDatabaseRequest{
		Parent: "projects/" + gcpProject, DatabaseId: "rt-firestore",
		Database: &adminpb.Database{Type: adminpb.Database_FIRESTORE_NATIVE, LocationId: gcpRegion},
	})
	if err != nil {
		return nil, err
	}

	if _, err := op.Wait(ctx); err != nil {
		return nil, err
	}

	dc, err := gcpfirestore.NewRESTClient(ctx, gcpProject, gcpOpts(e.Inst, "")...)
	if err != nil {
		return nil, err
	}

	defer dc.Close()

	if _, err := dc.Collection(s62Collection).Doc(s62Doc).Set(ctx, map[string]any{
		"name": "San Francisco", "population": 815201, "tags": []any{"coastal", "hilly"},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"database": s62Database}, nil
}

func firestoreRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ac, err := firestoreAdmin(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	defer ac.Close()

	db, err := ac.GetDatabase(ctx, &adminpb.GetDatabaseRequest{Name: r["database"]})
	if err != nil {
		return nil, notFound(err)
	}

	dc, err := gcpfirestore.NewRESTClient(ctx, gcpProject, gcpOpts(e.Inst, "")...)
	if err != nil {
		return nil, err
	}

	defer dc.Close()

	snap, err := dc.Collection(s62Collection).Doc(s62Doc).Get(ctx)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"document.created": fmtTime(&snap.CreateTime), "document.updated": fmtTime(&snap.UpdateTime),
	}

	if err := observe(obs, "document.data", snap.Data()); err != nil {
		return nil, err
	}

	return obs, observeProto(obs, "database", db)
}

const s63Instance = "rt-sql"

func sqlCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Instances.Insert(gcpProject, &sqladmin.DatabaseInstance{
		Name: s63Instance, DatabaseVersion: "POSTGRES_15", Region: gcpRegion,
		Settings: &sqladmin.Settings{Tier: "db-f1-micro", UserLabels: map[string]string{"env": "prod"}},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": s63Instance}, nil
}

func sqlRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := sqladmin.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	got, err := svc.Instances.Get(gcpProject, r["instance"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "instance", got)
}

const (
	s64Network = "rt-network"
	s64Subnet  = "rt-subnet"
)

func networkCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Networks.Insert(gcpProject, &compute.Network{
		Name: s64Network, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
		RoutingConfig: &compute.NetworkRoutingConfig{RoutingMode: "REGIONAL"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Subnetworks.Insert(gcpProject, gcpRegion, &compute.Subnetwork{
		Name: s64Subnet, Network: "projects/" + gcpProject + "/global/networks/" + s64Network, IpCidrRange: "10.64.0.0/24",
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	return servetest.Ref{"network": s64Network, "subnet": s64Subnet}, nil
}

func networkRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	n, err := svc.Networks.Get(gcpProject, r["network"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	s, err := svc.Subnetworks.Get(gcpProject, gcpRegion, r["subnet"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "network", n); err != nil {
		return nil, err
	}

	return obs, observe(obs, "subnet", s)
}

const s75Parent = "projects/" + gcpProject + "/locations/" + gcpRegion

func gkeOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := container.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Clusters.Create(s75Parent, &container.CreateClusterRequest{
		Cluster: &container.Cluster{Name: "rt-gke", InitialNodeCount: 1},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": s75Parent + "/operations/" + op.Name}, nil
}

func gkeOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := container.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Locations.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

const s79Project = "rt-crm-project"

func crmOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Create(&crm.Project{ProjectId: s79Project, DisplayName: "rt crm project"}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	if !strings.HasPrefix(op.Name, "operations/") {
		return nil, fmt.Errorf("%w: projects.create operation %q, want operations/...", errMismatch, op.Name)
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func crmOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := crm.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

func spannerOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := spanner.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Instances.Create("projects/"+gcpProject, &spanner.CreateInstanceRequest{
		InstanceId: "rt-spanner",
		Instance: &spanner.Instance{
			Config: "projects/" + gcpProject + "/instanceConfigs/regional-" + gcpRegion, DisplayName: "rt spanner", NodeCount: 1,
		},
	}).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.Name}, nil
}

func spannerOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	svc, err := spanner.NewService(ctx, gcpOpts(e.Inst, "/")...)
	if err != nil {
		return nil, err
	}

	op, err := svc.Projects.Instances.Operations.Get(r["operation"]).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "operation", op)
}

const (
	bigtableParent   = "projects/" + gcpProject
	s100Instance     = "rt-bt-tables"
	s100Table        = "rt-table"
	s127Instance     = "rt-bt-op"
	bigtableLocation = bigtableParent + "/locations/" + gcpZone
)

// bigtableConn dials the plaintext gRPC listener. Callers close it.
func bigtableConn(inst *servetest.Instance) (*grpc.ClientConn, error) {
	return grpc.NewClient(inst.URL[servetest.GCPGRPC], grpc.WithTransportCredentials(insecure.NewCredentials()))
}

func bigtableInstance(ctx context.Context, conn *grpc.ClientConn, id string) (*longrunningpb.Operation, error) {
	return btadminpb.NewBigtableInstanceAdminClient(conn).CreateInstance(ctx, &btadminpb.CreateInstanceRequest{
		Parent: bigtableParent, InstanceId: id,
		Instance: &btadminpb.Instance{DisplayName: "rt " + id, Type: btadminpb.Instance_PRODUCTION, Labels: map[string]string{"env": "prod"}},
		Clusters: map[string]*btadminpb.Cluster{
			id + "-c1": {Location: bigtableLocation, ServeNodes: 1, DefaultStorageType: btadminpb.StorageType_SSD},
		},
	})
}

func bigtableTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	if _, err := bigtableInstance(ctx, conn, s100Instance); err != nil {
		return nil, err
	}

	inst := bigtableParent + "/instances/" + s100Instance

	if _, err := btadminpb.NewBigtableTableAdminClient(conn).CreateTable(ctx, &btadminpb.CreateTableRequest{
		Parent: inst, TableId: s100Table,
		Table: &btadminpb.Table{ColumnFamilies: map[string]*btadminpb.ColumnFamily{
			"cf1": {GcRule: &btadminpb.GcRule{Rule: &btadminpb.GcRule_MaxNumVersions{MaxNumVersions: 3}}},
		}},
	}); err != nil {
		return nil, err
	}

	return servetest.Ref{"instance": inst, "table": inst + "/tables/" + s100Table}, nil
}

func bigtableTableRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	inst, err := btadminpb.NewBigtableInstanceAdminClient(conn).GetInstance(ctx, &btadminpb.GetInstanceRequest{Name: r["instance"]})
	if err != nil {
		return nil, notFound(err)
	}

	tbl, err := btadminpb.NewBigtableTableAdminClient(conn).GetTable(ctx, &btadminpb.GetTableRequest{
		Name: r["table"], View: btadminpb.Table_FULL,
	})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observeProto(obs, "instance", inst); err != nil {
		return nil, err
	}

	return obs, observeProto(obs, "table", tbl)
}

func bigtableOpCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	op, err := bigtableInstance(ctx, conn, s127Instance)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"operation": op.GetName()}, nil
}

// bigtableOpRead reads the CreateInstance operation through
// google.longrunning.Operations: done, with the instance as its response.
func bigtableOpRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	conn, err := bigtableConn(e.Inst)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	op, err := longrunningpb.NewOperationsClient(conn).GetOperation(ctx, &longrunningpb.GetOperationRequest{Name: r["operation"]})
	if err != nil {
		return nil, notFound(err)
	}

	var inst btadminpb.Instance
	if err := op.GetResponse().UnmarshalTo(&inst); err != nil {
		return nil, fmt.Errorf("%w: operation %s carries no instance: %w", errMismatch, op.GetName(), err)
	}

	obs := servetest.Observed{"operation.name": op.GetName(), "operation.done": fmt.Sprint(op.GetDone())}

	return obs, observeProto(obs, "instance", &inst)
}

const (
	s108Project = "rt-ip-project"
	s108Subnet  = "rt-ip-subnet"
	s108VM      = "rt-ip-vm"
)

// ipCreate makes a network, a subnet and an instance in project
// rt-ip-project and keeps the instance's first internal IP.
func ipCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, s108Project); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if err := ipResources(ctx, svc); err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(s108Project, gcpZone, s108VM).Context(ctx).Do()
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"ip": vm.NetworkInterfaces[0].NetworkIP}, nil
}

func ipResources(ctx context.Context, svc *compute.Service) error {
	if _, err := svc.Networks.Insert(s108Project, &compute.Network{
		Name: "rt-ip-network", AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		return err
	}

	if _, err := svc.Subnetworks.Insert(s108Project, gcpRegion, &compute.Subnetwork{
		Name: s108Subnet, Network: "projects/" + s108Project + "/global/networks/rt-ip-network", IpCidrRange: "10.108.0.0/24",
	}).Context(ctx).Do(); err != nil {
		return err
	}

	_, err := svc.Instances.Insert(s108Project, gcpZone, &compute.Instance{
		Name: s108VM, MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		NetworkInterfaces: []*compute.NetworkInterface{{Subnetwork: "projects/" + s108Project + "/regions/" + gcpRegion + "/subnetworks/" + s108Subnet}},
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true,
			InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
		}},
	}).Context(ctx).Do()

	return err
}

func ipRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(s108Project, gcpZone, s108VM).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	return servetest.Observed{
		"vm.id": fmt.Sprint(vm.Id), "vm.ip": vm.NetworkInterfaces[0].NetworkIP, "vm.created": vm.CreationTimestamp, "vm.status": vm.Status,
	}, nil
}

// ipCheck resets the server and builds the same network, subnet and
// instance again: the instance gets the same first IP, because a reset
// starts the address allocator over (A11).
func ipCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	if err := e.Inst.Admin().Reset(ctx); err != nil {
		return err
	}

	again, err := ipCreate(ctx, e)
	if err != nil {
		return err
	}

	if again["ip"] != r["ip"] {
		return fmt.Errorf("%w: first IP after a reset %s, want %s", errMismatch, again["ip"], r["ip"])
	}

	return nil
}

const (
	c10Network = "rt-ipr-network"
	c10Subnet  = "rt-ipr-subnet"
	c10CIDR    = "10.109.0.0/24"
	c10First   = "rt-ipr-vm-1"
	c10Second  = "rt-ipr-vm-2"
	c10Address = "rt-ipr-first-ip"
)

func c10SubnetLink() string {
	return "projects/" + gcpProject + "/regions/" + gcpRegion + "/subnetworks/" + c10Subnet
}

// c10Instance inserts an e2-micro instance in the row's subnet and returns
// its internal IP.
func c10Instance(ctx context.Context, svc *compute.Service, name string) (string, error) {
	if _, err := svc.Instances.Insert(gcpProject, gcpZone, &compute.Instance{
		Name: name, MachineType: "zones/" + gcpZone + "/machineTypes/e2-micro",
		NetworkInterfaces: []*compute.NetworkInterface{{Subnetwork: c10SubnetLink()}},
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true,
			InitializeParams: &compute.AttachedDiskInitializeParams{SourceImage: "projects/debian-cloud/global/images/family/debian-12"},
		}},
	}).Context(ctx).Do(); err != nil {
		return "", err
	}

	vm, err := svc.Instances.Get(gcpProject, gcpZone, name).Context(ctx).Do()
	if err != nil {
		return "", err
	}

	return vm.NetworkInterfaces[0].NetworkIP, nil
}

// ipRestoreCreate makes a network, a subnet and one instance, which takes
// the subnet's first host IP.
func ipRestoreCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := gcpEnsureProject(ctx, e.Inst, gcpProject); err != nil {
		return nil, err
	}

	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	if _, err := svc.Networks.Insert(gcpProject, &compute.Network{
		Name: c10Network, AutoCreateSubnetworks: false, ForceSendFields: []string{"AutoCreateSubnetworks"},
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	if _, err := svc.Subnetworks.Insert(gcpProject, gcpRegion, &compute.Subnetwork{
		Name: c10Subnet, Network: "projects/" + gcpProject + "/global/networks/" + c10Network, IpCidrRange: c10CIDR,
	}).Context(ctx).Do(); err != nil {
		return nil, err
	}

	ip, err := c10Instance(ctx, svc, c10First)
	if err != nil {
		return nil, err
	}

	if want := ipalloc.FirstFree(c10CIDR, nil); ip != want {
		return nil, fmt.Errorf("%w: first instance got %s, want the first host IP %s", errMismatch, ip, want)
	}

	return servetest.Ref{"ip": ip}, nil
}

func ipRestoreRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return nil, err
	}

	vm, err := svc.Instances.Get(gcpProject, gcpZone, c10First).Context(ctx).Do()
	if err != nil {
		return nil, notFound(err)
	}

	return servetest.Observed{"vm.id": fmt.Sprint(vm.Id), "vm.ip": vm.NetworkInterfaces[0].NetworkIP}, nil
}

// ipRestoreCheck runs after the round trip: a second instance in the subnet
// gets the next IP, not the first one again, and an address asking for the
// first IP is refused because the restored instance holds it.
func ipRestoreCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	svc, err := compute.NewService(ctx, gcpOpts(e.Inst, "/compute/v1/")...)
	if err != nil {
		return err
	}

	ip, err := c10Instance(ctx, svc, c10Second)
	if err != nil {
		return err
	}

	next, err := netip.ParseAddr(r["ip"])
	if err != nil {
		return err
	}

	if ip != next.Next().String() {
		return fmt.Errorf("%w: second instance after the round trip got %s, want %s", errMismatch, ip, next.Next())
	}

	_, err = svc.Addresses.Insert(gcpProject, gcpRegion, &compute.Address{
		Name: c10Address, AddressType: "INTERNAL", Subnetwork: c10SubnetLink(), Address: r["ip"],
	}).Context(ctx).Do()

	var gerr *googleapi.Error
	if !errors.As(err, &gerr) || gerr.Code != http.StatusBadRequest || !strings.Contains(gerr.Message, "already being used") {
		return fmt.Errorf("%w: address for the restored instance's IP %s: %v, want 400 already being used", errMismatch, r["ip"], err)
	}

	return nil
}
