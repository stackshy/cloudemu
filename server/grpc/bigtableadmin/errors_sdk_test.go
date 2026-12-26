package bigtableadmin_test

import (
	"errors"
	"fmt"
	"net"
	"testing"

	adminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	cgrpc "github.com/stackshy/cloudemu/v2/server/grpc"
	"github.com/stackshy/cloudemu/v2/server/grpc/bigtableadmin"
	btdriver "github.com/stackshy/cloudemu/v2/services/bigtable/driver"
)

var errInjectedShape = errors.New("wrong answer to an injected error")

// TestErrorsInjected: each error code a provider call returns reaches the SDK
// as the status code of
// https://grpc.io/docs/guides/status-codes/.
func TestErrorsInjected(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `code Internal`}

	for _, tt := range []struct {
		code cerrors.Code
		want codes.Code
		gap  *servetest.Gap
	}{
		{cerrors.Unauthenticated, codes.Unauthenticated, gap},
		{cerrors.Aborted, codes.Aborted, gap},
		{cerrors.Throttled, codes.ResourceExhausted, nil},
		{cerrors.PermissionDenied, codes.PermissionDenied, nil},
		{cerrors.Unavailable, codes.Unavailable, nil},
		{cerrors.NotFound, codes.NotFound, nil},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			servetest.Expect(t, tt.gap, tt.code.String(), func() error {
				return injectedTableInfo(t, tt.code, tt.want)
			})
		})
	}
}

// injectedTableInfo reads a table while every Bigtable admin call fails with
// code, and compares what the SDK parsed.
func injectedTableInfo(t *testing.T, code cerrors.Code, want codes.Code) error {
	t.Helper()

	inj := inject.NewInjector()
	inj.Set(inject.Rule{Native: "bigtable"}, cerrors.New(code, "injected fault"), inject.Always{})

	cloud := cloudemu.NewGCP(config.WithInterceptors(inj))
	srv := cgrpc.New()
	bigtableadmin.Register(srv, func() btdriver.Admin { return cloud.Bigtable })

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}

	go func() { _ = srv.Serve(lis) }()

	t.Cleanup(func() { _ = srv.Shutdown(t.Context()) })

	// The generated client, because the handwritten one retries Unavailable.
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}

	t.Cleanup(func() { _ = conn.Close() })

	_, err = adminpb.NewBigtableTableAdminClient(conn).GetTable(t.Context(),
		&adminpb.GetTableRequest{Name: "projects/p1/instances/i1/tables/t1"})

	if s := status.Convert(err); s.Code() != want || s.Message() != "injected fault" {
		return fmt.Errorf("%w: code %s %q, want %s", errInjectedShape, s.Code(), s.Message(), want)
	}

	return nil
}
