//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	logging "google.golang.org/api/logging/v2"
	pubsub "google.golang.org/api/pubsub/v1"

	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeManagementEvents holds the audit rows: each cloud's management
// event history records calls, failed ones with their error.
func TestServeManagementEvents(t *testing.T) {
	auth := []servetest.Option{servetest.WithEnforceAuth("")}

	runServeRows(t, []serveRow{
		{Name: "aws/audit/failed-call", Run: awsAuditFailedCall},
		{Name: "aws/audit/handler-validation", Run: awsAuditHandlerValidation},
		{Name: "aws/audit/iam-denied", Opts: auth, Run: awsAuditIAMDenied},
		{Name: "aws/audit/unsigned-no-event", Opts: auth, Run: awsAuditUnsigned},
		{Name: "azure/audit/failed-call", Run: azureAuditFailedCall},
		{Name: "azure/audit/locked-rg-failed-with-oid", Opts: auth, Run: azureAuditLockedGroup},
		{Name: "azure/audit/tags-api-one-operation", Run: azureAuditTagsAPI},
		{Name: "azure/audit/extension-names", Run: azureAuditExtensionNames},
		{Name: "gcp/audit/status", Run: gcpAuditStatus},
		{
			Name: "gcp/audit/grpc-create-table", Opts: []servetest.Option{servetest.WithProviders(servetest.GCP, servetest.GCPGRPC)},
			Run: gcpAuditGRPCCreateTable, Gap: &servetest.Gap{Issues: []string{"D1"}, Symptom: "no entry"},
		},
	})
}

// trailEvent is the part of a CloudTrail record the rows read.
type trailEvent struct {
	ErrorCode    string `json:"errorCode"`
	ErrorMessage string `json:"errorMessage"`
	UserIdentity struct {
		AccessKeyID string `json:"accessKeyId"`
	} `json:"userIdentity"`
}

// trailEvents looks up the events named name, newest first.
func trailEvents(ctx context.Context, inst *servetest.Instance, name string) ([]trailEvent, error) {
	c := cloudtrail.NewFromConfig(awsConfig(inst, awsRegion, seededAWSKey))

	out, err := c.LookupEvents(ctx, &cloudtrail.LookupEventsInput{LookupAttributes: []cttypes.LookupAttribute{{
		AttributeKey: cttypes.LookupAttributeKeyEventName, AttributeValue: aws.String(name),
	}}})
	if err != nil {
		return nil, fmt.Errorf("LookupEvents: %w", err)
	}

	events := make([]trailEvent, len(out.Events))
	for i := range out.Events {
		if err := json.Unmarshal([]byte(aws.ToString(out.Events[i].CloudTrailEvent)), &events[i]); err != nil {
			return nil, fmt.Errorf("CloudTrailEvent of %s: %w", name, err)
		}
	}

	return events, nil
}

// wantFailedEvent checks that the newest event named name carries code and a
// message.
func wantFailedEvent(ctx context.Context, inst *servetest.Instance, name, code string) (trailEvent, error) {
	events, err := trailEvents(ctx, inst, name)
	if err != nil {
		return trailEvent{}, err
	}

	if len(events) == 0 {
		return trailEvent{}, fmt.Errorf("%w: no %s event", errUnexpected, name)
	}

	switch ev := events[0]; {
	case ev.ErrorCode == "":
		return ev, fmt.Errorf("%w: no errorCode on the failed %s", errUnexpected, name)
	case ev.ErrorCode != code || ev.ErrorMessage == "":
		return ev, fmt.Errorf("%w: %s has errorCode %q and errorMessage %q, want %s and a message",
			errUnexpected, name, ev.ErrorCode, ev.ErrorMessage, code)
	default:
		return ev, nil
	}
}

// awsAuditFailedCall is G50: a DeleteTable of a missing table is in the event
// history with the error of the service, and a call that worked has none.
func awsAuditFailedCall(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	_, err := awsDynamoDB(inst).DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String("g50-missing")})
	if err := wantAPIError("DeleteTable", err, http.StatusBadRequest, "ResourceNotFoundException"); err != nil {
		return err
	}

	if _, err := wantFailedEvent(ctx, inst, "DeleteTable", "ResourceNotFoundException"); err != nil {
		return err
	}

	if _, err := awsIAM(inst).CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String("g50-user")}); err != nil {
		return err
	}

	events, err := trailEvents(ctx, inst, "CreateUser")
	if err != nil {
		return err
	}

	if len(events) != 1 || events[0].ErrorCode != "" || events[0].ErrorMessage != "" {
		return fmt.Errorf("%w: CreateUser events %+v, want one without an error", errUnexpected, events)
	}

	return nil
}

// awsAuditHandlerValidation is G53: a CreateTable the handler refuses before
// it reaches the provider is in the event history with its error. The SDK
// checks KeySchema itself, so the row sends the request as another client
// would.
func awsAuditHandlerValidation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	resp, err := rawCall(ctx, inst, http.MethodPost, inst.URL[servetest.AWS]+"/", `{"TableName":"g53"}`, map[string]string{
		"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "DynamoDB_20120810.CreateTable",
	})
	if err != nil {
		return err
	}

	if err := resp.want("CreateTable without KeySchema", http.StatusBadRequest); err != nil {
		return err
	}

	_, err = wantFailedEvent(ctx, inst, "CreateTable", "ValidationException")

	return err
}

// awsAuditIAMDenied: a call IAM denies is in the event history as
// AccessDenied, under the key that sent it.
func awsAuditIAMDenied(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	key, err := iamUserWithPolicy(ctx, iam.NewFromConfig(awsConfig(inst, awsRegion, seededAWSKey)), "audit-denied", "iam:ListUsers")
	if err != nil {
		return err
	}

	_, err = iam.NewFromConfig(awsConfig(inst, awsRegion, key)).CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("audit-denied"), AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[]}`),
	})
	if err := wantAPIError("CreateRole without iam:CreateRole", err, http.StatusForbidden, "AccessDenied"); err != nil {
		return err
	}

	ev, err := wantFailedEvent(ctx, inst, "CreateRole", "AccessDenied")
	if err != nil {
		return err
	}

	if ev.UserIdentity.AccessKeyID != key.id {
		return fmt.Errorf("%w: the denied CreateRole names key %q, want %q", errUnexpected, ev.UserIdentity.AccessKeyID, key.id)
	}

	return nil
}

// awsAuditUnsigned: a request that fails authentication leaves no event.
func awsAuditUnsigned(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := seedAWSKey(ctx, inst); err != nil {
		return err
	}

	anon := dynamodb.NewFromConfig(anonymousAWS(inst))
	if _, err := anon.ListTables(ctx, &dynamodb.ListTablesInput{}); err == nil {
		return fmt.Errorf("%w: ListTables without a signature succeeded", errUnexpected)
	}

	events, err := trailEvents(ctx, inst, "ListTables")
	if err != nil {
		return err
	}

	if len(events) != 0 {
		return fmt.Errorf("%w: the unsigned ListTables left %d events", errUnexpected, len(events))
	}

	return nil
}

// activityEvents reads the Activity Log events of a resource group, oldest
// first, whose operation is not a write of the group itself.
func activityEvents(ctx context.Context, inst *servetest.Instance, cred azcore.TokenCredential, rg string) ([]*armmonitor.EventData, error) {
	c, err := armmonitor.NewActivityLogsClient(azureSub, cred, azureOpts(inst))
	if err != nil {
		return nil, err
	}

	var events []*armmonitor.EventData

	filter := fmt.Sprintf("eventTimestamp ge '%s' and resourceGroupName eq '%s'", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), rg)
	for pager := c.NewListPager(filter, nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list the activity log of %s: %w", rg, err)
		}

		for _, ev := range page.Value {
			if operationOf(ev) != "Microsoft.Resources/subscriptions/resourceGroups/write" {
				events = append(events, ev)
			}
		}
	}

	slices.Reverse(events)

	return events, nil
}

func operationOf(ev *armmonitor.EventData) string { return deref(ev.OperationName.Value) }

// activityLines are events as "operation status level".
func activityLines(events []*armmonitor.EventData) []string {
	lines := make([]string, len(events))
	for i, ev := range events {
		lines[i] = operationOf(ev) + " " + deref(ev.Status.Value) + " " + deref((*string)(ev.Level))
	}

	return lines
}

// wantActivity checks events and that the events of one operation share a
// correlation id.
func wantActivity(events []*armmonitor.EventData, want ...string) error {
	if got := activityLines(events); !slices.Equal(got, want) {
		return fmt.Errorf("%w: activity log\n%s\nwant\n%s", errUnexpected, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	ids := map[string]string{}

	for _, ev := range events {
		op, id := operationOf(ev), deref(ev.CorrelationID)
		if id == "" || ids[op] != "" && ids[op] != id {
			return fmt.Errorf("%w: %s has correlation ids %q and %q, want one", errUnexpected, op, ids[op], id)
		}

		ids[op] = id
	}

	return nil
}

const vnetWrite = "Microsoft.Network/virtualNetworks/write"

// azureAuditFailedCall is G51: a virtual network ARM refuses is in the
// Activity Log as Started and then Failed.
func azureAuditFailedCall(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return err
	}

	if err := c.group(ctx, "rg-g51"); err != nil {
		return err
	}

	_, err = c.vnets.BeginCreateOrUpdate(ctx, "rg-g51", "g51-vnet", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("not-a-prefix")}},
		},
	}, nil)
	if httpStatusOf(err) != http.StatusBadRequest {
		return fmt.Errorf("%w: a vnet with a bad prefix: %v, want 400", errUnexpected, err)
	}

	events, err := activityEvents(ctx, inst, sdkCred(), "rg-g51")
	if err != nil {
		return err
	}

	return wantActivity(events, vnetWrite+" Started Informational", vnetWrite+" Failed Error")
}

// azureAuditLockedGroup: a write a lock refuses is a Failed event of the
// caller in the token.
func azureAuditLockedGroup(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := ensureAzureSubscription(ctx, inst, azureSub); err != nil {
		return err
	}

	const rg = "/subscriptions/" + azureSub + "/resourceGroups/rg-audit-locked"

	for _, put := range []struct{ path, version, body string }{
		{rg, "2021-04-01", `{"location":"eastus"}`},
		{rg + "/providers/Microsoft.Authorization/locks/ro", "2020-05-01", `{"properties":{"level":"ReadOnly"}}`},
	} {
		resp, err := rawCall(ctx, inst, http.MethodPut, armURL(inst, put.path, put.version), put.body, armHeaders())
		if err != nil {
			return err
		}

		if err := resp.want("PUT "+put.path, http.StatusOK, http.StatusCreated); err != nil {
			return err
		}
	}

	cred := sdkconfig.AzureTokenCredential(azureJWT(armAudience, time.Now().Add(time.Hour)))

	vnets, err := armnetwork.NewVirtualNetworksClient(azureSub, cred, azureOpts(inst))
	if err != nil {
		return err
	}

	_, err = vnets.BeginCreateOrUpdate(ctx, "rg-audit-locked", "locked", armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.51.0.0/16")}},
		},
	}, nil)
	if err := wantAPIError("PUT under ReadOnly", err, http.StatusConflict, "ScopeLocked"); err != nil {
		return err
	}

	events, err := activityEvents(ctx, inst, cred, "rg-audit-locked")
	if err != nil {
		return err
	}

	i := slices.IndexFunc(events, func(ev *armmonitor.EventData) bool { return operationOf(ev) == vnetWrite })
	if i < 0 {
		return fmt.Errorf("%w: no %s event: %v", errUnexpected, vnetWrite, activityLines(events))
	}

	if err := wantActivity(events[i:], vnetWrite+" Failed Error"); err != nil {
		return err
	}

	if caller := deref(events[i].Caller); caller != azureOID {
		return fmt.Errorf("%w: caller %q, want the oid %q of the token", errUnexpected, caller, azureOID)
	}

	return nil
}

// auditedVNet creates a group with a virtual network and returns the clients
// and the id of the network.
func auditedVNet(ctx context.Context, inst *servetest.Instance, rg string) (*azureExtensions, string, error) {
	e, err := newAzureExtensions(ctx, inst)
	if err != nil {
		return nil, "", err
	}

	if err := errors.Join(e.group(ctx, rg), e.vnet(ctx, rg, "audited")); err != nil {
		return nil, "", err
	}

	return e, armID(rg, "Microsoft.Network/virtualNetworks", "audited"), nil
}

// azureAuditTagsAPI: a call of the Tags API is one operation of its own, and
// the write it sends to the resource is not in the log.
func azureAuditTagsAPI(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	e, id, err := auditedVNet(ctx, inst, "rg-audit-tags")
	if err != nil {
		return err
	}

	if _, err := e.tags.CreateOrUpdateAtScope(ctx, scope(id), armresources.TagsResource{
		Properties: &armresources.Tags{Tags: map[string]*string{"env": to.Ptr("audit")}},
	}, nil); err != nil {
		return fmt.Errorf("put scope tags: %w", err)
	}

	events, err := activityEvents(ctx, inst, sdkCred(), "rg-audit-tags")
	if err != nil {
		return err
	}

	const tagsWrite = "Microsoft.Resources/tags/write"

	return wantActivity(events,
		vnetWrite+" Started Informational", vnetWrite+" Succeeded Informational",
		tagsWrite+" Started Informational", tagsWrite+" Succeeded Informational")
}

// azureAuditExtensionNames: a lock and a diagnostic setting on a virtual
// network are operations of their own types.
func azureAuditExtensionNames(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	e, id, err := auditedVNet(ctx, inst, "rg-audit-ext")
	if err != nil {
		return err
	}

	if _, err := e.diags.CreateOrUpdate(ctx, scope(id), extDiag, armmonitor.DiagnosticSettingsResource{
		Properties: &armmonitor.DiagnosticSettings{MarketplacePartnerID: to.Ptr(extPartner)},
	}, nil); err != nil {
		return fmt.Errorf("create diagnostic setting: %w", err)
	}

	if _, err := e.locks.CreateOrUpdateByScope(ctx, scope(id), extLock, armlocks.ManagementLockObject{
		Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelCanNotDelete)},
	}, nil); err != nil {
		return fmt.Errorf("create lock: %w", err)
	}

	events, err := activityEvents(ctx, inst, sdkCred(), "rg-audit-ext")
	if err != nil {
		return err
	}

	const (
		diagWrite = "Microsoft.Insights/diagnosticSettings/write"
		lockWrite = "Microsoft.Authorization/locks/write"
	)

	return wantActivity(events,
		vnetWrite+" Started Informational", vnetWrite+" Succeeded Informational",
		diagWrite+" Started Informational", diagWrite+" Succeeded Informational",
		lockWrite+" Started Informational", lockWrite+" Succeeded Informational")
}

// gcpAuditStatus is G52: a failed Pub/Sub CreateTopic (the topic exists) is
// an ERROR entry in the Cloud Audit Logs Admin Activity log, with the
// google.rpc status of the failure (ALREADY_EXISTS, code 6).
func gcpAuditStatus(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ps, err := pubsub.NewService(ctx, gcpOpts(inst, "")...)
	if err != nil {
		return err
	}

	topic := "projects/" + defaultProject + "/topics/g52-topic"

	if _, err := ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do(); err != nil {
		return fmt.Errorf("create topic: %w", err)
	}

	_, err = ps.Projects.Topics.Create(topic, &pubsub.Topic{}).Context(ctx).Do()
	if err := wantAPIError("create the topic again", err, http.StatusConflict, ""); err != nil {
		return err
	}

	lg, err := logging.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], nil, "")...)
	if err != nil {
		return err
	}

	list, err := lg.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + defaultProject},
		Filter:        `logName="projects/` + defaultProject + `/logs/cloudaudit.googleapis.com%2Factivity" AND severity=ERROR`,
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list audit entries: %w", err)
	}

	for _, e := range list.Entries {
		var p struct {
			ServiceName string `json:"serviceName"`
			Status      struct {
				Code int `json:"code"`
			} `json:"status"`
		}

		if err := json.Unmarshal(e.ProtoPayload, &p); err != nil {
			return err
		}

		if p.ServiceName == "pubsub.googleapis.com" && p.Status.Code == codeAlreadyExists {
			return nil
		}
	}

	return fmt.Errorf("%w: no ERROR audit entry with status ALREADY_EXISTS for the failed CreateTopic among %d entries",
		errUnexpected, len(list.Entries))
}

// codeAlreadyExists is google.rpc.Code ALREADY_EXISTS.
const codeAlreadyExists = 6

// gcpAuditGRPCCreateTable: a table created over gRPC is in Cloud Audit Logs
// under the method name of the Bigtable admin API.
func gcpAuditGRPCCreateTable(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if err := createBigtableInstance(ctx, inst.URL[servetest.GCPGRPC], "", "audit-instance"); err != nil {
		return err
	}

	if err := createBigtableTable(ctx, inst, "", "audit-instance", "audit-table"); err != nil {
		return err
	}

	lg, err := logging.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP], nil, "")...)
	if err != nil {
		return err
	}

	const method = "google.bigtable.admin.v2.BigtableTableAdmin.CreateTable"

	list, err := lg.Entries.List(&logging.ListLogEntriesRequest{
		ResourceNames: []string{"projects/" + defaultProject},
		Filter:        `logName="projects/` + defaultProject + `/logs/cloudaudit.googleapis.com%2Factivity"`,
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list audit entries: %w", err)
	}

	for _, e := range list.Entries {
		if strings.Contains(string(e.ProtoPayload), method) {
			return nil
		}
	}

	return fmt.Errorf("%w: no entry of %s among %d audit entries", errUnexpected, method, len(list.Entries))
}
