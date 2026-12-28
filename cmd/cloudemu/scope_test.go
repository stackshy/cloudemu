//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-kusto-go/kusto"
	kustoerrors "github.com/Azure/azure-kusto-go/kusto/data/errors"
	"github.com/Azure/azure-kusto-go/kusto/kql"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armlocks"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/aws-sdk-go-v2/service/savingsplans"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	databricks "github.com/databricks/databricks-sdk-go"
	"github.com/databricks/databricks-sdk-go/service/compute"
	"github.com/databricks/databricks-sdk-go/service/files"
	"github.com/databricks/databricks-sdk-go/service/jobs"
	"github.com/databricks/databricks-sdk-go/service/settings"
	"github.com/databricks/databricks-sdk-go/service/sql"
	"github.com/databricks/databricks-sdk-go/service/workspace"
	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/core"
	"github.com/oracle/oci-go-sdk/v65/identity"
	gcpcompute "google.golang.org/api/compute/v1"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/sdkconfig"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// TestServeScope holds the scope rows: a resource lives in its region,
// subscription, project or compartment and is not visible from another, and
// global services are visible from every region.
func TestServeScope(t *testing.T) {
	runServeRows(t, []serveRow{
		{Name: "aws/scope/region", Run: awsRegionScope},
		{Name: "aws/scope/iam-global", Run: awsIAMGlobal},
		{Name: "aws/route53/cross-region-batch", Run: awsRoute53CrossRegionBatch},
		{Name: "aws/savingsplans/cross-region", Run: awsSavingsPlansCrossRegion},
		{
			Name: "aws/scope/forged-region-unsigned",
			Opts: []servetest.Option{servetest.WithEnforceAuth("")},
			Run:  awsForgedRegionUnsigned,
		},
		{
			Name: "aws/scope/forged-region-auth-off",
			Run:  awsForgedRegionAuthOff,
		},
		{
			Name: "azure/scope/subscription",
			Opts: []servetest.Option{servetest.WithFlags("--azure-subscription", scopeSubA, "--azure-subscription", scopeSubB)},
			Run:  azureSubscriptionScope,
		},
		{Name: "azure/scope/unknown-subscription", Run: azureUnknownSubscription},
		{Name: "gcp/scope/project", Run: gcpProjectScope},
		{Name: "gcp/compute/default-network", Run: gcpDefaultNetwork},
		{Name: "gcp/compute/explicit-network", Run: gcpExplicitNetwork},
		{Name: "oci/scope/compartment", Opts: []servetest.Option{servetest.WithProviders(servetest.OCI)}, Run: ociCompartmentScope},
		{Name: "azure/scope/rg-move-with-extensions", Run: azureMoveWithExtensions},
		{Name: "azure/scope/delete-removes-extensions", Run: azureDeleteRemovesExtensions},
		{Name: "azure/scope/tags-api-patch", Run: azureTagsAPIPatch},
		{Name: "azure/scope/queue-sas-out-of-scope", Run: azureQueueSASScope,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `status 200, want \[403\]`}},
		{Name: "azure/scope/table-sas-out-of-scope", Run: azureTableSASScope,
			Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `status 201, want \[403\]`}},
		{Name: "azure/databricks/workspace-compute-isolation", Run: dbxWorkspaceComputeIsolation},
		{Name: "azure/databricks/workspace-secrets-isolation", Run: dbxWorkspaceSecretsIsolation},
		{Name: "azure/databricks/workspace-files-isolation", Run: dbxWorkspaceFilesIsolation},
		{Name: "azure/databricks/workspace-warehouse-isolation", Run: dbxWorkspaceWarehouseIsolation},
		{Name: "azure/databricks/uc-catalog", Run: dbxCatalogScope},
		{Name: "azure/databricks/uc-schema", Run: dbxSchemaScope},
		{Name: "azure/databricks/uc-metastore", Run: dbxMetastoreScope},
		{Name: "azure/databricks/scim-user", Run: dbxIdentityScope},
		{Name: "azure/databricks/pipeline-isolation", Run: dbxPipelineScope},
		{Name: "azure/databricks/serving-endpoint-isolation", Run: dbxServingScope},
		{Name: "azure/kusto/cluster-isolation", Run: azKustoClusterIsolation},
		{Name: "azure/kusto/unknown-database-and-recreate", Run: azKustoUnknownDatabase},
	})
}

// awsRegionScope is G20: a queue made in us-east-1 is not listed or found in
// eu-west-1.
func awsRegionScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	east := sqs.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey))
	west := sqs.NewFromConfig(awsConfig(inst, "eu-west-1", fakeAWSKey))

	if _, err := east.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("g20-queue")}); err != nil {
		return fmt.Errorf("CreateQueue: %w", err)
	}

	if _, err := east.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("g20-queue")}); err != nil {
		return fmt.Errorf("GetQueueUrl in us-east-1: %w", err)
	}

	list, err := west.ListQueues(ctx, &sqs.ListQueuesInput{})
	if err != nil {
		return fmt.Errorf("ListQueues in eu-west-1: %w", err)
	}

	if len(list.QueueUrls) != 0 {
		return fmt.Errorf("%w: eu-west-1 lists %v, want no queue", errUnexpected, list.QueueUrls)
	}

	if _, err := west.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{QueueName: aws.String("g20-queue")}); err == nil {
		return fmt.Errorf("%w: eu-west-1 finds the us-east-1 queue", errUnexpected)
	}

	return nil
}

// awsIAMGlobal is G21a: IAM is global, so a role made through us-east-1 is
// read through any region.
func awsIAMGlobal(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	if _, err := iam.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey)).CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String("g21a-role"), AssumeRolePolicyDocument: aws.String(trustEC2),
	}); err != nil {
		return fmt.Errorf("CreateRole: %w", err)
	}

	for _, region := range []string{"eu-west-1", "ap-southeast-2"} {
		out, err := iam.NewFromConfig(awsConfig(inst, region, fakeAWSKey)).GetRole(ctx, &iam.GetRoleInput{RoleName: aws.String("g21a-role")})
		if err != nil {
			return fmt.Errorf("GetRole through %s: %w", region, err)
		}

		if aws.ToString(out.Role.RoleName) != "g21a-role" {
			return fmt.Errorf("%w: GetRole through %s = %q", errUnexpected, region, aws.ToString(out.Role.RoleName))
		}
	}

	return nil
}

// awsSavingsPlansCrossRegion is G21b: Savings Plans belong to the account, so
// a plan bought through us-east-1 is the same plan through any region, and a
// tag written through one region is read through the other.
func awsSavingsPlansCrossRegion(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	east, west := awsSavingsPlans(inst, "us-east-1"), awsSavingsPlans(inst, "eu-west-1")

	plan, err := east.CreateSavingsPlan(ctx, &savingsplans.CreateSavingsPlanInput{
		SavingsPlanOfferingId: aws.String(spRowOffering), Commitment: aws.String("2.25"),
	})
	if err != nil {
		return fmt.Errorf("CreateSavingsPlan: %w", err)
	}

	find := func(c *savingsplans.Client) (string, map[string]string, error) {
		out, err := c.DescribeSavingsPlans(ctx, &savingsplans.DescribeSavingsPlansInput{SavingsPlanIds: []string{aws.ToString(plan.SavingsPlanId)}})
		if err != nil {
			return "", nil, fmt.Errorf("DescribeSavingsPlans: %w", err)
		}

		if len(out.SavingsPlans) != 1 {
			return "", nil, fmt.Errorf("%w: savings plan %s not found", errUnexpected, aws.ToString(plan.SavingsPlanId))
		}

		return aws.ToString(out.SavingsPlans[0].SavingsPlanArn), out.SavingsPlans[0].Tags, nil
	}

	arn, _, err := find(west)
	if err != nil {
		return fmt.Errorf("through eu-west-1: %w", err)
	}

	if _, err := west.TagResource(ctx, &savingsplans.TagResourceInput{
		ResourceArn: aws.String(arn), Tags: map[string]string{"owner": "west"},
	}); err != nil {
		return fmt.Errorf("TagResource through eu-west-1: %w", err)
	}

	homeARN, tags, err := find(east)
	if err != nil {
		return fmt.Errorf("through us-east-1: %w", err)
	}

	if homeARN != arn || tags["owner"] != "west" {
		return fmt.Errorf("%w: us-east-1 reads %s with tags %v, want %s tagged through eu-west-1", errUnexpected, homeARN, tags, arn)
	}

	return nil
}

// forgedRegionPost sends an SQS ListQueues whose credential scope names region
// and whose signature is made up, and returns the answer.
func forgedRegionPost(ctx context.Context, inst *servetest.Instance, region string) (status int, body string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, inst.URL[servetest.AWS]+"/", strings.NewReader("{}"))
	if err != nil {
		return 0, "", err
	}

	req.Header.Set("Content-Type", "application/x-amz-json-1.0")
	req.Header.Set("X-Amz-Target", "AmazonSQS.ListQueues")
	req.Header.Set("X-Amz-Date", time.Now().UTC().Format("20060102T150405Z"))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIAFORGED/20260101/"+region+
		"/sqs/aws4_request, SignedHeaders=host;x-amz-date, Signature=deadbeef")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)

	return resp.StatusCode, string(raw), err
}

// awsForgedRegionUnsigned: under --enforce-auth a request nobody signed is
// refused before its region is looked at, so forged regions build nothing and
// the snapshot holds none of them.
func awsForgedRegionUnsigned(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for i := range 3 {
		region := fmt.Sprintf("zz-fake-%d", i+1)

		status, body, err := forgedRegionPost(ctx, inst, region)
		if err != nil {
			return err
		}

		if status == http.StatusOK {
			return fmt.Errorf("%w: a made-up signature for %s was accepted: %s", errUnexpected, region, body)
		}
	}

	bundle, err := inst.Admin().Export(ctx)
	if err != nil {
		return err
	}

	var shape struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}

	if err := json.Unmarshal(bundle, &shape); err != nil {
		return err
	}

	for key := range shape.Providers {
		if strings.HasPrefix(key, "aws@zz-fake") {
			return fmt.Errorf("%w: the snapshot holds %s", errUnexpected, key)
		}
	}

	return nil
}

// awsForgedRegionAuthOff: a region AWS does not have gets the documented
// signature error with authentication off too.
// https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv-troubleshooting.html
func awsForgedRegionAuthOff(t *testing.T, inst *servetest.Instance) error {
	status, body, err := forgedRegionPost(t.Context(), inst, "zz-fake-1")
	if err != nil {
		return err
	}

	if status != http.StatusBadRequest || !strings.Contains(body, "InvalidSignatureException") ||
		!strings.Contains(body, "Credential should be scoped to a valid region.") {
		return fmt.Errorf("%w: ListQueues in zz-fake-1: status %d %s, want 400 InvalidSignatureException", errUnexpected, status, body)
	}

	return nil
}

// The cross-region Route 53 row: rounds of racing batches, the batches each
// client sends per round, and the filler records each batch creates before it
// swaps the token, which widen the window between validating and applying.
const (
	r53RaceRounds   = 60
	r53RaceBatches  = 20
	r53RaceFillers  = 24
	r53RaceZone     = "xr.example.com."
	r53RaceOldValue = "198.51.100.1"
)

// awsRoute53CrossRegionBatch is the G1 Route 53 row: Route 53 is global, so
// change batches sent through us-east-1 and eu-west-1 reach one zone and must
// apply in one serial order. Every batch of a round deletes the same token
// record, with the value it holds before the round, and writes its own value,
// so exactly one batch wins, the token holds its value, and no losing batch
// leaves a record behind.
func awsRoute53CrossRegionBatch(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()
	clients := []*route53.Client{
		route53.NewFromConfig(awsConfig(inst, "us-east-1", fakeAWSKey)),
		route53.NewFromConfig(awsConfig(inst, "eu-west-1", fakeAWSKey)),
	}

	zone, err := clients[0].CreateHostedZone(ctx, &route53.CreateHostedZoneInput{
		Name: aws.String(r53RaceZone), CallerReference: aws.String("g1-cross-region-batch"),
	})
	if err != nil {
		return fmt.Errorf("CreateHostedZone: %w", err)
	}

	zoneID := aws.ToString(zone.HostedZone.Id)

	for round := range r53RaceRounds {
		if err := r53RaceRound(ctx, clients, zoneID, round); err != nil {
			return err
		}
	}

	return nil
}

// r53RaceRound creates the round's token, sends every client's batches at
// once and checks the zone holds one serial outcome.
func r53RaceRound(ctx context.Context, clients []*route53.Client, zoneID string, round int) error {
	token := fmt.Sprintf("token-%d.%s", round, r53RaceZone)

	if _, err := clients[0].ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch:  &r53types.ChangeBatch{Changes: []r53types.Change{r53Change(r53types.ChangeActionCreate, token, r53RaceOldValue)}},
	}); err != nil {
		return fmt.Errorf("create %s: %w", token, err)
	}

	errs := make([][]error, len(clients))
	start := make(chan struct{})

	var wg sync.WaitGroup

	for c, client := range clients {
		errs[c] = make([]error, r53RaceBatches)

		for b := range r53RaceBatches {
			wg.Go(func() {
				<-start

				_, errs[c][b] = client.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
					HostedZoneId: aws.String(zoneID),
					ChangeBatch:  &r53types.ChangeBatch{Changes: r53RaceBatch(token, round, c, b)},
				})
			})
		}
	}

	close(start)
	wg.Wait()

	return r53CheckRound(ctx, clients[0], zoneID, token, round, errs)
}

// r53RaceBatch creates the batch's filler records, then deletes the token
// with its old value and creates it with the batch's own value.
func r53RaceBatch(token string, round, client, batch int) []r53types.Change {
	changes := make([]r53types.Change, 0, r53RaceFillers+2)

	for f := range r53RaceFillers {
		changes = append(changes, r53Change(r53types.ChangeActionCreate, r53RaceFiller(round, client, batch, f), "192.0.2.10"))
	}

	return append(changes,
		r53Change(r53types.ChangeActionDelete, token, r53RaceOldValue),
		r53Change(r53types.ChangeActionCreate, token, r53RaceValue(client, batch)))
}

func r53RaceFiller(round, client, batch, f int) string {
	return fmt.Sprintf("r%d-c%d-b%d-f%d.%s", round, client, batch, f, r53RaceZone)
}

func r53RaceValue(client, batch int) string {
	return fmt.Sprintf("203.0.%d.%d", 113+client, batch+1)
}

func r53Change(action r53types.ChangeAction, name, value string) r53types.Change {
	return r53types.Change{Action: action, ResourceRecordSet: &r53types.ResourceRecordSet{
		Name: aws.String(name), Type: r53types.RRTypeA, TTL: aws.Int64(60),
		ResourceRecords: []r53types.ResourceRecord{{Value: aws.String(value)}},
	}}
}

// r53CheckRound checks one batch won, the token holds the winner's value,
// the winner's fillers exist, no loser left a filler behind, and every loser
// was refused with InvalidChangeBatch.
func r53CheckRound(ctx context.Context, client *route53.Client, zoneID, token string, round int, errs [][]error) error {
	values, err := r53Values(ctx, client, zoneID)
	if err != nil {
		return err
	}

	var winners [][2]int

	for c := range errs {
		for b, berr := range errs[c] {
			if berr == nil {
				winners = append(winners, [2]int{c, b})
			}
		}
	}

	switch {
	case len(winners) == 0:
		return fmt.Errorf("%w: round %d: no batch applied", errUnexpected, round)
	case len(winners) > 1:
		return fmt.Errorf("%w: round %d: %d batches applied against one token value, so a lost record", errUnexpected, round, len(winners))
	}

	won := winners[0]
	if got, want := values[token], r53RaceValue(won[0], won[1]); got != want {
		return fmt.Errorf("%w: round %d: token holds %q, want the winner's %q: lost record", errUnexpected, round, got, want)
	}

	return r53CheckBatches(values, round, won, errs)
}

// r53CheckBatches checks the fillers of every batch and the losers' errors.
func r53CheckBatches(values map[string]string, round int, won [2]int, errs [][]error) error {
	for c := range errs {
		for b, berr := range errs[c] {
			winner := c == won[0] && b == won[1]

			for f := range r53RaceFillers {
				_, present := values[r53RaceFiller(round, c, b, f)]

				switch {
				case winner && !present:
					return fmt.Errorf("%w: round %d: the winning batch lost its filler %d: lost record", errUnexpected, round, f)
				case !winner && present:
					return fmt.Errorf("%w: round %d: refused batch c%d-b%d left filler %d: partial batch", errUnexpected, round, c, b, f)
				}
			}

			if !winner && apiCodeOf(berr) != "InvalidChangeBatch" {
				return fmt.Errorf("%w: round %d: batch c%d-b%d refused with %v, want InvalidChangeBatch", errUnexpected, round, c, b, berr)
			}
		}
	}

	return nil
}

// r53Values lists every A record of the zone as name to first value.
func r53Values(ctx context.Context, client *route53.Client, zoneID string) (map[string]string, error) {
	values := map[string]string{}

	pager := route53.NewListResourceRecordSetsPaginator(client, &route53.ListResourceRecordSetsInput{HostedZoneId: aws.String(zoneID)})
	for pager.HasMorePages() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("ListResourceRecordSets: %w", err)
		}

		for _, rr := range page.ResourceRecordSets {
			if rr.Type == r53types.RRTypeA && len(rr.ResourceRecords) > 0 {
				values[aws.ToString(rr.Name)] = aws.ToString(rr.ResourceRecords[0].Value)
			}
		}
	}

	return values, nil
}

// Two subscriptions passed with --azure-subscription.
const (
	scopeSubA = "aaaaaaaa-0000-0000-0000-000000000001"
	scopeSubB = "bbbbbbbb-0000-0000-0000-000000000002"
)

// azureSubscriptionScope is G22: a resource group made in subscription A is
// not read or listed in subscription B.
func azureSubscriptionScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, sub := range []string{scopeSubA, scopeSubB} {
		if err := ensureAzureSubscription(ctx, inst, sub); err != nil {
			return err
		}
	}

	rgA, err := armresources.NewResourceGroupsClient(scopeSubA, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	rgB, err := armresources.NewResourceGroupsClient(scopeSubB, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	if _, err := rgA.CreateOrUpdate(ctx, "rg-g22", armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil); err != nil {
		return fmt.Errorf("create in A: %w", err)
	}

	if _, err := rgA.Get(ctx, "rg-g22", nil); err != nil {
		return fmt.Errorf("get in A: %w", err)
	}

	_, err = rgB.Get(ctx, "rg-g22", nil)
	if err := wantAPIError("get in B", err, http.StatusNotFound, "ResourceGroupNotFound"); err != nil {
		return err
	}

	for pager := rgB.NewListPager(nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list in B: %w", err)
		}

		for _, g := range page.Value {
			if g.Name != nil && *g.Name == "rg-g22" {
				return fmt.Errorf("%w: subscription B lists rg-g22", errUnexpected)
			}
		}
	}

	return nil
}

// azureUnknownSubscription is G22b: a resource group create in a subscription
// that serve was not started with is refused.
func azureUnknownSubscription(t *testing.T, inst *servetest.Instance) error {
	const unknown = "dddddddd-0000-0000-0000-000000000004"

	groups, err := armresources.NewResourceGroupsClient(unknown, sdkconfig.AzureCredential(), azureOpts(inst))
	if err != nil {
		return err
	}

	var raw *http.Response

	_, err = groups.CreateOrUpdate(policy.WithCaptureResponse(t.Context(), &raw), "rg-g22b",
		armresources.ResourceGroup{Location: to.Ptr("eastus")}, nil)
	if err == nil {
		return fmt.Errorf("%w: create in an unknown subscription answered %d", errUnexpected, raw.StatusCode)
	}

	return wantAPIError("create in an unknown subscription", err, http.StatusNotFound, "SubscriptionNotFound")
}

// gcpProjectScope is G23: a network made in project p1 is not read or listed
// in project p2.
func gcpProjectScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	for _, p := range []string{"g23-p1", "g23-p2"} {
		if err := sdkconfig.EnsureGCPProject(ctx, gcpOpts(inst, ""), p); err != nil {
			return err
		}
	}

	svc, err := gcpcompute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return err
	}

	if err := gcpInsertNetwork(ctx, svc, "g23-p1", "g23-net"); err != nil {
		return err
	}

	if _, err := svc.Networks.Get("g23-p1", "g23-net").Context(ctx).Do(); err != nil {
		return fmt.Errorf("get in p1: %w", err)
	}

	_, err = svc.Networks.Get("g23-p2", "g23-net").Context(ctx).Do()
	if err := wantAPIError("get in p2", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	list, err := svc.Networks.List("g23-p2").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list in p2: %w", err)
	}

	for _, n := range list.Items {
		if n.Name == "g23-net" {
			return fmt.Errorf("%w: project p2 lists g23-net", errUnexpected)
		}
	}

	return nil
}

// gcpDefaultRules are the firewall rules of a new default network, as
// "priority sources rules" (cloud.google.com/firewall/docs/firewalls#more_rules_default_vpc).
func gcpDefaultRules() map[string]string {
	return map[string]string{
		"default-allow-internal": "65534 10.128.0.0/9 icmp tcp:0-65535 udp:0-65535",
		"default-allow-ssh":      "65534 0.0.0.0/0 tcp:22",
		"default-allow-rdp":      "65534 0.0.0.0/0 tcp:3389",
		"default-allow-icmp":     "65534 0.0.0.0/0 icmp",
	}
}

// gcpDefaultNetwork is W11: a new project has the auto mode network "default"
// with a subnetwork per region and four firewall rules, and an instance that
// names no network attaches to it.
func gcpDefaultNetwork(t *testing.T, inst *servetest.Instance) error {
	const project = "w11-project"

	ctx := t.Context()

	if err := gcpEnsureProject(ctx, inst, project); err != nil {
		return err
	}

	svc, err := gcpcompute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return err
	}

	nets, err := svc.Networks.List(project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list networks: %w", err)
	}

	if len(nets.Items) != 1 || nets.Items[0].Name != "default" || !nets.Items[0].AutoCreateSubnetworks {
		return fmt.Errorf(`%w: network "default" not found in a new project, networks = %+v`, errUnexpected, nets.Items)
	}

	if err := gcpCheckDefaultSubnets(ctx, svc, project); err != nil {
		return err
	}

	if err := gcpCheckDefaultRules(ctx, svc, project); err != nil {
		return err
	}

	if err := gcpInsertVM(ctx, svc, project, &gcpcompute.Instance{Name: "w11-vm"}); err != nil {
		return err
	}

	vm, err := svc.Instances.Get(project, gcpZone, "w11-vm").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("get instance: %w", err)
	}

	if len(vm.NetworkInterfaces) != 1 || !strings.HasSuffix(vm.NetworkInterfaces[0].Network, project+"/global/networks/default") ||
		!strings.HasSuffix(vm.NetworkInterfaces[0].Subnetwork, "/regions/us-central1/subnetworks/default") {
		return fmt.Errorf("%w: interfaces of an instance with no network = %+v", errUnexpected, vm.NetworkInterfaces)
	}

	return nil
}

// gcpCheckDefaultSubnets wants one subnetwork "default" in each region, two of
// them with the documented range.
func gcpCheckDefaultSubnets(ctx context.Context, svc *gcpcompute.Service, project string) error {
	list, err := svc.Subnetworks.AggregatedList(project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list subnetworks: %w", err)
	}

	ranges := map[string]string{}

	for scope, items := range list.Items {
		for _, s := range items.Subnetworks {
			if s.Name != "default" {
				return fmt.Errorf("%w: subnetwork %s in %s of a new project", errUnexpected, s.Name, scope)
			}

			ranges[scope] = s.IpCidrRange
		}
	}

	if len(ranges) < 40 || ranges["regions/us-central1"] != "10.128.0.0/20" || ranges["regions/europe-west1"] != "10.132.0.0/20" {
		return fmt.Errorf("%w: default subnetworks = %v", errUnexpected, ranges)
	}

	return nil
}

func gcpCheckDefaultRules(ctx context.Context, svc *gcpcompute.Service, project string) error {
	list, err := svc.Firewalls.List(project).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("list firewalls: %w", err)
	}

	got := map[string]string{}

	for _, f := range list.Items {
		if f.Direction != "INGRESS" || !strings.HasSuffix(f.Network, project+"/global/networks/default") {
			return fmt.Errorf("%w: rule %s = %s on %s", errUnexpected, f.Name, f.Direction, f.Network)
		}

		allowed := make([]string, 0, len(f.Allowed))
		for _, a := range f.Allowed {
			allowed = append(allowed, strings.TrimSuffix(a.IPProtocol+":"+strings.Join(a.Ports, ","), ":"))
		}

		slices.Sort(allowed)
		got[f.Name] = fmt.Sprintf("%d %s %s", f.Priority, strings.Join(f.SourceRanges, ","), strings.Join(allowed, " "))
	}

	if want := gcpDefaultRules(); !maps.Equal(got, want) {
		return fmt.Errorf("%w: default firewall rules = %v, want %v", errUnexpected, got, want)
	}

	return nil
}

// gcpExplicitNetwork reads back the network, tags and service account an
// instance was created with.
func gcpExplicitNetwork(t *testing.T, inst *servetest.Instance) error {
	const project, email = "w11-explicit", "app@w11-explicit.iam.gserviceaccount.com"

	ctx := t.Context()

	if err := gcpEnsureProject(ctx, inst, project); err != nil {
		return err
	}

	svc, err := gcpcompute.NewService(ctx, sdkconfig.GCP(inst.URL[servetest.GCP]+"/compute/v1/", nil, "")...)
	if err != nil {
		return err
	}

	if err := gcpInsertNetwork(ctx, svc, project, "w11-net"); err != nil {
		return err
	}

	op, err := svc.Subnetworks.Insert(project, gcpRegion, &gcpcompute.Subnetwork{
		Name: "w11-subnet", Network: "global/networks/w11-net", IpCidrRange: "10.7.0.0/24",
	}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert subnetwork: %w", err)
	}

	if _, err := svc.RegionOperations.Wait(project, gcpRegion, op.Name).Context(ctx).Do(); err != nil {
		return fmt.Errorf("wait for the subnetwork: %w", err)
	}

	scope := "https://www.googleapis.com/auth/cloud-platform"

	if err := gcpInsertVM(ctx, svc, project, &gcpcompute.Instance{
		Name: "w11-vm",
		NetworkInterfaces: []*gcpcompute.NetworkInterface{{
			Network: "global/networks/w11-net", Subnetwork: "regions/" + gcpRegion + "/subnetworks/w11-subnet",
		}},
		Tags:            &gcpcompute.Tags{Items: []string{"web", "db"}},
		ServiceAccounts: []*gcpcompute.ServiceAccount{{Email: email, Scopes: []string{scope}}},
	}); err != nil {
		return err
	}

	vm, err := svc.Instances.Get(project, gcpZone, "w11-vm").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("get instance: %w", err)
	}

	if len(vm.NetworkInterfaces) != 1 || !strings.HasSuffix(vm.NetworkInterfaces[0].Network, project+"/global/networks/w11-net") ||
		!strings.HasPrefix(vm.NetworkInterfaces[0].NetworkIP, "10.7.0.") {
		return fmt.Errorf("%w: interfaces = %+v", errUnexpected, vm.NetworkInterfaces)
	}

	if vm.Tags == nil || !slices.Equal(vm.Tags.Items, []string{"web", "db"}) {
		return fmt.Errorf("%w: tags = %+v", errUnexpected, vm.Tags)
	}

	if len(vm.ServiceAccounts) != 1 || vm.ServiceAccounts[0].Email != email || !slices.Equal(vm.ServiceAccounts[0].Scopes, []string{scope}) {
		return fmt.Errorf("%w: service accounts = %+v", errUnexpected, vm.ServiceAccounts)
	}

	return nil
}

// gcpInsertNetwork creates a custom-mode network and waits for its global
// operation.
func gcpInsertNetwork(ctx context.Context, svc *gcpcompute.Service, project, name string) error {
	op, err := svc.Networks.Insert(project, &gcpcompute.Network{Name: name, AutoCreateSubnetworks: false,
		ForceSendFields: []string{"AutoCreateSubnetworks"}}).Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("insert network %s in %s: %w", name, project, err)
	}

	for op.Status != "DONE" {
		if op, err = svc.GlobalOperations.Wait(project, op.Name).Context(ctx).Do(); err != nil {
			return fmt.Errorf("wait for %s: %w", name, err)
		}
	}

	if op.Error != nil && len(op.Error.Errors) > 0 {
		return fmt.Errorf("%w: insert network %s: %s", errUnexpected, name, op.Error.Errors[0].Message)
	}

	return nil
}

// ociCompartmentScope is G24: a VCN is listed only in its own compartment.
func ociCompartmentScope(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	idc, vn, err := ociClients(inst)
	if err != nil {
		return err
	}

	comp := func(name string) (string, error) {
		out, err := idc.CreateCompartment(ctx, identity.CreateCompartmentRequest{CreateCompartmentDetails: identity.CreateCompartmentDetails{
			CompartmentId: common.String(config.DefaultTenancyOCID), Name: common.String(name), Description: common.String(name),
		}})
		if err != nil {
			return "", fmt.Errorf("CreateCompartment %s: %w", name, err)
		}

		return *out.Id, nil
	}

	c1, err := comp("g24-c1")
	if err != nil {
		return err
	}

	c2, err := comp("g24-c2")
	if err != nil {
		return err
	}

	vcn, err := vn.CreateVcn(ctx, core.CreateVcnRequest{CreateVcnDetails: core.CreateVcnDetails{
		CompartmentId: common.String(c1), CidrBlock: common.String("10.30.0.0/16"), DisplayName: common.String("g24-vcn"),
	}})
	if err != nil {
		return fmt.Errorf("CreateVcn: %w", err)
	}

	listed := func(compartment string) (bool, error) {
		out, err := vn.ListVcns(ctx, core.ListVcnsRequest{CompartmentId: common.String(compartment)})
		if err != nil {
			return false, fmt.Errorf("ListVcns: %w", err)
		}

		return slices.ContainsFunc(out.Items, func(v core.Vcn) bool { return *v.Id == *vcn.Id }), nil
	}

	if in1, err := listed(c1); err != nil || !in1 {
		return fmt.Errorf("%w: compartment 1 does not list the VCN (%v)", errUnexpected, err)
	}

	if in2, err := listed(c2); err != nil || in2 {
		return fmt.Errorf("%w: compartment 2 lists the VCN of compartment 1 (%v)", errUnexpected, err)
	}

	return nil
}

// ociClients are oci-go-sdk identity and virtual network clients for the OCI
// listener.
func ociClients(inst *servetest.Instance) (identity.IdentityClient, core.VirtualNetworkClient, error) {
	p, err := ociProvider()
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	idc, err := identity.NewIdentityClientWithConfigurationProvider(p)
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	idc.Host = inst.URL[servetest.OCI]

	vn, err := core.NewVirtualNetworkClientWithConfigurationProvider(p)
	if err != nil {
		return identity.IdentityClient{}, core.VirtualNetworkClient{}, err
	}

	vn.Host = inst.URL[servetest.OCI]

	return idc, vn, nil
}

// Names of the extension resources the Azure extension rows attach.
const (
	extLock = "ext-lock"
	extDiag = "ext-diag"
	// extPartner is a diagnostic setting destination the server does not look
	// up, so the setting needs no workspace or storage account.
	extPartner = "/subscriptions/" + azureSub + "/resourceGroups/rg-ext/providers/Microsoft.Datadog/monitors/m1"
)

// azureExtensions are the clients of the extension resources a resource
// carries: management locks, tags at scope and diagnostic settings.
type azureExtensions struct {
	*azureClients
	locks *armlocks.ManagementLocksClient
	tags  *armresources.TagsClient
	diags *armmonitor.DiagnosticSettingsClient
	moves *armresources.Client
}

func newAzureExtensions(ctx context.Context, inst *servetest.Instance) (*azureExtensions, error) {
	c, err := newAzureClients(ctx, inst)
	if err != nil {
		return nil, err
	}

	cred, opts := sdkconfig.AzureCredential(), azureOpts(inst)
	e := &azureExtensions{azureClients: c}

	if e.locks, err = armlocks.NewManagementLocksClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if e.tags, err = armresources.NewTagsClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	if e.diags, err = armmonitor.NewDiagnosticSettingsClient(cred, opts); err != nil {
		return nil, err
	}

	if e.moves, err = armresources.NewClient(azureSub, cred, opts); err != nil {
		return nil, err
	}

	return e, nil
}

// armID is the ARM id of a resource in the default subscription.
func armID(rg, typ, name string) string {
	return "/subscriptions/" + azureSub + "/resourceGroups/" + rg + "/providers/" + typ + "/" + name
}

// scope is id as the SDK scope parameters take it, without the leading slash.
func scope(id string) string { return strings.TrimPrefix(id, "/") }

// attach puts a CanNotDelete lock, the tag ext=tag through the tags API and a
// diagnostic setting on the resource id.
func (e *azureExtensions) attach(ctx context.Context, id string, diag bool) error {
	if _, err := e.locks.CreateOrUpdateByScope(ctx, scope(id), extLock, armlocks.ManagementLockObject{
		Properties: &armlocks.ManagementLockProperties{Level: to.Ptr(armlocks.LockLevelCanNotDelete)},
	}, nil); err != nil {
		return fmt.Errorf("create lock: %w", err)
	}

	if _, err := e.tags.CreateOrUpdateAtScope(ctx, scope(id), armresources.TagsResource{
		Properties: &armresources.Tags{Tags: map[string]*string{"ext": to.Ptr("tag")}},
	}, nil); err != nil {
		return fmt.Errorf("put scope tags: %w", err)
	}

	if !diag {
		return nil
	}

	if _, err := e.diags.CreateOrUpdate(ctx, scope(id), extDiag, armmonitor.DiagnosticSettingsResource{
		Properties: &armmonitor.DiagnosticSettings{MarketplacePartnerID: to.Ptr(extPartner)},
	}, nil); err != nil {
		return fmt.Errorf("create diagnostic setting: %w", err)
	}

	return nil
}

// scopeTags reads the tags at id through the tags API.
func (e *azureExtensions) scopeTags(ctx context.Context, id string) (map[string]string, error) {
	out, err := e.tags.GetAtScope(ctx, scope(id), nil)
	if err != nil {
		return nil, err
	}

	tags := map[string]string{}

	if out.Properties != nil {
		for k, v := range out.Properties.Tags {
			tags[k] = aws.ToString(v)
		}
	}

	return tags, nil
}

// lockNames lists the names of the locks at id.
func (e *azureExtensions) lockNames(ctx context.Context, id string) ([]string, error) {
	var names []string

	for pager := e.locks.NewListByScopePager(scope(id), nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		for _, l := range page.Value {
			names = append(names, aws.ToString(l.Name))
		}
	}

	return names, nil
}

// azureMoveWithExtensions is a WS3 row: moving a storage account to another
// resource group carries its lock, its scope tags and its diagnostic setting
// to the new id, and none stays at the old one.
func azureMoveWithExtensions(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	e, err := newAzureExtensions(ctx, inst)
	if err != nil {
		return err
	}

	const src, dst, acct = "rg-ws3-move-src", "rg-ws3-move-dst", "ws3moveacct"

	for _, rg := range []string{src, dst} {
		if err := e.group(ctx, rg); err != nil {
			return err
		}
	}

	if err := e.storageAccount(ctx, src, acct); err != nil {
		return fmt.Errorf("create storage account: %w", err)
	}

	oldID, newID := armID(src, "Microsoft.Storage/storageAccounts", acct), armID(dst, "Microsoft.Storage/storageAccounts", acct)

	if err := e.attach(ctx, oldID, true); err != nil {
		return err
	}

	poller, err := e.moves.BeginMoveResources(ctx, src, armresources.MoveInfo{
		Resources: []*string{to.Ptr(oldID)}, TargetResourceGroup: to.Ptr("/subscriptions/" + azureSub + "/resourceGroups/" + dst),
	}, nil)
	if err != nil {
		return fmt.Errorf("MoveResources: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 100 * time.Millisecond}); err != nil {
		return fmt.Errorf("MoveResources poll: %w", err)
	}

	if _, err := e.locks.GetByScope(ctx, scope(newID), extLock, nil); err != nil {
		return fmt.Errorf("lock at the new id: %w", err)
	}

	if tags, err := e.scopeTags(ctx, newID); err != nil || tags["ext"] != "tag" {
		return fmt.Errorf("%w: scope tags at the new id = %v, %v", errUnexpected, tags, err)
	}

	if _, err := e.diags.Get(ctx, scope(newID), extDiag, nil); err != nil {
		return fmt.Errorf("diagnostic setting at the new id: %w", err)
	}

	_, err = e.locks.GetByScope(ctx, scope(oldID), extLock, nil)
	if err := wantAPIError("lock at the old id", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	_, err = e.diags.Get(ctx, scope(oldID), extDiag, nil)

	return wantAPIError("diagnostic setting at the old id", err, http.StatusNotFound, "")
}

// azureDeleteRemovesExtensions is a WS3 row: a VNet with a CanNotDelete lock
// refuses deletion; once the lock is removed the VNet deletes, and a VNet
// created again under the same name has no locks and no scope tags.
func azureDeleteRemovesExtensions(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	e, err := newAzureExtensions(ctx, inst)
	if err != nil {
		return err
	}

	const rg, vnet = "rg-ws3-delete", "ws3-delete-vnet"

	if err := e.group(ctx, rg); err != nil {
		return err
	}

	if err := e.vnet(ctx, rg, vnet); err != nil {
		return fmt.Errorf("create vnet: %w", err)
	}

	id := armID(rg, "Microsoft.Network/virtualNetworks", vnet)

	if err := e.attach(ctx, id, false); err != nil {
		return err
	}

	_, err = e.vnets.BeginDelete(ctx, rg, vnet, nil)
	if err := wantAPIError("delete the locked vnet", err, http.StatusConflict, "ScopeLocked"); err != nil {
		return err
	}

	if _, err := e.locks.DeleteByScope(ctx, scope(id), extLock, nil); err != nil {
		return fmt.Errorf("delete lock: %w", err)
	}

	poller, err := e.vnets.BeginDelete(ctx, rg, vnet, nil)
	if err != nil {
		return fmt.Errorf("delete vnet: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, &runtime.PollUntilDoneOptions{Frequency: 100 * time.Millisecond}); err != nil {
		return fmt.Errorf("delete vnet poll: %w", err)
	}

	_, err = e.tags.GetAtScope(ctx, scope(id), nil)
	if err := wantAPIError("scope tags of the deleted vnet", err, http.StatusNotFound, ""); err != nil {
		return err
	}

	if err := e.vnet(ctx, rg, vnet); err != nil {
		return fmt.Errorf("create the vnet again: %w", err)
	}

	if names, err := e.lockNames(ctx, id); err != nil || len(names) != 0 {
		return fmt.Errorf("%w: locks of the new vnet = %v, %v", errUnexpected, names, err)
	}

	if tags, err := e.scopeTags(ctx, id); err != nil || len(tags) != 0 {
		return fmt.Errorf("%w: scope tags of the new vnet = %v, %v", errUnexpected, tags, err)
	}

	return nil
}

// azureTagsAPIPatch is a WS3 row: TagsClient.UpdateAtScope merges, deletes and
// replaces the tags of a VNet, and the VNet reads them back.
func azureTagsAPIPatch(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	e, err := newAzureExtensions(ctx, inst)
	if err != nil {
		return err
	}

	const rg, vnet = "rg-ws3-tags", "ws3-tags-vnet"

	if err := e.group(ctx, rg); err != nil {
		return err
	}

	poller, err := e.vnets.BeginCreateOrUpdate(ctx, rg, vnet, armnetwork.VirtualNetwork{
		Location: to.Ptr("eastus"),
		Tags:     map[string]*string{"env": to.Ptr("a")},
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.41.0.0/16")}},
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("create vnet: %w", err)
	}

	if _, err := poller.PollUntilDone(ctx, nil); err != nil {
		return fmt.Errorf("create vnet poll: %w", err)
	}

	id := armID(rg, "Microsoft.Network/virtualNetworks", vnet)

	for _, step := range []struct {
		op   armresources.TagsPatchOperation
		tags map[string]string
		want map[string]string
	}{
		{armresources.TagsPatchOperationMerge, map[string]string{"team": "b"}, map[string]string{"env": "a", "team": "b"}},
		{armresources.TagsPatchOperationDelete, map[string]string{"env": "a"}, map[string]string{"team": "b"}},
		{armresources.TagsPatchOperationReplace, map[string]string{"only": "c"}, map[string]string{"only": "c"}},
	} {
		patch := armresources.TagsPatchResource{Operation: to.Ptr(step.op), Properties: &armresources.Tags{Tags: map[string]*string{}}}
		for k, v := range step.tags {
			patch.Properties.Tags[k] = to.Ptr(v)
		}

		if _, err := e.tags.UpdateAtScope(ctx, scope(id), patch, nil); err != nil {
			return fmt.Errorf("UpdateAtScope %s: %w", step.op, err)
		}

		got, err := e.vnets.Get(ctx, rg, vnet, nil)
		if err != nil {
			return fmt.Errorf("get vnet after %s: %w", step.op, err)
		}

		tags := map[string]string{}
		for k, v := range got.Tags {
			tags[k] = aws.ToString(v)
		}

		if !maps.Equal(tags, step.want) {
			return fmt.Errorf("%w: vnet tags after %s = %v, want %v", errUnexpected, step.op, tags, step.want)
		}
	}

	return nil
}

// dbxWorkspaceComputeIsolation is G25b: a cluster, an instance pool and a job
// made in one Databricks workspace are not listed or read in another, and a
// workspace host nobody has is 404. It stops at the first leak.
func dbxWorkspaceComputeIsolation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ws, err := dbxTwoWorkspaces(ctx, inst, "g25b")
	if err != nil {
		return err
	}

	for _, check := range []func(ctx context.Context, one, two *databricks.WorkspaceClient) error{
		dbxClusterIsolation, dbxPoolIsolation, dbxJobIsolation,
	} {
		if err := check(ctx, ws[0], ws[1]); err != nil {
			return err
		}
	}

	nobody, err := databricksClient(inst, "adb-1.1.azuredatabricks.net")
	if err != nil {
		return err
	}

	_, err = nobody.Clusters.ListAll(ctx, compute.ListClustersRequest{})

	return wantAPIError("list clusters of an unknown workspace", err, http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
}

// dbxTwoWorkspaces makes the workspaces <prefix>-one and <prefix>-two and
// returns a client of each, through its own host.
func dbxTwoWorkspaces(ctx context.Context, inst *servetest.Instance, prefix string) ([2]*databricks.WorkspaceClient, error) {
	var ws [2]*databricks.WorkspaceClient

	for i, name := range []string{prefix + "-one", prefix + "-two"} {
		host, err := dbxWorkspaceHost(ctx, inst, name)
		if err != nil {
			return ws, err
		}

		if ws[i], err = databricksClient(inst, host); err != nil {
			return ws, err
		}
	}

	return ws, nil
}

func dbxClusterIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	made, err := one.Clusters.Create(ctx, compute.CreateCluster{
		ClusterName: "g25b", SparkVersion: "15.4.x-scala2.12", NodeTypeId: "Standard_DS3_v2", NumWorkers: 1,
	})
	if err != nil {
		return fmt.Errorf("create a cluster: %w", err)
	}

	if _, err := one.Clusters.GetByClusterId(ctx, made.ClusterId); err != nil {
		return fmt.Errorf("read the cluster in its workspace: %w", err)
	}

	list, err := two.Clusters.ListAll(ctx, compute.ListClustersRequest{})

	return dbxHidden("cluster", len(list), err, func() error {
		_, err := two.Clusters.GetByClusterId(ctx, made.ClusterId)
		return err
	})
}

func dbxPoolIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	made, err := one.InstancePools.Create(ctx, compute.CreateInstancePool{InstancePoolName: "g25b", NodeTypeId: "Standard_DS3_v2"})
	if err != nil {
		return fmt.Errorf("create an instance pool: %w", err)
	}

	if _, err := one.InstancePools.GetByInstancePoolId(ctx, made.InstancePoolId); err != nil {
		return fmt.Errorf("read the instance pool in its workspace: %w", err)
	}

	list, err := two.InstancePools.ListAll(ctx)

	return dbxHidden("instance pool", len(list), err, func() error {
		_, err := two.InstancePools.GetByInstancePoolId(ctx, made.InstancePoolId)
		return err
	})
}

func dbxJobIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	made, err := one.Jobs.Create(ctx, jobs.CreateJob{Name: "g25b"})
	if err != nil {
		return fmt.Errorf("create a job: %w", err)
	}

	if _, err := one.Jobs.GetByJobId(ctx, made.JobId); err != nil {
		return fmt.Errorf("read the job in its workspace: %w", err)
	}

	list, err := two.Jobs.ListAll(ctx, jobs.ListJobsRequest{})

	return dbxHidden("job", len(list), err, func() error {
		_, err := two.Jobs.GetByJobId(ctx, made.JobId)
		return err
	})
}

// dbxHidden checks that the other workspace listed no object of a kind and
// that reading the one made elsewhere is 404.
func dbxHidden(kind string, listed int, listErr error, read func() error) error {
	if listErr != nil {
		return fmt.Errorf("list in the other workspace: %w", listErr)
	}

	if listed != 0 {
		return fmt.Errorf("%w: %s visible in the other workspace's list", errUnexpected, kind)
	}

	return wantAPIError(kind+" visible in the other workspace", read(), http.StatusNotFound, "RESOURCE_DOES_NOT_EXIST")
}

const g26Group = "g26-rg"

// g26Host is the query host of a cluster in the rows' region.
func g26Host(cluster string) string { return cluster + "." + azLocation + ".kusto.windows.net" }

// azKustoClusterIsolation is G26b: a table of one cluster does not exist on
// another cluster, and the host of no cluster is 404 and keeps nothing.
func azKustoClusterIsolation(t *testing.T, inst *servetest.Instance) error {
	const one, two, nobody, database = "g26bone", "g26btwo", "g26bnobody", "db"

	ctx := t.Context()

	for _, cluster := range []string{one, two} {
		if _, err := azKustoDatabase(ctx, &servetest.Env{Inst: inst}, g26Group, cluster, database); err != nil {
			return fmt.Errorf("create cluster %s: %w", cluster, err)
		}
	}

	create := func(cluster string) error {
		_, err := azKustoMgmt(ctx, inst, g26Host(cluster), database, ".create table Events (id:long)")
		return err
	}

	if err := create(one); err != nil {
		return fmt.Errorf("create a table: %w", err)
	}

	tables, err := azKustoMgmt(ctx, inst, g26Host(two), database, ".show tables")
	if err != nil {
		return fmt.Errorf("list the tables of the other cluster: %w", err)
	}

	if len(tables) != 0 {
		return fmt.Errorf("%w: table visible on the other cluster: %v", errUnexpected, tables)
	}

	if err := create(nobody); err != nil {
		return wantKustoError("create a table on the host of no cluster", err, http.StatusNotFound, "EntityNotFound")
	}

	tables, err = azKustoMgmt(ctx, inst, g26Host(nobody), database, ".show tables")
	if err != nil {
		return fmt.Errorf("list the tables of no cluster: %w", err)
	}

	return fmt.Errorf("%w: table visible on the host of no cluster: %v", errUnexpected, tables)
}

// azKustoUnknownDatabase is G26c: a query and a .create table on a database
// that does not exist are refused, and a database made again after its delete
// is empty. It names every part that fails.
func azKustoUnknownDatabase(t *testing.T, inst *servetest.Instance) error {
	const cluster, database = "g26c", "db"

	ctx := t.Context()
	env := &servetest.Env{Inst: inst}
	host := g26Host(cluster)

	if _, err := azKustoDatabase(ctx, env, g26Group, cluster, database); err != nil {
		return err
	}

	accepted, err := azKustoAcceptsUnknown(ctx, inst, host)
	if err != nil {
		return err
	}

	if _, err := azKustoMgmt(ctx, inst, host, database, ".create table Events (id:long)"); err != nil {
		return fmt.Errorf("create a table: %w", err)
	}

	if err := azKustoDropDatabase(ctx, inst, cluster, database); err != nil {
		return fmt.Errorf("delete the database: %w", err)
	}

	if _, err := azKustoDatabase(ctx, env, g26Group, cluster, database); err != nil {
		return fmt.Errorf("create the database again: %w", err)
	}

	tables, err := azKustoMgmt(ctx, inst, host, database, ".show tables")
	if err != nil {
		return fmt.Errorf("list the tables of the new database: %w", err)
	}

	var failed []string
	if accepted {
		failed = append(failed, "unknown database accepted")
	}

	if len(tables) != 0 {
		failed = append(failed, "tables survived recreate")
	}

	if len(failed) != 0 {
		return fmt.Errorf("%w: %s", errUnexpected, strings.Join(failed, ", "))
	}

	return nil
}

// azKustoAcceptsUnknown reports whether .create table works on a database that
// does not exist. When it is refused, a query must be refused too, both with
// the error Kusto has for it.
func azKustoAcceptsUnknown(ctx context.Context, inst *servetest.Instance, host string) (bool, error) {
	const missing = "nodb"

	_, err := azKustoMgmt(ctx, inst, host, missing, ".create table Events (id:long)")
	if err == nil {
		return true, nil
	}

	if err := wantKustoError("create a table in an unknown database", err, http.StatusBadRequest, "BadRequest_EntityNotFound"); err != nil {
		return false, err
	}

	_, err = azKustoRun(inst, host, func(c *kusto.Client) (*kusto.RowIterator, error) {
		return c.Query(ctx, missing, kql.New("Events"))
	})

	return false, wantKustoError("query an unknown database", err, http.StatusBadRequest, "BadRequest_EntityNotFound")
}

// azKustoDropDatabase deletes a database through ARM.
func azKustoDropDatabase(ctx context.Context, inst *servetest.Instance, cluster, database string) error {
	c, err := armkusto.NewDatabasesClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := c.BeginDelete(ctx, g26Group, cluster, database, nil)
	if err != nil {
		return err
	}

	_, err = p.PollUntilDone(ctx, azPollOpts())

	return err
}

// wantKustoError checks that err is the answer of a Kusto endpoint with status
// and code.
func wantKustoError(op string, err error, status int, code string) error {
	var he *kustoerrors.HttpError
	if !errors.As(err, &he) {
		return fmt.Errorf("%w: %s: %w, want %d %s", errUnexpected, op, err, status, code)
	}

	if he.StatusCode != status || !strings.Contains(he.Error(), `"`+code+`"`) {
		return fmt.Errorf("%w: %s: status %d, want %d %s: %w", errUnexpected, op, he.StatusCode, status, code, he)
	}

	return nil
}

// dbxWorkspaceSecretsIsolation is G25c: a secret scope and a token made in one
// Databricks workspace are not listed or read in another, and on a host that
// names no workspace the workspace header picks one. It stops at the first
// leak.
func dbxWorkspaceSecretsIsolation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ws, err := dbxTwoWorkspaces(ctx, inst, "g25c")
	if err != nil {
		return err
	}

	if err := dbxSecretScopeIsolation(ctx, ws[0], ws[1]); err != nil {
		return err
	}

	if err := dbxTokenIsolation(ctx, ws[0], ws[1]); err != nil {
		return err
	}

	return dbxHeaderPicksWorkspace(ctx, inst, ws[1])
}

func dbxSecretScopeIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	if err := one.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "g25c-one"}); err != nil {
		return fmt.Errorf("create a secret scope: %w", err)
	}

	if _, err := one.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: "g25c-one"}); err != nil {
		return fmt.Errorf("read the secret scope in its workspace: %w", err)
	}

	list, err := two.Secrets.ListScopesAll(ctx)

	return dbxHidden("secret scope", len(list), err, func() error {
		_, err := two.Secrets.ListSecretsAll(ctx, workspace.ListSecretsRequest{Scope: "g25c-one"})
		return err
	})
}

func dbxTokenIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	made, err := one.Tokens.Create(ctx, settings.CreateTokenRequest{Comment: "g25c"})
	if err != nil {
		return fmt.Errorf("create a token: %w", err)
	}

	list, err := two.Tokens.ListAll(ctx)

	return dbxHidden("token", len(list), err, func() error {
		return two.Tokens.DeleteByTokenId(ctx, made.TokenInfo.TokenId)
	})
}

// dbxHeaderPicksWorkspace asks on 127.0.0.1 for the scopes of the workspace
// the X-Databricks-Azure-Workspace-Resource-Id header names.
func dbxHeaderPicksWorkspace(ctx context.Context, inst *servetest.Instance, two *databricks.WorkspaceClient) error {
	if err := two.Secrets.CreateScope(ctx, workspace.CreateScope{Scope: "g25c-two"}); err != nil {
		return fmt.Errorf("create a secret scope: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, inst.URL[servetest.Azure]+"/api/2.0/secrets/scopes/list", http.NoBody)
	if err != nil {
		return err
	}

	req.Header.Set("Authorization", "Bearer "+databricksToken)
	req.Header.Set("X-Databricks-Azure-Workspace-Resource-Id",
		azGroupID(dbxGroup)+"/providers/Microsoft.Databricks/workspaces/g25c-two")

	resp, err := inst.HTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var got workspace.ListScopesResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		return fmt.Errorf("list the scopes by header: status %d: %w", resp.StatusCode, err)
	}

	if len(got.Scopes) != 1 || got.Scopes[0].Name != "g25c-two" {
		return fmt.Errorf("%w: the header names the second workspace, scopes %+v, want g25c-two", errUnexpected, got.Scopes)
	}

	return nil
}

// dbxWorkspaceFilesIsolation is G25d: a notebook directory, a DBFS file and a
// repo made in one Databricks workspace are not listed or read in another.
func dbxWorkspaceFilesIsolation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ws, err := dbxTwoWorkspaces(ctx, inst, "g25d")
	if err != nil {
		return err
	}

	for _, check := range []func(ctx context.Context, one, two *databricks.WorkspaceClient) error{
		dbxDirectoryIsolation, dbxDBFSIsolation, dbxRepoIsolation,
	} {
		if err := check(ctx, ws[0], ws[1]); err != nil {
			return err
		}
	}

	return nil
}

func dbxDirectoryIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	if err := one.Workspace.MkdirsByPath(ctx, "/g25d"); err != nil {
		return fmt.Errorf("create a directory: %w", err)
	}

	list, err := two.Workspace.ListAll(ctx, workspace.ListWorkspaceRequest{Path: "/"})

	return dbxHidden("directory", len(list), err, func() error {
		_, err := two.Workspace.GetStatusByPath(ctx, "/g25d")
		return err
	})
}

func dbxDBFSIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	if err := one.Dbfs.Put(ctx, files.Put{Path: "/g25d", Contents: "eA=="}); err != nil {
		return fmt.Errorf("create a DBFS file: %w", err)
	}

	list, err := two.Dbfs.ListAll(ctx, files.ListDbfsRequest{Path: "/"})

	return dbxHidden("DBFS file", len(list), err, func() error {
		_, err := two.Dbfs.Read(ctx, files.ReadDbfsRequest{Path: "/g25d"})
		return err
	})
}

func dbxRepoIsolation(ctx context.Context, one, two *databricks.WorkspaceClient) error {
	made, err := one.Repos.Create(ctx, workspace.CreateRepoRequest{Url: "https://github.com/example/g25d.git", Provider: "gitHub"})
	if err != nil {
		return fmt.Errorf("create a repo: %w", err)
	}

	list, err := two.Repos.ListAll(ctx, workspace.ListReposRequest{})

	return dbxHidden("repo", len(list), err, func() error {
		_, err := two.Repos.GetByRepoId(ctx, made.Id)
		return err
	})
}

// dbxWorkspaceWarehouseIsolation is G25e: a SQL warehouse made in one
// Databricks workspace is not listed or read in another.
func dbxWorkspaceWarehouseIsolation(t *testing.T, inst *servetest.Instance) error {
	ctx := t.Context()

	ws, err := dbxTwoWorkspaces(ctx, inst, "g25e")
	if err != nil {
		return err
	}

	made, err := ws[0].Warehouses.Create(ctx, sql.CreateWarehouseRequest{Name: "g25e"})
	if err != nil {
		return fmt.Errorf("create a SQL warehouse: %w", err)
	}

	list, err := ws[1].Warehouses.ListAll(ctx, sql.ListWarehousesRequest{})

	return dbxHidden("SQL warehouse", len(list), err, func() error {
		_, err := ws[1].Warehouses.GetById(ctx, made.Id)
		return err
	})
}
