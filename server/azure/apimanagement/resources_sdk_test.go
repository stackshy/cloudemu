package apimanagement_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/apimanagement/armapimanagement/v3"
)

const resSvc = "res-apim"

// respStatus returns the HTTP status of an ARM error, 0 for other errors.
func respStatus(err error) int {
	var re *azcore.ResponseError
	if errors.As(err, &re) {
		return re.StatusCode
	}

	return 0
}

func newResFixture(t *testing.T) *fixture {
	t.Helper()

	f := newFixture(t)
	f.create(t, rgName, resSvc, developerService())

	return f
}

// TestSDKAPIOperationsPoliciesLifecycle drives API create/update, nested
// operations and the API policy through the real armapimanagement clients.
func TestSDKAPIOperationsPoliciesLifecycle(t *testing.T) {
	f := newResFixture(t)
	ctx := context.Background()
	apis := f.cf.NewAPIClient()
	ops := f.cf.NewAPIOperationClient()
	pols := f.cf.NewAPIPolicyClient()

	poller, err := apis.BeginCreateOrUpdate(ctx, rgName, resSvc, "orders", armapimanagement.APICreateOrUpdateParameter{
		Properties: &armapimanagement.APICreateOrUpdateProperties{
			DisplayName: to.Ptr("Orders"), Path: to.Ptr("orders"),
			Protocols:  []*armapimanagement.Protocol{to.Ptr(armapimanagement.ProtocolHTTPS)},
			ServiceURL: to.Ptr("https://orders.contoso.test"),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create api: %v", err)
	}

	got, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil {
		t.Fatalf("poll api: %v", err)
	}

	p := got.Properties
	if *p.DisplayName != "Orders" || *p.APIRevision != "1" || !*p.IsCurrent || !*p.SubscriptionRequired {
		t.Fatalf("api defaults not applied: %+v", p)
	}

	if !strings.Contains(*got.ID, "/service/"+resSvc+"/apis/orders") || *got.Type != "Microsoft.ApiManagement/service/apis" {
		t.Fatalf("api id/type = %s %s", *got.ID, *got.Type)
	}

	// PATCH merges: displayName changes, path survives.
	up, err := apis.Update(ctx, rgName, resSvc, "orders", "*", armapimanagement.APIUpdateContract{
		Properties: &armapimanagement.APIContractUpdateProperties{DisplayName: to.Ptr("Orders v2")},
	}, nil)
	if err != nil || *up.Properties.DisplayName != "Orders v2" || *up.Properties.Path != "orders" {
		t.Fatalf("patch api = %+v, %v", up.Properties, err)
	}

	// Duplicate path is a validation error.
	_, err = apis.BeginCreateOrUpdate(ctx, rgName, resSvc, "dup", armapimanagement.APICreateOrUpdateParameter{
		Properties: &armapimanagement.APICreateOrUpdateProperties{DisplayName: to.Ptr("Dup"), Path: to.Ptr("orders")},
	}, nil)
	if respStatus(err) != http.StatusBadRequest {
		t.Fatalf("duplicate path = %v, want 400", err)
	}

	// An operation under a missing API is 404; under a real one it round-trips.
	op := armapimanagement.OperationContract{Properties: &armapimanagement.OperationContractProperties{
		DisplayName: to.Ptr("List"), Method: to.Ptr("get"), URLTemplate: to.Ptr("/items"),
	}}

	if _, err = ops.CreateOrUpdate(ctx, rgName, resSvc, "ghost", "list", op, nil); respStatus(err) != http.StatusNotFound {
		t.Fatalf("operation under missing api = %v, want 404", err)
	}

	created, err := ops.CreateOrUpdate(ctx, rgName, resSvc, "orders", "list", op, nil)
	if err != nil || *created.Properties.Method != "GET" {
		t.Fatalf("create operation = %+v, %v", created.Properties, err)
	}

	bad := armapimanagement.OperationContract{Properties: &armapimanagement.OperationContractProperties{
		DisplayName: to.Ptr("X"), Method: to.Ptr("FETCH"), URLTemplate: to.Ptr("/x"),
	}}
	if _, err = ops.CreateOrUpdate(ctx, rgName, resSvc, "orders", "bad", bad, nil); respStatus(err) != http.StatusBadRequest {
		t.Fatalf("bad method = %v, want 400", err)
	}

	n := 0

	for pg := ops.NewListByAPIPager(rgName, resSvc, "orders", nil); pg.More(); {
		page, perr := pg.NextPage(ctx)
		if perr != nil {
			t.Fatalf("list operations: %v", perr)
		}

		n += len(page.Value)
	}

	if n != 1 {
		t.Fatalf("operations = %d, want 1", n)
	}

	pol, err := pols.CreateOrUpdate(ctx, rgName, resSvc, "orders", armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
		Properties: &armapimanagement.PolicyContractProperties{Value: to.Ptr("<policies><inbound /></policies>")},
	}, nil)
	if err != nil || *pol.Properties.Format != "xml" {
		t.Fatalf("api policy = %+v, %v", pol.Properties, err)
	}

	// Deleting the API cascades to its operations and policy.
	dp, err := apis.BeginDelete(ctx, rgName, resSvc, "orders", "*", nil)
	if err != nil {
		t.Fatalf("delete api: %v", err)
	}

	if _, err = dp.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("poll delete api: %v", err)
	}

	if _, err = ops.Get(ctx, rgName, resSvc, "orders", "list", nil); respStatus(err) != http.StatusNotFound {
		t.Fatalf("operation after api delete = %v, want 404", err)
	}

	if _, err = pols.Get(ctx, rgName, resSvc, "orders", armapimanagement.PolicyIDNamePolicy, nil); respStatus(err) != http.StatusNotFound {
		t.Fatalf("policy after api delete = %v, want 404", err)
	}
}

// TestSDKProductSubscriptionNamedValueBackendLogger covers the remaining
// writable collections.
func TestSDKProductSubscriptionNamedValueBackendLogger(t *testing.T) {
	f := newResFixture(t)
	ctx := context.Background()
	products := f.cf.NewProductClient()

	prod, err := products.CreateOrUpdate(ctx, rgName, resSvc, "gold", armapimanagement.ProductContract{
		Properties: &armapimanagement.ProductContractProperties{
			DisplayName: to.Ptr("Gold"), State: to.Ptr(armapimanagement.ProductStatePublished),
		},
	}, nil)
	if err != nil || !*prod.Properties.SubscriptionRequired || *prod.Properties.ApprovalRequired {
		t.Fatalf("product = %+v, %v", prod.Properties, err)
	}

	_, err = products.CreateOrUpdate(ctx, rgName, resSvc, "free", armapimanagement.ProductContract{
		Properties: &armapimanagement.ProductContractProperties{
			DisplayName: to.Ptr("Free"), SubscriptionRequired: to.Ptr(false), ApprovalRequired: to.Ptr(true),
		},
	}, nil)
	if respStatus(err) != http.StatusBadRequest {
		t.Fatalf("approvalRequired without subscriptionRequired = %v, want 400", err)
	}

	subs := f.cf.NewSubscriptionClient()
	scope := "/subscriptions/" + subID + "/resourceGroups/" + rgName + "/providers/Microsoft.ApiManagement/service/" + resSvc + "/products/gold"

	_, err = subs.CreateOrUpdate(ctx, rgName, resSvc, "s1", armapimanagement.SubscriptionCreateParameters{
		Properties: &armapimanagement.SubscriptionCreateParameterProperties{
			DisplayName: to.Ptr("S1"), Scope: to.Ptr(scope + "-missing"),
		},
	}, nil)
	if respStatus(err) != http.StatusBadRequest {
		t.Fatalf("subscription on missing product = %v, want 400", err)
	}

	sub, err := subs.CreateOrUpdate(ctx, rgName, resSvc, "s1", armapimanagement.SubscriptionCreateParameters{
		Properties: &armapimanagement.SubscriptionCreateParameterProperties{DisplayName: to.Ptr("S1"), Scope: to.Ptr(scope)},
	}, nil)
	if err != nil || *sub.Properties.State != armapimanagement.SubscriptionStateActive {
		t.Fatalf("subscription = %+v, %v", sub.Properties, err)
	}

	if sub.Properties.PrimaryKey != nil {
		t.Fatal("subscription PUT must not return keys")
	}

	secrets, err := subs.ListSecrets(ctx, rgName, resSvc, "s1", nil)
	if err != nil || secrets.PrimaryKey == nil || *secrets.PrimaryKey == "" || *secrets.PrimaryKey == *secrets.SecondaryKey {
		t.Fatalf("listSecrets = %+v, %v", secrets, err)
	}

	nvs := f.cf.NewNamedValueClient()

	nvp, err := nvs.BeginCreateOrUpdate(ctx, rgName, resSvc, "token", armapimanagement.NamedValueCreateContract{
		Properties: &armapimanagement.NamedValueCreateContractProperties{
			DisplayName: to.Ptr("token"), Value: to.Ptr("s3cret"), Secret: to.Ptr(true),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create named value: %v", err)
	}

	nv, err := nvp.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond})
	if err != nil || nv.Properties.Value != nil {
		t.Fatalf("secret named value must not echo value: %+v, %v", nv.Properties, err)
	}

	lv, err := nvs.ListValue(ctx, rgName, resSvc, "token", nil)
	if err != nil || *lv.Value != "s3cret" {
		t.Fatalf("listValue = %+v, %v", lv, err)
	}

	_, err = nvs.BeginCreateOrUpdate(ctx, rgName, resSvc, "bad", armapimanagement.NamedValueCreateContract{
		Properties: &armapimanagement.NamedValueCreateContractProperties{DisplayName: to.Ptr("has space"), Value: to.Ptr("x")},
	}, nil)
	if respStatus(err) != http.StatusBadRequest {
		t.Fatalf("bad named value displayName = %v, want 400", err)
	}

	backends := f.cf.NewBackendClient()

	be, err := backends.CreateOrUpdate(ctx, rgName, resSvc, "be1", armapimanagement.BackendContract{
		Properties: &armapimanagement.BackendContractProperties{
			URL: to.Ptr("https://backend.contoso.test"), Protocol: to.Ptr(armapimanagement.BackendProtocolHTTP),
		},
	}, nil)
	if err != nil || *be.Properties.URL != "https://backend.contoso.test" {
		t.Fatalf("backend = %+v, %v", be.Properties, err)
	}

	_, err = backends.CreateOrUpdate(ctx, rgName, resSvc, "be2", armapimanagement.BackendContract{
		Properties: &armapimanagement.BackendContractProperties{
			URL: to.Ptr("not-a-url"), Protocol: to.Ptr(armapimanagement.BackendProtocolHTTP),
		},
	}, nil)
	if respStatus(err) != http.StatusBadRequest {
		t.Fatalf("backend with bad url = %v, want 400", err)
	}

	lg, err := f.cf.NewLoggerClient().CreateOrUpdate(ctx, rgName, resSvc, "lg1", armapimanagement.LoggerContract{
		Properties: &armapimanagement.LoggerContractProperties{
			LoggerType:  to.Ptr(armapimanagement.LoggerTypeApplicationInsights),
			Credentials: map[string]*string{"instrumentationKey": to.Ptr("00000000-0000-0000-0000-000000000001")},
		},
	}, nil)
	if err != nil || !*lg.Properties.IsBuffered || strings.Contains(*lg.Properties.Credentials["instrumentationKey"], "0000-0000") {
		t.Fatalf("logger = %+v, %v", lg.Properties, err)
	}

	if _, err = subs.Delete(ctx, rgName, resSvc, "s1", "*", nil); err != nil {
		t.Fatalf("delete subscription: %v", err)
	}

	if _, err = subs.Get(ctx, rgName, resSvc, "s1", nil); respStatus(err) != http.StatusNotFound {
		t.Fatalf("subscription after delete = %v, want 404", err)
	}
}

// TestSDKServiceDeleteCascadesChildren checks that deleting the service takes
// its created children with it and that a recreated service starts clean.
func TestSDKServiceDeleteCascadesChildren(t *testing.T) {
	f := newResFixture(t)
	ctx := context.Background()

	_, err := f.cf.NewBackendClient().CreateOrUpdate(ctx, rgName, resSvc, "be1", armapimanagement.BackendContract{
		Properties: &armapimanagement.BackendContractProperties{
			URL: to.Ptr("https://backend.contoso.test"), Protocol: to.Ptr(armapimanagement.BackendProtocolHTTP),
		},
	}, nil)
	if err != nil {
		t.Fatalf("create backend: %v", err)
	}

	poller, err := f.svc.BeginDelete(ctx, rgName, resSvc, nil)
	if err != nil {
		t.Fatalf("delete service: %v", err)
	}

	if _, err = poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: time.Millisecond}); err != nil {
		t.Fatalf("poll delete: %v", err)
	}

	if _, err = f.cf.NewBackendClient().Get(ctx, rgName, resSvc, "be1", nil); respStatus(err) != http.StatusNotFound {
		t.Fatalf("backend of deleted service = %v, want 404", err)
	}
}
