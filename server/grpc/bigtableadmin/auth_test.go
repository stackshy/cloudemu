package bigtableadmin_test

import (
	"errors"
	"fmt"
	"net"
	"testing"

	"cloud.google.com/go/bigtable"
	adminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/server"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
	cgrpc "github.com/stackshy/cloudemu/v2/server/grpc"
	"github.com/stackshy/cloudemu/v2/server/grpc/bigtableadmin"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

const testAdminToken = "admin-token"

var errStatus = errors.New("wrong status")

// startGated serves the gRPC services of a new GCP provider behind the gates
// of its server, as serve does, and returns the address and the audit log.
func startGated(t *testing.T, opts ...config.Option) (string, logdriver.GCPLogging) {
	t.Helper()

	cloud := cloudemu.NewGCP(append(opts, config.WithProjectID("p1"))...)
	d := gcpserver.DriversFrom(cloud)
	d.AdminToken = testAdminToken
	rest := gcpserver.New(d)

	gates := cgrpc.NewPipeline(func() *server.Server { return rest })
	srv := cgrpc.New(grpc.ChainUnaryInterceptor(gates.Unary), grpc.ChainStreamInterceptor(gates.Stream))
	bigtableadmin.Register(srv, func() btdriver.Admin { return cloud.Bigtable })

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })

	return lis.Addr().String(), cloud.CloudLogging
}

// createInstance creates a Bigtable instance in project with the SDK.
func createInstance(t *testing.T, addr, project, token, id string) error {
	t.Helper()

	c, err := bigtable.NewInstanceAdminClient(t.Context(), project, sdkconfig.GCPGRPC(addr, token)...)
	if err != nil {
		return err
	}
	defer c.Close()

	return c.CreateInstance(t.Context(), &bigtable.InstanceConf{
		InstanceId: id, DisplayName: id, ClusterId: id + "-c1", Zone: "us-central1-b", NumNodes: 1,
		StorageType: bigtable.SSD, InstanceType: bigtable.PRODUCTION,
	})
}

func wantCode(op string, err error, want codes.Code) error {
	if got := status.Code(err); got != want {
		return fmt.Errorf("%w: %s: %v, want %v", errStatus, op, err, want)
	}

	return nil
}

// TestPerRPCTokenRequired: under --enforce-auth every call needs a token the
// emulator takes, and the health service stays open.
func TestPerRPCTokenRequired(t *testing.T) {
	addr, _ := startGated(t, config.WithEnforceAuth())

	for _, tt := range []struct {
		name, token string
		want        codes.Code
	}{
		{"none", "", codes.Unauthenticated},
		{"random", "random", codes.Unauthenticated},
		{"admin", testAdminToken, codes.OK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := wantCode("CreateInstance", createInstance(t, addr, "p1", tt.token, "auth-inst"), tt.want); err != nil {
				t.Error(err)
			}
		})
	}

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	if _, err := healthpb.NewHealthClient(conn).Check(t.Context(), &healthpb.HealthCheckRequest{}); err != nil {
		t.Errorf("health check without a token: %v", err)
	}

	_, err = adminpb.NewBigtableInstanceAdminClient(conn).GetInstance(t.Context(),
		&adminpb.GetInstanceRequest{Name: "projects/p1/instances/auth-inst"})
	if err := wantCode("GetInstance without a token", err, codes.Unauthenticated); err != nil {
		t.Error(err)
	}
}

// TestProjectChecked: a call in a project that does not exist is refused by
// the same stage as over REST.
func TestProjectChecked(t *testing.T) {
	addr, _ := startGated(t)

	if err := wantCode("CreateInstance", createInstance(t, addr, "missing", "", "inst"), codes.PermissionDenied); err != nil {
		t.Error(err)
	}
}

// TestAdminWritesAudited: a write lands in Cloud Audit Logs with the method
// name of the gRPC API, a failed one with its status, and a read does not.
func TestAdminWritesAudited(t *testing.T) {
	addr, logs := startGated(t)

	if err := createInstance(t, addr, "p1", "", "inst"); err != nil {
		t.Fatal(err)
	}

	if err := wantCode("CreateInstance again", createInstance(t, addr, "p1", "", "inst"), codes.AlreadyExists); err != nil {
		t.Fatal(err)
	}

	c, err := bigtable.NewInstanceAdminClient(t.Context(), "p1", sdkconfig.GCPGRPC(addr, "")...)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	if _, err := c.InstanceInfo(t.Context(), "inst"); err != nil {
		t.Fatal(err)
	}

	entries, _, err := logs.ListEntries(t.Context(), &logdriver.ListEntriesRequest{ResourceNames: []string{"projects/p1"}})
	if err != nil {
		t.Fatal(err)
	}

	var got []string

	for i := range entries {
		e := &entries[i]
		got = append(got, fmt.Sprintf("%s %v %v %v",
			e.Severity, e.ProtoPayload["methodName"], e.ProtoPayload["serviceName"], e.ProtoPayload["resourceName"]))
	}

	const call = " google.bigtable.admin.v2.BigtableInstanceAdmin.CreateInstance bigtableadmin.googleapis.com projects/p1"

	if want := []string{"NOTICE" + call, "ERROR" + call}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("audit log = %q, want %q", got, want)
	}
}
