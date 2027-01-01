package grpc

import (
	"context"
	"net/http"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	adminpb "cloud.google.com/go/bigtable/admin/apiv2/adminpb"

	"github.com/stackshy/cloudemu/v2/server"
)

// TestGRPCResultFromStatus: the audit record of a gRPC call has the HTTP status
// and the canonical name its REST twin answers with.
func TestGRPCResultFromStatus(t *testing.T) {
	for _, tt := range []struct {
		code   codes.Code
		status int
		name   string
	}{
		{codes.OK, http.StatusOK, ""},
		{codes.InvalidArgument, http.StatusBadRequest, "INVALID_ARGUMENT"},
		{codes.NotFound, http.StatusNotFound, "NOT_FOUND"},
		{codes.AlreadyExists, http.StatusConflict, "ALREADY_EXISTS"},
		{codes.PermissionDenied, http.StatusForbidden, "PERMISSION_DENIED"},
		{codes.Unauthenticated, http.StatusUnauthorized, "UNAUTHENTICATED"},
		{codes.ResourceExhausted, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED"},
		{codes.FailedPrecondition, http.StatusBadRequest, "FAILED_PRECONDITION"},
		{codes.Aborted, http.StatusConflict, "ABORTED"},
		{codes.Unimplemented, http.StatusNotImplemented, "UNIMPLEMENTED"},
		{codes.Unavailable, http.StatusServiceUnavailable, "UNAVAILABLE"},
		{codes.Internal, http.StatusInternalServerError, "INTERNAL"},
		{codes.DataLoss, http.StatusInternalServerError, "INTERNAL"},
	} {
		t.Run(tt.code.String(), func(t *testing.T) {
			got := resultOf(status.Error(tt.code, "why"), server.StageHandler)
			if got.Status != tt.status || got.ErrorCode != tt.name || got.Stage != server.StageHandler {
				t.Errorf("result = %+v, want status %d and name %q", got, tt.status, tt.name)
			}
		})
	}
}

// TestResourceOf: the resource of a call is the name or the parent of its
// message, or the name inside the resource an update carries.
func TestResourceOf(t *testing.T) {
	const table = "projects/p1/instances/i/tables/t"

	for _, tt := range []struct {
		name string
		req  any
		want string
	}{
		{"name", &adminpb.GetTableRequest{Name: table}, table},
		{"parent", &adminpb.CreateTableRequest{Parent: "projects/p1/instances/i", TableId: "t"}, "projects/p1/instances/i"},
		{"embedded", &adminpb.UpdateTableRequest{Table: &adminpb.Table{Name: table}}, table},
		{"empty", &adminpb.UpdateTableRequest{}, ""},
		{"no message", "text", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := resourceOf(tt.req); got != tt.want {
				t.Errorf("resource = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestPipelineWithoutServer: a call finds no server only while GCP is not
// served, and is told so.
func TestPipelineWithoutServer(t *testing.T) {
	p := NewPipeline(func() *server.Server { return nil })
	info := &grpc.UnaryServerInfo{FullMethod: "/x.y.Z/Do"}

	_, err := p.Unary(t.Context(), nil, info, func(context.Context, any) (any, error) {
		t.Fatal("the handler ran")

		return nil, nil
	})
	if status.Code(err) != codes.Unavailable {
		t.Errorf("err = %v, want Unavailable", err)
	}
}
