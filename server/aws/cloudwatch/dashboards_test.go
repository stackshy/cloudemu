package cloudwatch_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscw "github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
)

// TestSDKDashboardLifecycle drives the aws-sdk-go-v2 client through the
// aws_cloudwatch_dashboard flow: PutDashboard, GetDashboard, ListDashboards
// (with a name prefix), and DeleteDashboards.
func TestSDKDashboardLifecycle(t *testing.T) {
	client, ctx := newCWClient(t)

	body := `{"widgets":[{"type":"metric","x":0,"y":0,"width":6,"height":6}]}`

	if _, err := client.PutDashboard(ctx, &awscw.PutDashboardInput{
		DashboardName: aws.String("ops"),
		DashboardBody: aws.String(body),
	}); err != nil {
		t.Fatalf("PutDashboard: %v", err)
	}

	got, err := client.GetDashboard(ctx, &awscw.GetDashboardInput{DashboardName: aws.String("ops")})
	if err != nil {
		t.Fatalf("GetDashboard: %v", err)
	}

	if aws.ToString(got.DashboardName) != "ops" {
		t.Fatalf("DashboardName = %q, want ops", aws.ToString(got.DashboardName))
	}
	if aws.ToString(got.DashboardBody) != body {
		t.Fatalf("DashboardBody = %q, want %q", aws.ToString(got.DashboardBody), body)
	}
	if aws.ToString(got.DashboardArn) == "" {
		t.Fatal("DashboardArn is empty")
	}

	// A second dashboard so the prefix filter has something to exclude.
	if _, err := client.PutDashboard(ctx, &awscw.PutDashboardInput{
		DashboardName: aws.String("other"),
		DashboardBody: aws.String(`{}`),
	}); err != nil {
		t.Fatalf("PutDashboard other: %v", err)
	}

	list, err := client.ListDashboards(ctx, &awscw.ListDashboardsInput{DashboardNamePrefix: aws.String("ops")})
	if err != nil {
		t.Fatalf("ListDashboards: %v", err)
	}
	if len(list.DashboardEntries) != 1 {
		t.Fatalf("DashboardEntries = %d, want 1 (prefix ops)", len(list.DashboardEntries))
	}
	e := list.DashboardEntries[0]
	if aws.ToString(e.DashboardName) != "ops" {
		t.Fatalf("entry name = %q, want ops", aws.ToString(e.DashboardName))
	}
	if e.LastModified == nil {
		t.Fatal("entry LastModified is nil")
	}
	if aws.ToInt64(e.Size) != int64(len(body)) {
		t.Fatalf("entry Size = %d, want %d", aws.ToInt64(e.Size), len(body))
	}

	if _, err := client.DeleteDashboards(ctx, &awscw.DeleteDashboardsInput{
		DashboardNames: []string{"ops"},
	}); err != nil {
		t.Fatalf("DeleteDashboards: %v", err)
	}

	_, err = client.GetDashboard(ctx, &awscw.GetDashboardInput{DashboardName: aws.String("ops")})

	var notFound *types.DashboardNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("GetDashboard after delete: want DashboardNotFoundError, got %v", err)
	}
}

// TestSDKPutDashboardInvalidJSON confirms a non-JSON body is rejected, matching
// CloudWatch's server-side dashboard-body validation.
func TestSDKPutDashboardInvalidJSON(t *testing.T) {
	client, ctx := newCWClient(t)

	_, err := client.PutDashboard(ctx, &awscw.PutDashboardInput{
		DashboardName: aws.String("bad"),
		DashboardBody: aws.String("this is not json"),
	})
	var invalid *types.DashboardInvalidInputError
	if !errors.As(err, &invalid) {
		t.Fatalf("PutDashboard with invalid JSON: want DashboardInvalidInputError, got %v", err)
	}
}

// TestSDKGetDashboardNotFound confirms an unknown dashboard is the typed
// DashboardNotFoundError.
func TestSDKGetDashboardNotFound(t *testing.T) {
	client, ctx := newCWClient(t)

	_, err := client.GetDashboard(ctx, &awscw.GetDashboardInput{
		DashboardName: aws.String("missing"),
	})

	var notFound *types.DashboardNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("GetDashboard for unknown name: want DashboardNotFoundError, got %v", err)
	}
}
