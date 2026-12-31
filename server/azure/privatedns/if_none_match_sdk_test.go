package privatedns_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
)

// sdkOptions points a real SDK client at ts.
func sdkOptions(ts *httptest.Server) *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				ActiveDirectoryAuthorityHost: "https://login.microsoftonline.com/",
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {Endpoint: ts.URL, Audience: "https://management.azure.com"},
				},
			},
			Transport: ts.Client(),
			Retry:     policy.RetryOptions{MaxRetries: -1},
		},
	}
}

// TestSDKPrivateZoneIfNoneMatch proves If-None-Match: * makes the PUT of a zone
// create-only: it creates a new zone, and is refused with 412 without changing
// one that exists.
func TestSDKPrivateZoneIfNoneMatch(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	zones, err := armprivatedns.NewPrivateZonesClient(testSub, sdkconfig.AzureCredential(), sdkOptions(ts))
	if err != nil {
		t.Fatalf("NewPrivateZonesClient: %v", err)
	}

	createOnly := func(env string) (armprivatedns.PrivateZonesClientCreateOrUpdateResponse, error) {
		poller, err := zones.BeginCreateOrUpdate(ctx, testRG, zoneName,
			armprivatedns.PrivateZone{Location: to.Ptr("global"), Tags: map[string]*string{"env": to.Ptr(env)}},
			&armprivatedns.PrivateZonesClientBeginCreateOrUpdateOptions{IfNoneMatch: to.Ptr("*")})
		if err != nil {
			return armprivatedns.PrivateZonesClientCreateOrUpdateResponse{}, err
		}

		return poller.PollUntilDone(ctx, nil)
	}

	created, err := createOnly("prod")
	if err != nil {
		t.Fatalf("create-only PUT of a new zone: %v", err)
	}

	if n := created.Properties.NumberOfRecordSets; n == nil || *n != 1 {
		t.Errorf("numberOfRecordSets = %v, want 1 (auto-SOA)", n)
	}

	_, err = createOnly("test")

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusPreconditionFailed || respErr.ErrorCode != "PreconditionFailed" {
		t.Fatalf("create-only PUT of an existing zone: %v, want 412 PreconditionFailed", err)
	}

	got, err := zones.Get(ctx, testRG, zoneName, nil)
	if err != nil {
		t.Fatalf("get zone: %v", err)
	}

	if env := got.Tags["env"]; env == nil || *env != "prod" {
		t.Errorf("tags = %v after the refused PUT, want env=prod", got.Tags)
	}
}

// TestSDKPrivateRecordSetIfNoneMatch proves the same for a record set.
func TestSDKPrivateRecordSetIfNoneMatch(t *testing.T) {
	ts := newServer(t)
	ctx := context.Background()

	factory, err := armprivatedns.NewClientFactory(testSub, sdkconfig.AzureCredential(), sdkOptions(ts))
	if err != nil {
		t.Fatalf("NewClientFactory: %v", err)
	}

	poller, err := factory.NewPrivateZonesClient().BeginCreateOrUpdate(ctx, testRG, zoneName,
		armprivatedns.PrivateZone{Location: to.Ptr("global")}, nil)
	if err != nil {
		t.Fatalf("create zone: %v", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		t.Fatalf("create zone: %v", err)
	}

	records := factory.NewRecordSetsClient()

	createOnly := func(ip string) error {
		_, err := records.CreateOrUpdate(ctx, testRG, zoneName, armprivatedns.RecordTypeA, "www",
			armprivatedns.RecordSet{Properties: &armprivatedns.RecordSetProperties{
				TTL: to.Ptr[int64](300), ARecords: []*armprivatedns.ARecord{{IPv4Address: to.Ptr(ip)}},
			}},
			&armprivatedns.RecordSetsClientCreateOrUpdateOptions{IfNoneMatch: to.Ptr("*")})

		return err
	}

	if err := createOnly("10.0.0.1"); err != nil {
		t.Fatalf("create-only PUT of a new record set: %v", err)
	}

	err = createOnly("10.0.0.2")

	var respErr *azcore.ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusPreconditionFailed || respErr.ErrorCode != "PreconditionFailed" {
		t.Fatalf("create-only PUT of an existing record set: %v, want 412 PreconditionFailed", err)
	}

	got, err := records.Get(ctx, testRG, zoneName, armprivatedns.RecordTypeA, "www", nil)
	if err != nil {
		t.Fatalf("get record set: %v", err)
	}

	if a := got.Properties.ARecords; len(a) != 1 || *a[0].IPv4Address != "10.0.0.1" {
		t.Errorf("aRecords = %v after the refused PUT, want 10.0.0.1", a)
	}
}
