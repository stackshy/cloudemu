//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-kusto-go/kusto"
	kustoerrors "github.com/Azure/azure-kusto-go/kusto/data/errors"
	"github.com/Azure/azure-kusto-go/kusto/data/table"
	"github.com/Azure/azure-kusto-go/kusto/kql"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/streaming"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"
	"github.com/Azure/azure-sdk-for-go/sdk/data/aztables"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v5"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmos/armcosmos/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventgrid/armeventgrid/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/eventhub/armeventhub"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/kusto/armkusto"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/monitor/armmonitor"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/msi/armmsi"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/network/armnetwork"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/operationalinsights/armoperationalinsights"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/servicebus/armservicebus/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sql/armsql"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/synapse/armsynapse"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// azureRows are the Azure state round-trip rows. Every row first
// makes sure its subscription exists. The Databricks data-plane rows are in
// databricksRows. The rows for data without a parent of its own (a Databricks secret scope on
// a host that names no workspace, a Kusto table) are not here.
func azureRows() []servetest.Case {
	return []servetest.Case{
		{Name: "azure/resources/group+identity", Create: azGroupIdentityCreate, Read: azGroupIdentityRead, Want: azGroupIdentityWant()},
		{
			Name: "azure/blob/container+blob", Create: azBlobCreate("rt-container"), Read: azBlobRead, Check: azBlobCheck,
			Want: azBlobWant(),
		},
		{
			Name: "azure/blob/default-cert", DefaultTLS: true,
			Create: azBlobCreate("rt-container-tls"), Read: azBlobRead, Check: azDefaultCertCheck,
			Want: azBlobWant(),
		},
		{
			Name: "azure/blob/staged-blocks", Create: azStagedCreate, Read: azStagedRead, Check: azStagedCheck,
			Want: azStagedWant(),
		},
		{Name: "azure/servicebus/namespace+queue", Create: azServiceBusCreate, Read: azServiceBusRead, Want: azServiceBusWant()},
		{Name: "azure/cosmosdb/account+db+container+document", Create: azCosmosCreate, Read: azCosmosRead, Want: azCosmosWant()},
		{Name: "azure/cosmosdb/etag", Create: azEtagCreate, Read: azEtagRead, Check: azEtagCheck, Want: azEtagWant()},
		{Name: "azure/cosmosdb/ttl", Create: azTTLCreate, Read: azTTLRead, Check: azTTLCheck, Want: azTTLWant()},
		{Name: "azure/async-operation", Create: azDiskCreate, Read: azDiskRead, Check: azDiskCheck, Want: azDiskWant()},
		{Name: "azure/rg-delete-location", Create: azGroupDeleteCreate, Read: azGroupDeleteRead, Want: azGroupDeleteWant()},
		{
			Name: "azure/eventgrid/system-topic+domain+subscription+keys", Create: azEventGridCreate, Read: azEventGridRead,
			Want: azEventGridWant(),
		},
		{Name: "azure/kusto/cluster+database", Create: azKustoCreate, Read: azKustoRead, Want: azKustoWant()},
		{Name: "azure/kusto/table", Create: azKustoTableCreate, Read: azKustoTableRead, Want: azKustoTableWant()},
		{Name: "azure/virtualmachines/network", Create: azVMNetCreate, Read: azVMNetRead, Want: azVMNetWant()},
		{Name: "azure/vnet/network+subnet", Create: azVNetCreate, Read: azVNetRead, Want: azVNetWant()},
		{Name: "azure/vnet/subnet-nsg", Create: azSubnetNSGCreate, Read: azSubnetNSGRead, Want: azSubnetNSGWant()},
		{Name: "azure/sql/server+database", Create: azSQLCreate, Read: azSQLRead, Want: azSQLWant()},
		{Name: "azure/keyvault/vault+secret", Create: azKeyVaultCreate, Read: azKeyVaultRead, Want: azKeyVaultWant()},
		{Name: "azure/monitor/metrics", Create: azMetricsCreate, Read: azMetricsRead, Check: azMetricsCheck, Want: azMetricsWant()},
		{Name: "azure/monitor/diagnostic-setting", Create: azDiagnosticCreate, Read: azDiagnosticRead, Want: azDiagnosticWant()},
		{Name: "azure/monitor/metric-alert+action-group+autoscale", Create: azAlertsCreate, Read: azAlertsRead, Want: azAlertsWant()},
		{
			Name: "azure/monitor/activity-log", Create: azActivityCreate, Read: azActivityRead, Want: azActivityWant(),
		},
		{Name: "azure/activitylog/failed-event", Create: azFailedEventCreate, Read: azFailedEventRead, Want: azFailedEventWant()},
		{Name: "azure/monitor/notification-ids", Create: azNotifyCreate, Read: azNotifyRead, Check: azNotifyCheck, Want: azNotifyWant()},
		{
			Name:   "azure/eventhub/namespace+hub+consumer-group+rules",
			Create: azEventHubCreate, Read: azEventHubRead,
			Want: azEventHubWant(),
		},
		{
			Name:   "azure/synapse/workspace+sql-pool+spark-pool+integration-runtime",
			Create: azSynapseCreate, Read: azSynapseRead,
			Want: azSynapseWant(),
		},
		{Name: "azure/synapse/msi-sql-control", Create: azSQLControlCreate, Read: azSQLControlRead, Want: azSQLControlWant()},
		{Name: "azure/synapse/firewall-rule", Create: azFirewallRuleCreate, Read: azFirewallRuleRead, Want: azFirewallRuleWant()},
		{Name: "azure/deployments/what-if", Create: azWhatIfCreate, Read: azOperationRead, Want: azWhatIfWant()},
		{Name: "azure/managedcassandra/invoke-command", Create: azInvokeCreate, Read: azOperationRead, Want: azInvokeWant()},
		{
			Name:   "azure/tablestorage/table+entity",
			Create: azTableCreate, Read: azTableRead, Check: azTableCheck,
			Want: azTableWant(),
		},
		{Name: "azure/subscriptions/seeded", Create: azSubscriptionCreate, Read: azSubscriptionRead, Want: azSubscriptionWant()},
		{Name: "azure/iam/role-definition", Create: azRoleCreate, Read: azRoleRead, Check: azRoleCheck, Want: azRoleWant()},
	}
}

const (
	azLocation = "eastus"
	azPoll     = 50 * time.Millisecond
)

func azPollOpts() *runtime.PollUntilDoneOptions {
	return &runtime.PollUntilDoneOptions{Frequency: azPoll}
}

func azGroupID(rg string) string {
	return "/subscriptions/" + azureSubscription + "/resourceGroups/" + rg
}

// azGroup creates resource group rg after making sure the subscription
// exists.
func azGroup(ctx context.Context, inst *servetest.Instance, rg string, tags map[string]*string) error {
	if err := azureEnsureSubscription(ctx, inst); err != nil {
		return err
	}

	c, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	_, err = c.CreateOrUpdate(ctx, rg, armresources.ResourceGroup{Location: to.Ptr(azLocation), Tags: tags}, nil)

	return err
}

const (
	s20Group    = "rt-rg-identity"
	s20Identity = "rt-identity"
)

func azGroupIdentityCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s20Group, map[string]*string{"env": to.Ptr("prod")}); err != nil {
		return nil, err
	}

	c, err := armmsi.NewUserAssignedIdentitiesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateOrUpdate(ctx, s20Group, s20Identity, armmsi.Identity{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"team": to.Ptr("platform")},
	}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s20Group, "identity": s20Identity}, nil
}

// azGroupIdentityWant is what azGroupIdentityCreate wrote, as azGroupIdentityRead reports it.
func azGroupIdentityWant() servetest.Observed {
	return servetest.Observed{
		"group.location":     `"eastus"`,
		"group.name":         `"rt-rg-identity"`,
		"group.tags.env":     `"prod"`,
		"identity.location":  `"eastus"`,
		"identity.name":      `"rt-identity"`,
		"identity.tags.team": `"platform"`,
	}
}

func azGroupIdentityRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	groups, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	g, err := groups.Get(ctx, r["group"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	ids, err := armmsi.NewUserAssignedIdentitiesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	id, err := ids.Get(ctx, r["group"], r["identity"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "group", g.ResourceGroup); err != nil {
		return nil, err
	}

	return obs, observe(obs, "identity", id.Identity)
}

const (
	seededSub   = "eeeeeeee-0000-0000-0000-000000000005"
	seededGroup = "rt-rg-seeded"
)

// azSubscriptionCreate seeds a subscription that serve was not started with and
// makes a resource group in it.
func azSubscriptionCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := ensureAzureSubscription(ctx, e.Inst, seededSub); err != nil {
		return nil, err
	}

	c, err := armresources.NewResourceGroupsClient(seededSub, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	_, err = c.CreateOrUpdate(ctx, seededGroup, armresources.ResourceGroup{Location: to.Ptr(azLocation)}, nil)

	return servetest.Ref{"group": seededGroup}, err
}

func azSubscriptionWant() servetest.Observed {
	return servetest.Observed{
		"group.id":   `"/subscriptions/` + seededSub + `/resourceGroups/` + seededGroup + `"`,
		"group.name": `"` + seededGroup + `"`,
	}
}

func azSubscriptionRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := armresources.NewResourceGroupsClient(seededSub, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	g, err := c.Get(ctx, r["group"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "group", g.ResourceGroup)
}

const (
	blobRowKey  = "kept/blob.txt"
	blobRowBody = "blob body kept across the round trip"
)

func azBlobClient(inst *servetest.Instance) (*azblob.Client, error) {
	opts := azureOpts(inst)

	return azblob.NewClientWithNoCredential(inst.URL[servetest.Azure]+"/", &azblob.ClientOptions{ClientOptions: opts.ClientOptions})
}

func azBlobCreate(container string) func(context.Context, *servetest.Env) (servetest.Ref, error) {
	return func(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
		if err := azureEnsureSubscription(ctx, e.Inst); err != nil {
			return nil, err
		}

		c, err := azBlobClient(e.Inst)
		if err != nil {
			return nil, err
		}

		if _, err := c.CreateContainer(ctx, container, &azblob.CreateContainerOptions{
			Metadata: map[string]*string{"owner": to.Ptr("rt")},
		}); err != nil {
			return nil, err
		}

		if _, err := c.UploadBuffer(ctx, container, blobRowKey, []byte(blobRowBody), &azblob.UploadBufferOptions{
			Metadata:    map[string]*string{"kind": to.Ptr("text")},
			HTTPHeaders: &blob.HTTPHeaders{BlobContentType: to.Ptr("text/plain")},
		}); err != nil {
			return nil, err
		}

		return servetest.Ref{"container": container, "blob": blobRowKey}, nil
	}
}

// azBlobWant is what azBlobCreate wrote, as azBlobRead reports it.
func azBlobWant() servetest.Observed {
	return servetest.Observed{
		"blob.contentLength":   "36",
		"blob.contentType":     "text/plain",
		"blob.meta.kind":       "text",
		"blob.type":            "BlockBlob",
		"container.meta.owner": "rt",
	}
}

func azBlobRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := azBlobClient(e.Inst)
	if err != nil {
		return nil, err
	}

	cc := c.ServiceClient().NewContainerClient(r["container"])

	cp, err := cc.GetProperties(ctx, nil)
	if err != nil {
		return nil, notFound(err)
	}

	bp, err := cc.NewBlobClient(r["blob"]).GetProperties(ctx, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{
		"container.etag":         string(deref((*string)(cp.ETag))),
		"container.lastModified": fmtTime(cp.LastModified),
		"blob.etag":              string(deref((*string)(bp.ETag))),
		"blob.lastModified":      fmtTime(bp.LastModified),
		"blob.created":           fmtTime(bp.CreationTime),
		"blob.contentType":       deref(bp.ContentType),
		"blob.contentLength":     fmt.Sprint(deref64(bp.ContentLength)),
		"blob.contentMD5":        fmt.Sprintf("%x", bp.ContentMD5),
		"blob.type":              string(deref((*string)(bp.BlobType))),
	}

	for k, v := range cp.Metadata {
		obs["container.meta."+strings.ToLower(k)] = deref(v)
	}

	for k, v := range bp.Metadata {
		obs["blob.meta."+strings.ToLower(k)] = deref(v)
	}

	return obs, nil
}

// azBlobCheck downloads the blob: the bytes survive, not only the length.
func azBlobCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := azBlobClient(e.Inst)
	if err != nil {
		return err
	}

	out, err := c.DownloadStream(ctx, r["container"], r["blob"], nil)
	if err != nil {
		return err
	}

	defer out.Body.Close()

	b, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}

	if string(b) != blobRowBody {
		return fmt.Errorf("%w: blob body %q, want %q", errMismatch, b, blobRowBody)
	}

	return nil
}

// azDefaultCertCheck also proves the client trusts the chain the listener
// presents now: serve's own certificate changes on every start, and the
// harness fetches it again after each restart.
func azDefaultCertCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	u, err := url.Parse(e.Inst.URL[servetest.Azure])
	if err != nil {
		return err
	}

	d := tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}} //nolint:gosec // reads the chain only

	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return err
	}

	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	_ = conn.Close()

	presented := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[len(certs)-1].Raw})
	if !bytes.Equal(bytes.TrimSpace(presented), bytes.TrimSpace([]byte(e.Inst.AzureCA))) {
		return fmt.Errorf("%w: the Azure listener presents a chain the client does not trust", errMismatch)
	}

	return azBlobCheck(ctx, e, r)
}

const (
	s22Group     = "rt-rg-servicebus"
	s22Namespace = "rtsbnamespace"
	s22Queue     = "rt-queue"
)

func azServiceBusCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s22Group, nil); err != nil {
		return nil, err
	}

	f, err := armservicebus.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := f.NewNamespacesClient().BeginCreateOrUpdate(ctx, s22Group, s22Namespace, armservicebus.SBNamespace{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		SKU: &armservicebus.SBSKU{Name: to.Ptr(armservicebus.SKUNameStandard), Tier: to.Ptr(armservicebus.SKUTierStandard)},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	if _, err := f.NewQueuesClient().CreateOrUpdate(ctx, s22Group, s22Namespace, s22Queue, armservicebus.SBQueue{
		Properties: &armservicebus.SBQueueProperties{MaxDeliveryCount: to.Ptr[int32](7), LockDuration: to.Ptr("PT45S")},
	}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s22Group, "namespace": s22Namespace, "queue": s22Queue}, nil
}

// azServiceBusWant is what azServiceBusCreate wrote, as azServiceBusRead reports it.
func azServiceBusWant() servetest.Observed {
	return servetest.Observed{
		"namespace.location":                `"eastus"`,
		"namespace.name":                    `"rtsbnamespace"`,
		"namespace.sku.name":                `"Standard"`,
		"namespace.sku.tier":                `"Standard"`,
		"namespace.tags.env":                `"prod"`,
		"queue.name":                        `"rt-queue"`,
		"queue.properties.lockDuration":     `"PT45S"`,
		"queue.properties.maxDeliveryCount": "7",
	}
}

func azServiceBusRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armservicebus.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ns, err := f.NewNamespacesClient().Get(ctx, r["group"], r["namespace"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	q, err := f.NewQueuesClient().Get(ctx, r["group"], r["namespace"], r["queue"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "namespace", ns.SBNamespace); err != nil {
		return nil, err
	}

	return obs, observe(obs, "queue", q.SBQueue)
}

const (
	s23Group     = "rt-rg-cosmos"
	s23Account   = "rtcosmosaccount"
	s23Database  = "rtdb"
	s23Container = "rtc"
	s23Document  = "doc-1"
	s23PK        = "p1"
)

// azCosmosAccount creates a Cosmos DB account in its own resource group.
func azCosmosAccount(ctx context.Context, inst *servetest.Instance, group, account string) error {
	if err := azGroup(ctx, inst, group, nil); err != nil {
		return err
	}

	c, err := armcosmos.NewDatabaseAccountsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return err
	}

	p, err := c.BeginCreateOrUpdate(ctx, group, account, armcosmos.DatabaseAccountCreateUpdateParameters{
		Location: to.Ptr(azLocation), Kind: to.Ptr(armcosmos.DatabaseAccountKindGlobalDocumentDB),
		Properties: &armcosmos.DatabaseAccountCreateUpdateProperties{
			DatabaseAccountOfferType: to.Ptr("Standard"),
			Locations:                []*armcosmos.Location{{LocationName: to.Ptr(azLocation), FailoverPriority: to.Ptr[int32](0)}},
		},
	}, nil)
	if err != nil {
		return err
	}

	_, err = p.PollUntilDone(ctx, azPollOpts())

	return err
}

func azCosmosCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azCosmosAccount(ctx, e.Inst, s23Group, s23Account); err != nil {
		return nil, err
	}

	f, err := armcosmos.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	sqlc := f.NewSQLResourcesClient()

	db, err := sqlc.BeginCreateUpdateSQLDatabase(ctx, s23Group, s23Account, s23Database, armcosmos.SQLDatabaseCreateUpdateParameters{
		Properties: &armcosmos.SQLDatabaseCreateUpdateProperties{Resource: &armcosmos.SQLDatabaseResource{ID: to.Ptr(s23Database)}},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := db.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	ctr, err := sqlc.BeginCreateUpdateSQLContainer(ctx, s23Group, s23Account, s23Database, s23Container,
		armcosmos.SQLContainerCreateUpdateParameters{Properties: &armcosmos.SQLContainerCreateUpdateProperties{
			Resource: &armcosmos.SQLContainerResource{
				ID: to.Ptr(s23Container),
				PartitionKey: &armcosmos.ContainerPartitionKey{
					Paths: []*string{to.Ptr("/pk")}, Kind: to.Ptr(armcosmos.PartitionKindHash),
				},
			},
		}}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := ctr.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	cc, err := azCosmosContainer(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	doc := []byte(`{"id":"` + s23Document + `","pk":"` + s23PK + `","value":42,"tags":["a","b"]}`)
	if _, err := cc.CreateItem(ctx, azcosmos.NewPartitionKeyString(s23PK), doc, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s23Group, "account": s23Account}, nil
}

// azCosmosWant is what azCosmosCreate wrote, as azCosmosRead reports it.
func azCosmosWant() servetest.Observed {
	return servetest.Observed{
		"account.kind":     `"GlobalDocumentDB"`,
		"account.location": `"eastus"`,
		"account.name":     `"rtcosmosaccount"`,
		"account.properties.databaseAccountOfferType":     `"Standard"`,
		"account.properties.locations.0.failoverPriority": "0",
		"account.properties.locations.0.locationName":     `"eastus"`,
		"container.name":                                     `"rtc"`,
		"container.properties.resource.id":                   `"rtc"`,
		"container.properties.resource.partitionKey.kind":    `"Hash"`,
		"container.properties.resource.partitionKey.paths.0": `"/pk"`,
		"database.name":                                      `"rtdb"`,
		"database.properties.resource.id":                    `"rtdb"`,
		"document.id":                                        `"doc-1"`,
		"document.pk":                                        `"p1"`,
		"document.tags.0":                                    `"a"`,
		"document.tags.1":                                    `"b"`,
		"document.value":                                     "42",
	}
}

func azCosmosContainer(ctx context.Context, inst *servetest.Instance) (*azcosmos.ContainerClient, error) {
	client, err := azCosmosClient(ctx, inst, s23Group, s23Account)
	if err != nil {
		return nil, err
	}

	return client.NewContainer(s23Database, s23Container)
}

// azCosmosClient builds the data-plane client the way a user does: the
// documentEndpoint and the primary key come from ARM.
func azCosmosClient(ctx context.Context, inst *servetest.Instance, group, account string) (*azcosmos.Client, error) {
	accts, err := armcosmos.NewDatabaseAccountsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return nil, err
	}

	got, err := accts.Get(ctx, group, account, nil)
	if err != nil {
		return nil, notFound(err)
	}

	keys, err := accts.ListKeys(ctx, group, account, nil)
	if err != nil {
		return nil, err
	}

	cred, err := azcosmos.NewKeyCredential(deref(keys.PrimaryMasterKey))
	if err != nil {
		return nil, err
	}

	return azcosmos.NewClientWithKey(deref(got.Properties.DocumentEndpoint), cred, &azcosmos.ClientOptions{
		ClientOptions: azcore.ClientOptions{Transport: inst.HTTPClient(), Retry: policy.RetryOptions{MaxRetries: -1}},
	})
}

// azCosmosNewContainer creates an account with a database and a container
// partitioned on /pk, and returns the client of the container.
func azCosmosNewContainer(
	ctx context.Context, inst *servetest.Instance, group, account, database string, props azcosmos.ContainerProperties,
) (*azcosmos.ContainerClient, error) {
	if err := azCosmosAccount(ctx, inst, group, account); err != nil {
		return nil, err
	}

	client, err := azCosmosClient(ctx, inst, group, account)
	if err != nil {
		return nil, err
	}

	if _, err := client.CreateDatabase(ctx, azcosmos.DatabaseProperties{ID: database}, nil); err != nil {
		return nil, err
	}

	db, err := client.NewDatabase(database)
	if err != nil {
		return nil, err
	}

	props.PartitionKeyDefinition = azcosmos.PartitionKeyDefinition{Paths: []string{"/pk"}}
	if _, err := db.CreateContainer(ctx, props, nil); err != nil {
		return nil, err
	}

	return client.NewContainer(database, props.ID)
}

func azCosmosRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armcosmos.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	acct, err := f.NewDatabaseAccountsClient().Get(ctx, r["group"], r["account"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	sqlc := f.NewSQLResourcesClient()

	db, err := sqlc.GetSQLDatabase(ctx, r["group"], r["account"], s23Database, nil)
	if err != nil {
		return nil, notFound(err)
	}

	ctr, err := sqlc.GetSQLContainer(ctx, r["group"], r["account"], s23Database, s23Container, nil)
	if err != nil {
		return nil, notFound(err)
	}

	cc, err := azCosmosContainer(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	item, err := cc.ReadItem(ctx, azcosmos.NewPartitionKeyString(s23PK), s23Document, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	for prefix, v := range map[string]any{"account": acct.DatabaseAccountGetResults, "database": db.SQLDatabaseGetResults,
		"container": ctr.SQLContainerGetResults} {
		if err := observe(obs, prefix, v); err != nil {
			return nil, err
		}
	}

	doc, err := flatJSON(item.Value)
	if err != nil {
		return nil, err
	}

	for k, v := range doc {
		obs["document."+k] = v
	}

	return obs, nil
}

const (
	s39Group     = "rt-rg-cosmos-etag"
	s39Account   = "rtcosmosetag"
	s39Database  = "rtetagdb"
	s39Container = "rtetag"
	s39Document  = "doc-etag"
	s39PK        = "p1"
	// s39Writes is more writes than the server sees before the round trip, so
	// a counter that starts again passes the kept etag.
	s39Writes = 8
)

func azEtagContainer(ctx context.Context, inst *servetest.Instance) (*azcosmos.ContainerClient, error) {
	client, err := azCosmosClient(ctx, inst, s39Group, s39Account)
	if err != nil {
		return nil, err
	}

	return client.NewContainer(s39Database, s39Container)
}

func azEtagBody(n int) []byte {
	return fmt.Appendf(nil, `{"id":%q,"pk":%q,"n":%d}`, s39Document, s39PK, n)
}

// azEtagCreate writes a document and keeps the etag of the write.
func azEtagCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	cc, err := azCosmosNewContainer(ctx, e.Inst, s39Group, s39Account, s39Database, azcosmos.ContainerProperties{ID: s39Container})
	if err != nil {
		return nil, err
	}

	resp, err := cc.CreateItem(ctx, azcosmos.NewPartitionKeyString(s39PK), azEtagBody(0), nil)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"etag": string(resp.ETag)}, nil
}

// azEtagWant is what azEtagCreate wrote, as azEtagRead reports it.
func azEtagWant() servetest.Observed {
	return servetest.Observed{"document.id": strconv.Quote(s39Document), "document.n": "0", "document.pk": strconv.Quote(s39PK)}
}

func azEtagRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	cc, err := azEtagContainer(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	item, err := cc.ReadItem(ctx, azcosmos.NewPartitionKeyString(s39PK), s39Document, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "document", json.RawMessage(item.Value))
}

// azEtagCheck runs after the round trip. Each write gives the document a new
// etag, so a replace that still names the etag from before is stale and must
// answer 412.
func azEtagCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	cc, err := azEtagContainer(ctx, e.Inst)
	if err != nil {
		return err
	}

	pk := azcosmos.NewPartitionKeyString(s39PK)
	stale := azcosmos.ItemOptions{IfMatchEtag: to.Ptr(azcore.ETag(r["etag"]))}

	for n := 1; n <= s39Writes; n++ {
		if _, err := cc.ReplaceItem(ctx, pk, s39Document, azEtagBody(n), nil); err != nil {
			return err
		}

		_, err := cc.ReplaceItem(ctx, pk, s39Document, azEtagBody(-n), &stale)

		var respErr *azcore.ResponseError
		if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusPreconditionFailed {
			return fmt.Errorf("%w: 412 not returned: replace %d with the etag from before: %v", errMismatch, n, err)
		}
	}

	return nil
}

const (
	s40Group     = "rt-rg-cosmos-ttl"
	s40Account   = "rtcosmosttl"
	s40Database  = "rtttldb"
	s40Container = "rtttl"
	s40Document  = "doc-ttl"
	s40Kept      = "doc-kept"
	s40PK        = "p1"
	// s40TTL is the default TTL of the container in seconds; a document is
	// gone once s40Wait has passed since its write.
	s40TTL  = 2
	s40Wait = 3 * time.Second
)

// azTTLCreate writes a document that expires with the container's default TTL
// and one that opts out of it.
func azTTLCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	cc, err := azCosmosNewContainer(ctx, e.Inst, s40Group, s40Account, s40Database,
		azcosmos.ContainerProperties{ID: s40Container, DefaultTimeToLive: to.Ptr[int32](s40TTL)})
	if err != nil {
		return nil, err
	}

	pk := azcosmos.NewPartitionKeyString(s40PK)

	for _, body := range []string{
		fmt.Sprintf(`{"id":%q,"pk":%q}`, s40Document, s40PK),
		fmt.Sprintf(`{"id":%q,"pk":%q,"ttl":-1}`, s40Kept, s40PK),
	} {
		if _, err := cc.CreateItem(ctx, pk, []byte(body), nil); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{"written": time.Now().Format(time.RFC3339Nano)}, nil
}

// azTTLWant is what azTTLCreate wrote and does not expire, as azTTLRead
// reports it.
func azTTLWant() servetest.Observed {
	return servetest.Observed{
		"container.defaultTtl": strconv.Itoa(s40TTL),
		"document.id":          strconv.Quote(s40Kept),
		"document.pk":          strconv.Quote(s40PK),
		"document.ttl":         "-1",
	}
}

func azTTLContainer(ctx context.Context, inst *servetest.Instance) (*azcosmos.ContainerClient, error) {
	client, err := azCosmosClient(ctx, inst, s40Group, s40Account)
	if err != nil {
		return nil, err
	}

	return client.NewContainer(s40Database, s40Container)
}

func azTTLRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	cc, err := azTTLContainer(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	props, err := cc.Read(ctx, nil)
	if err != nil {
		return nil, notFound(err)
	}

	item, err := cc.ReadItem(ctx, azcosmos.NewPartitionKeyString(s40PK), s40Kept, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "container", map[string]any{"defaultTtl": props.ContainerProperties.DefaultTimeToLive}); err != nil {
		return nil, err
	}

	return obs, observe(obs, "document", json.RawMessage(item.Value))
}

// azTTLCheck runs after the round trip: once the TTL has passed since the
// write, the document must be gone.
func azTTLCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	written, err := time.Parse(time.RFC3339Nano, r["written"])
	if err != nil {
		return err
	}

	select {
	case <-time.After(time.Until(written.Add(s40Wait))):
	case <-ctx.Done():
		return ctx.Err()
	}

	cc, err := azTTLContainer(ctx, e.Inst)
	if err != nil {
		return err
	}

	_, err = cc.ReadItem(ctx, azcosmos.NewPartitionKeyString(s40PK), s40Document, nil)
	if err == nil {
		return fmt.Errorf("%w: 200 after ttl: a document with a TTL of %d s is still there", errMismatch, s40TTL)
	}

	if !errors.Is(notFound(err), servetest.ErrNotFound) {
		return err
	}

	return nil
}

const (
	s41Group = "rt-rg-disk"
	s41Disk  = "rt-disk"
)

// azDiskCreate creates a managed disk through the SDK poller and keeps the
// Azure-AsyncOperation URL of the first answer, to poll it after the round
// trip.
func azDiskCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s41Group, nil); err != nil {
		return nil, err
	}

	c, err := armcompute.NewDisksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	var first *http.Response

	p, err := c.BeginCreateOrUpdate(runtime.WithCaptureResponse(ctx, &first), s41Group, s41Disk, armcompute.Disk{
		Location: to.Ptr(azLocation),
		SKU:      &armcompute.DiskSKU{Name: to.Ptr(armcompute.DiskStorageAccountTypesStandardLRS)},
		Properties: &armcompute.DiskProperties{
			CreationData: &armcompute.CreationData{CreateOption: to.Ptr(armcompute.DiskCreateOptionEmpty)},
			DiskSizeGB:   to.Ptr[int32](8),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	op := first.Header.Get("Azure-AsyncOperation")
	if op == "" {
		return nil, fmt.Errorf("%w: disk PUT answered %d with no Azure-AsyncOperation header", errMismatch, first.StatusCode)
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s41Group, "disk": s41Disk, "operation": op}, nil
}

// azDiskWant is what azDiskCreate wrote, as azDiskRead reports it.
func azDiskWant() servetest.Observed {
	return servetest.Observed{
		"disk.location": `"eastus"`,
		"disk.name":     `"rt-disk"`,
		"disk.properties.creationData.createOption": `"Empty"`,
		"disk.properties.diskSizeGB":                "8",
		"disk.sku.name":                             `"Standard_LRS"`,
	}
}

// azDiskRead reads the operation status and the disk. The status answer's
// endTime is left out: serve computes it at every poll
// (server/azure/virtualmachines/handler.go serveOperationStatus), so it moves
// between two polls in one process too; that is reported on its own.
func azDiskRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet, r["operation"], "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	var op struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		StartTime string `json:"startTime"`
	}

	if err := json.Unmarshal(b, &op); err != nil {
		return nil, err
	}

	obs := servetest.Observed{"operation.name": op.Name, "operation.status": op.Status, "operation.startTime": op.StartTime}

	c, err := armcompute.NewDisksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	d, err := c.Get(ctx, r["group"], r["disk"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	return obs, observe(obs, "disk", d.Disk)
}

// azDiskCheck: the operation still reports Succeeded after the round trip.
func azDiskCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet, r["operation"], "", http.StatusOK)
	if err != nil {
		return err
	}

	var st struct {
		Status string `json:"status"`
	}

	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}

	if st.Status != "Succeeded" {
		return fmt.Errorf("%w: disk operation status %q, want Succeeded", errMismatch, st.Status)
	}

	return nil
}

const s42Group = "rt-rg-delete"

// azGroupDeleteCreate deletes a resource group and keeps the Location the
// 202 answer names, to poll it after the round trip.
func azGroupDeleteCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s42Group, nil); err != nil {
		return nil, err
	}

	c, err := armresources.NewResourceGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	var first *http.Response

	if _, err := c.BeginDelete(runtime.WithCaptureResponse(ctx, &first), s42Group, nil); err != nil {
		return nil, err
	}

	loc := first.Header.Get("Location")
	if first.StatusCode != http.StatusAccepted || loc == "" {
		return nil, fmt.Errorf("%w: resource group DELETE answered %d, Location %q; want 202 and a Location", errMismatch, first.StatusCode, loc)
	}

	return servetest.Ref{"group": s42Group, "location": loc}, nil
}

// azGroupDeleteWant is what azGroupDeleteCreate wrote, as azGroupDeleteRead reports it.
func azGroupDeleteWant() servetest.Observed {
	return servetest.Observed{
		"operation.status": "200",
	}
}

func azGroupDeleteRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	hc := e.Inst.HTTPClient()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r["location"], http.NoBody)
	if err != nil {
		return nil, err
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}

	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if err != nil {
		return nil, err
	}

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("%w: GET %s = 404: %s", servetest.ErrNotFound, r["location"], body)
	}

	obs := servetest.Observed{"operation.status": fmt.Sprint(resp.StatusCode), "operation.body": string(body)}

	if _, err := restCall(ctx, hc, http.MethodGet,
		e.Inst.URL[servetest.Azure]+azGroupID(r["group"])+"?api-version=2021-04-01", "", http.StatusNotFound); err != nil {
		return nil, fmt.Errorf("the deleted group must stay 404: %w", err)
	}

	return obs, nil
}

const (
	s44Group   = "rt-rg-eventgrid"
	s44Account = "rtegsource"
	s44Topic   = "rt-system-topic"
	s44Domain  = "rt-domain"
	s44Sub     = "rt-subscription"
)

func azEventGridCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s44Group, nil); err != nil {
		return nil, err
	}

	acctID, err := azStorageAccount(ctx, e.Inst, s44Group, s44Account)
	if err != nil {
		return nil, err
	}

	f, err := armeventgrid.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	st, err := f.NewSystemTopicsClient().BeginCreateOrUpdate(ctx, s44Group, s44Topic, armeventgrid.SystemTopic{
		Location:   to.Ptr(azLocation),
		Properties: &armeventgrid.SystemTopicProperties{Source: to.Ptr(acctID), TopicType: to.Ptr("Microsoft.Storage.StorageAccounts")},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := st.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	dom, err := f.NewDomainsClient().BeginCreateOrUpdate(ctx, s44Group, s44Domain, armeventgrid.Domain{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := dom.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	sub, err := f.NewSystemTopicEventSubscriptionsClient().BeginCreateOrUpdate(ctx, s44Group, s44Topic, s44Sub, armeventgrid.EventSubscription{
		Properties: &armeventgrid.EventSubscriptionProperties{
			Destination: &armeventgrid.StorageQueueEventSubscriptionDestination{
				EndpointType: to.Ptr(armeventgrid.EndpointTypeStorageQueue),
				Properties: &armeventgrid.StorageQueueEventSubscriptionDestinationProperties{
					ResourceID: to.Ptr(acctID), QueueName: to.Ptr("events"),
				},
			},
			Filter: &armeventgrid.EventSubscriptionFilter{SubjectBeginsWith: to.Ptr("/blobServices/default/containers/rt")},
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := sub.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s44Group}, nil
}

// azEventGridWant is what azEventGridCreate wrote, as azEventGridRead reports it.
func azEventGridWant() servetest.Observed {
	acct := strconv.Quote(azGroupID(s44Group) + "/providers/Microsoft.Storage/storageAccounts/" + s44Account)

	return servetest.Observed{
		"domain.location":   `"eastus"`,
		"domain.name":       `"rt-domain"`,
		"domain.tags.env":   `"prod"`,
		"subscription.name": `"rt-subscription"`,
		"subscription.properties.destination.endpointType":          `"StorageQueue"`,
		"subscription.properties.destination.properties.queueName":  `"events"`,
		"subscription.properties.destination.properties.resourceId": acct,
		"subscription.properties.filter.subjectBeginsWith":          `"/blobServices/default/containers/rt"`,
		"systemTopic.location":                                      `"eastus"`,
		"systemTopic.name":                                          `"rt-system-topic"`,
		"systemTopic.properties.source":                             acct,
		"systemTopic.properties.topicType":                          `"Microsoft.Storage.StorageAccounts"`,
	}
}

func azStorageAccount(ctx context.Context, inst *servetest.Instance, rg, name string) (string, error) {
	c, err := armstorage.NewAccountsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return "", err
	}

	p, err := c.BeginCreate(ctx, rg, name, armstorage.AccountCreateParameters{
		Kind: to.Ptr(armstorage.KindStorageV2), Location: to.Ptr(azLocation),
		SKU: &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
	}, nil)
	if err != nil {
		return "", err
	}

	got, err := p.PollUntilDone(ctx, azPollOpts())
	if err != nil {
		return "", err
	}

	return deref(got.ID), nil
}

func azEventGridRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armeventgrid.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	st, err := f.NewSystemTopicsClient().Get(ctx, r["group"], s44Topic, nil)
	if err != nil {
		return nil, notFound(err)
	}

	dc := f.NewDomainsClient()

	dom, err := dc.Get(ctx, r["group"], s44Domain, nil)
	if err != nil {
		return nil, notFound(err)
	}

	keys, err := dc.ListSharedAccessKeys(ctx, r["group"], s44Domain, nil)
	if err != nil {
		return nil, notFound(err)
	}

	sub, err := f.NewSystemTopicEventSubscriptionsClient().Get(ctx, r["group"], s44Topic, s44Sub, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	for prefix, v := range map[string]any{"systemTopic": st.SystemTopic, "domain": dom.Domain, "keys": keys.DomainSharedAccessKeys,
		"subscription": sub.EventSubscription} {
		if err := observe(obs, prefix, v); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

const (
	s45Group    = "rt-rg-kusto"
	s45Cluster  = "rtkustocluster"
	s45Database = "rtdb"
)

func azKustoCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	return azKustoDatabase(ctx, e, s45Group, s45Cluster, s45Database)
}

// azKustoDatabase creates resource group rg with a cluster that has one
// database.
func azKustoDatabase(ctx context.Context, e *servetest.Env, rg, cluster, database string) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, rg, nil); err != nil {
		return nil, err
	}

	f, err := armkusto.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	cl, err := f.NewClustersClient().BeginCreateOrUpdate(ctx, rg, cluster, armkusto.Cluster{
		Location: to.Ptr(azLocation),
		SKU: &armkusto.AzureSKU{
			Name: to.Ptr(armkusto.AzureSKUNameStandardD11V2), Tier: to.Ptr(armkusto.AzureSKUTierStandard), Capacity: to.Ptr[int32](2),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := cl.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	db, err := f.NewDatabasesClient().BeginCreateOrUpdate(ctx, rg, cluster, database, &armkusto.ReadWriteDatabase{
		Kind: to.Ptr(armkusto.KindReadWrite), Location: to.Ptr(azLocation),
		Properties: &armkusto.ReadWriteDatabaseProperties{SoftDeletePeriod: to.Ptr("P30D"), HotCachePeriod: to.Ptr("P7D")},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := db.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": rg}, nil
}

// azKustoWant is what azKustoCreate wrote, as azKustoRead reports it.
func azKustoWant() servetest.Observed {
	return servetest.Observed{
		"cluster.location":                     `"eastus"`,
		"cluster.name":                         `"rtkustocluster"`,
		"cluster.sku.capacity":                 "2",
		"cluster.sku.name":                     `"Standard_D11_v2"`,
		"cluster.sku.tier":                     `"Standard"`,
		"database.kind":                        `"ReadWrite"`,
		"database.location":                    `"eastus"`,
		"database.name":                        `"rtkustocluster/rtdb"`,
		"database.properties.hotCachePeriod":   `"P7D"`,
		"database.properties.softDeletePeriod": `"P30D"`,
	}
}

func azKustoRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armkusto.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	cl, err := f.NewClustersClient().Get(ctx, r["group"], s45Cluster, nil)
	if err != nil {
		return nil, notFound(err)
	}

	db, err := f.NewDatabasesClient().Get(ctx, r["group"], s45Cluster, s45Database, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "cluster", cl.Cluster); err != nil {
		return nil, err
	}

	return obs, observe(obs, "database", db.DatabaseClassification)
}

const (
	s46Group    = "rt-rg-kusto-table"
	s46Cluster  = "rtkustotables"
	s46Database = "rttables"
	s46Host     = s46Cluster + "." + azLocation + ".kusto.windows.net"
)

func azKustoTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if _, err := azKustoDatabase(ctx, e, s46Group, s46Cluster, s46Database); err != nil {
		return nil, err
	}

	for _, command := range []string{
		".create table Events (id:long, name:string, ts:datetime)",
		".ingest inline into table Events <| 1,first,2026-03-01T10:00:00Z\n9007199254740993,second,2026-03-01T11:00:00Z",
	} {
		if _, err := azKustoMgmt(ctx, e.Inst, s46Host, s46Database, command); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{}, nil
}

// azKustoTableWant is what azKustoTableCreate wrote, as azKustoTableRead
// reports it.
func azKustoTableWant() servetest.Observed {
	return servetest.Observed{
		"schema": "id:long,name:string,ts:datetime",
		"rows":   "1 first 2026-03-01T10:00:00Z; 9007199254740993 second 2026-03-01T11:00:00Z",
	}
}

func azKustoTableRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	tables, err := azKustoMgmt(ctx, e.Inst, s46Host, s46Database, ".show tables")
	if err != nil {
		if wantKustoError("show tables", err, http.StatusNotFound, "EntityNotFound") == nil {
			return nil, fmt.Errorf("%w: the cluster is gone: %w", servetest.ErrNotFound, err)
		}

		return nil, err
	}

	if len(tables) != 1 || tables[0]["TableName"] != "Events" {
		return nil, fmt.Errorf("%w: table missing: .show tables = %v", servetest.ErrNotFound, tables)
	}

	schema, err := azKustoMgmt(ctx, e.Inst, s46Host, s46Database, ".show table Events cslschema")
	if err != nil {
		return nil, err
	}

	if len(schema) != 1 {
		return nil, fmt.Errorf("%w: .show table = %v", errUnexpected, schema)
	}

	events, err := azKustoRun(e.Inst, s46Host, func(c *kusto.Client) (*kusto.RowIterator, error) {
		return c.Query(ctx, s46Database, kql.New("Events"))
	})
	if err != nil {
		return nil, err
	}

	rows := make([]string, len(events))
	for i, ev := range events {
		rows[i] = ev["id"] + " " + ev["name"] + " " + ev["ts"]
	}

	return servetest.Observed{"schema": schema[0]["Schema"], "rows": strings.Join(rows, "; ")}, nil
}

// azKustoMgmt runs a control command on a database of the cluster at host and
// returns its rows by column name.
func azKustoMgmt(ctx context.Context, inst *servetest.Instance, host, database, command string) ([]map[string]string, error) {
	return azKustoRun(inst, host, func(c *kusto.Client) (*kusto.RowIterator, error) {
		return c.Mgmt(ctx, database, kql.New("").AddUnsafe(command))
	})
}

// azKustoRun makes one call on the query endpoint of the cluster at host and
// returns its rows by column name.
func azKustoRun(
	inst *servetest.Instance, host string, call func(*kusto.Client) (*kusto.RowIterator, error),
) ([]map[string]string, error) {
	c, err := kustoClient(inst, host)
	if err != nil {
		return nil, err
	}

	defer c.Close()

	it, err := call(c)
	if err != nil {
		return nil, err
	}

	defer it.Stop()

	return kustoRows(it)
}

// kustoRows drains it into one map of column name to value per row.
func kustoRows(it *kusto.RowIterator) ([]map[string]string, error) {
	var rows []map[string]string

	err := it.DoOnRowOrError(func(r *table.Row, inline *kustoerrors.Error) error {
		if inline != nil {
			return inline
		}

		row := map[string]string{}
		for i, col := range r.ColumnTypes {
			row[col.Name] = r.Values[i].String()
		}

		rows = append(rows, row)

		return nil
	})

	return rows, err
}

const (
	s48Group     = "rt-rg-diagnostic"
	s48Workspace = "rt-law"
	s48Setting   = "rt-diagnostic"
)

func s48WorkspaceID() string {
	return azGroupID(s48Group) + "/providers/Microsoft.OperationalInsights/workspaces/" + s48Workspace
}

func azDiagnosticCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s48Group, nil); err != nil {
		return nil, err
	}

	ws, err := armoperationalinsights.NewWorkspacesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := ws.BeginCreateOrUpdate(ctx, s48Group, s48Workspace, armoperationalinsights.Workspace{
		Location: to.Ptr(azLocation),
		Properties: &armoperationalinsights.WorkspaceProperties{
			SKU:             &armoperationalinsights.WorkspaceSKU{Name: to.Ptr(armoperationalinsights.WorkspaceSKUNameEnumPerGB2018)},
			RetentionInDays: to.Ptr[int32](30),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	ds, err := armmonitor.NewDiagnosticSettingsClient(sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := ds.CreateOrUpdate(ctx, s48WorkspaceID(), s48Setting, armmonitor.DiagnosticSettingsResource{
		Properties: &armmonitor.DiagnosticSettings{
			WorkspaceID: to.Ptr(s48WorkspaceID()),
			Logs:        []*armmonitor.LogSettings{{Category: to.Ptr("Audit"), Enabled: to.Ptr(true)}},
		},
	}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"resource": s48WorkspaceID(), "setting": s48Setting}, nil
}

// azDiagnosticWant is what azDiagnosticCreate wrote, as azDiagnosticRead reports it.
func azDiagnosticWant() servetest.Observed {
	return servetest.Observed{
		"setting.name":                         `"rt-diagnostic"`,
		"setting.properties.logs.0.category":   `"Audit"`,
		"setting.properties.logs.0.enabled":    "true",
		"setting.properties.workspaceId":       strconv.Quote(s48WorkspaceID()),
		"workspace.location":                   `"eastus"`,
		"workspace.name":                       `"rt-law"`,
		"workspace.properties.retentionInDays": "30",
		"workspace.properties.sku.name":        `"PerGB2018"`,
	}
}

func azDiagnosticRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	ds, err := armmonitor.NewDiagnosticSettingsClient(sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	got, err := ds.Get(ctx, r["resource"], r["setting"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	ws, err := armoperationalinsights.NewWorkspacesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	w, err := ws.Get(ctx, s48Group, s48Workspace, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "setting", got.DiagnosticSettingsResource); err != nil {
		return nil, err
	}

	return obs, observe(obs, "workspace", w.Workspace)
}

const (
	s49Group     = "rt-rg-alerts"
	s49Actions   = "rt-action-group"
	s49Alert     = "rt-metric-alert"
	s49Autoscale = "rt-autoscale"
)

func s49Target(kind, name string) string {
	return azGroupID(s49Group) + "/providers/Microsoft.Compute/" + kind + "/" + name
}

func azAlertsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s49Group, nil); err != nil {
		return nil, err
	}

	f, err := armmonitor.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ag, err := f.NewActionGroupsClient().CreateOrUpdate(ctx, s49Group, s49Actions, azActionGroup("rtag"), nil)
	if err != nil {
		return nil, err
	}

	if _, err := f.NewMetricAlertsClient().CreateOrUpdate(ctx, s49Group, s49Alert, armmonitor.MetricAlertResource{
		Location: to.Ptr("global"),
		Properties: &armmonitor.MetricAlertProperties{
			Severity: to.Ptr[int32](3), Enabled: to.Ptr(true), EvaluationFrequency: to.Ptr("PT1M"), WindowSize: to.Ptr("PT5M"),
			Scopes: []*string{to.Ptr(s49Target("virtualMachines", "vm1"))},
			Criteria: &armmonitor.MetricAlertSingleResourceMultipleMetricCriteria{
				ODataType: to.Ptr(armmonitor.OdatatypeMicrosoftAzureMonitorSingleResourceMultipleMetricCriteria),
				AllOf: []*armmonitor.MetricCriteria{{
					Name: to.Ptr("cpu"), MetricName: to.Ptr("Percentage CPU"), MetricNamespace: to.Ptr("Microsoft.Compute/virtualMachines"),
					Operator: to.Ptr(armmonitor.OperatorGreaterThan), Threshold: to.Ptr(80.0),
					TimeAggregation: to.Ptr(armmonitor.AggregationTypeEnumAverage), CriterionType: to.Ptr(armmonitor.CriterionTypeStaticThresholdCriterion),
				}},
			},
			Actions: []*armmonitor.MetricAlertAction{{ActionGroupID: ag.ID}},
		},
	}, nil); err != nil {
		return nil, err
	}

	if _, err := f.NewAutoscaleSettingsClient().CreateOrUpdate(ctx, s49Group, s49Autoscale, azAutoscale(), nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": s49Group}, nil
}

// azAlertsWant is what azAlertsCreate wrote, as azAlertsRead reports it.
func azAlertsWant() servetest.Observed {
	return servetest.Observed{
		"actionGroup.location": `"global"`,
		"actionGroup.name":     `"rt-action-group"`,
		"actionGroup.properties.emailReceivers.0.emailAddress":             `"ops@example.com"`,
		"actionGroup.properties.emailReceivers.0.name":                     `"ops"`,
		"actionGroup.properties.enabled":                                   "true",
		"actionGroup.properties.groupShortName":                            `"rtag"`,
		"alert.location":                                                   `"global"`,
		"alert.name":                                                       `"rt-metric-alert"`,
		"alert.properties.autoMitigate":                                    "true",
		"alert.properties.criteria.allOf.0.criterionType":                  `"StaticThresholdCriterion"`,
		"alert.properties.criteria.allOf.0.metricName":                     `"Percentage CPU"`,
		"alert.properties.criteria.allOf.0.metricNamespace":                `"Microsoft.Compute/virtualMachines"`,
		"alert.properties.criteria.allOf.0.name":                           `"cpu"`,
		"alert.properties.criteria.allOf.0.operator":                       `"GreaterThan"`,
		"alert.properties.criteria.allOf.0.threshold":                      "80",
		"alert.properties.criteria.allOf.0.timeAggregation":                `"Average"`,
		"alert.properties.enabled":                                         "true",
		"alert.properties.evaluationFrequency":                             `"PT1M"`,
		"alert.properties.severity":                                        "3",
		"alert.properties.windowSize":                                      `"PT5M"`,
		"autoscale.location":                                               `"eastus"`,
		"autoscale.name":                                                   `"rt-autoscale"`,
		"autoscale.properties.enabled":                                     "true",
		"autoscale.properties.profiles.0.capacity.default":                 `"2"`,
		"autoscale.properties.profiles.0.capacity.maximum":                 `"10"`,
		"autoscale.properties.profiles.0.capacity.minimum":                 `"1"`,
		"autoscale.properties.profiles.0.name":                             `"default"`,
		"autoscale.properties.profiles.0.rules.0.metricTrigger.metricName": `"Percentage CPU"`,
		"autoscale.properties.profiles.0.rules.0.metricTrigger.threshold":  "75",
		"autoscale.properties.profiles.0.rules.0.metricTrigger.timeGrain":  `"PT1M"`,
		"autoscale.properties.profiles.0.rules.0.metricTrigger.timeWindow": `"PT5M"`,
		"autoscale.properties.profiles.0.rules.0.scaleAction.cooldown":     `"PT5M"`,
		"autoscale.properties.profiles.0.rules.0.scaleAction.value":        `"1"`,
	}
}

func azActionGroup(short string) armmonitor.ActionGroupResource {
	return armmonitor.ActionGroupResource{
		Location: to.Ptr("global"),
		Properties: &armmonitor.ActionGroup{
			GroupShortName: to.Ptr(short), Enabled: to.Ptr(true),
			EmailReceivers: []*armmonitor.EmailReceiver{{Name: to.Ptr("ops"), EmailAddress: to.Ptr("ops@example.com")}},
		},
	}
}

func azAutoscale() armmonitor.AutoscaleSettingResource {
	target := s49Target("virtualMachineScaleSets", "vmss1")

	return armmonitor.AutoscaleSettingResource{
		Location: to.Ptr(azLocation),
		Properties: &armmonitor.AutoscaleSetting{
			Enabled: to.Ptr(true), Name: to.Ptr(s49Autoscale), TargetResourceURI: to.Ptr(target),
			Profiles: []*armmonitor.AutoscaleProfile{{
				Name:     to.Ptr("default"),
				Capacity: &armmonitor.ScaleCapacity{Minimum: to.Ptr("1"), Maximum: to.Ptr("10"), Default: to.Ptr("2")},
				Rules: []*armmonitor.ScaleRule{{
					MetricTrigger: &armmonitor.MetricTrigger{
						MetricName: to.Ptr("Percentage CPU"), MetricResourceURI: to.Ptr(target),
						Operator:  to.Ptr(armmonitor.ComparisonOperationTypeGreaterThan),
						Statistic: to.Ptr(armmonitor.MetricStatisticTypeAverage), Threshold: to.Ptr(75.0),
						TimeAggregation: to.Ptr(armmonitor.TimeAggregationTypeAverage), TimeGrain: to.Ptr("PT1M"), TimeWindow: to.Ptr("PT5M"),
					},
					ScaleAction: &armmonitor.ScaleAction{
						Cooldown: to.Ptr("PT5M"), Direction: to.Ptr(armmonitor.ScaleDirectionIncrease),
						Type: to.Ptr(armmonitor.ScaleTypeChangeCount), Value: to.Ptr("1"),
					},
				}},
			}},
		},
	}
}

func azAlertsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armmonitor.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ag, err := f.NewActionGroupsClient().Get(ctx, r["group"], s49Actions, nil)
	if err != nil {
		return nil, notFound(err)
	}

	alert, err := f.NewMetricAlertsClient().Get(ctx, r["group"], s49Alert, nil)
	if err != nil {
		return nil, notFound(err)
	}

	as, err := f.NewAutoscaleSettingsClient().Get(ctx, r["group"], s49Autoscale, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	for prefix, v := range map[string]any{"actionGroup": ag.ActionGroupResource, "alert": alert.MetricAlertResource,
		"autoscale": as.AutoscaleSettingResource} {
		if err := observe(obs, prefix, v); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

const (
	s51Group   = "rt-rg-notify"
	s51Actions = "rt-notify-group"
)

// azNotify sends test notifications for the action group and returns the
// notificationStatus URL the 202 answer names.
func azNotify(ctx context.Context, inst *servetest.Instance) (string, error) {
	c, err := armmonitor.NewActionGroupsClient(azureSubscription, sdkCred(), azureOpts(inst))
	if err != nil {
		return "", err
	}

	var first *http.Response

	p, err := c.BeginCreateNotificationsAtActionGroupResourceLevel(runtime.WithCaptureResponse(ctx, &first), s51Group, s51Actions,
		armmonitor.NotificationRequestBody{
			AlertType:      to.Ptr("servicehealth"),
			EmailReceivers: []*armmonitor.EmailReceiver{{Name: to.Ptr("ops"), EmailAddress: to.Ptr("ops@example.com")}},
		}, nil)
	if err != nil {
		return "", err
	}

	loc := first.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("%w: createNotifications answered %d with no Location", errMismatch, first.StatusCode)
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return "", err
	}

	return loc, nil
}

func azNotifyCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s51Group, nil); err != nil {
		return nil, err
	}

	c, err := armmonitor.NewActionGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateOrUpdate(ctx, s51Group, s51Actions, azActionGroup("rtnotify"), nil); err != nil {
		return nil, err
	}

	loc, err := azNotify(ctx, e.Inst)
	if err != nil {
		return nil, err
	}

	return servetest.Ref{"status": loc}, nil
}

// azNotifyWant is what azNotifyCreate wrote, as azNotifyRead reports it.
func azNotifyWant() servetest.Observed {
	return servetest.Observed{
		"actionDetails.0.MechanismType": `"Email"`,
		"actionDetails.0.Name":          `"ops"`,
	}
}

func azNotifyRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet, r["status"], "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	return flatJSON(b)
}

// azNotifyCheck sends test notifications again: the new notification id is
// not the old one (ids carry the clock, so a restore never hands one out
// twice).
func azNotifyCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	loc, err := azNotify(ctx, e.Inst)
	if err != nil {
		return err
	}

	if notificationID(loc) == notificationID(r["status"]) {
		return fmt.Errorf("%w: a new notification reused id %s", errMismatch, notificationID(loc))
	}

	return nil
}

func notificationID(statusURL string) string {
	u, err := url.Parse(statusURL)
	if err != nil {
		return statusURL
	}

	return u.Path[strings.LastIndex(u.Path, "/")+1:]
}

func fmtTime(t *time.Time) string {
	if t == nil {
		return ""
	}

	return t.UTC().Format(time.RFC3339Nano)
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}

	return *p
}

const (
	ehGroup     = "rt-rg-eventhub"
	ehNamespace = "rtehnamespace"
	ehHub       = "rt-hub"
	ehConsumer  = "rt-workers"
	ehRule      = "rt-send"
	ehRootRule  = "RootManageSharedAccessKey"
)

func azEventHubCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, ehGroup, nil); err != nil {
		return nil, err
	}

	ns, err := armeventhub.NewNamespacesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := ns.BeginCreateOrUpdate(ctx, ehGroup, ehNamespace, armeventhub.EHNamespace{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		SKU: &armeventhub.SKU{
			Name: to.Ptr(armeventhub.SKUNameStandard), Tier: to.Ptr(armeventhub.SKUTierStandard), Capacity: to.Ptr[int32](2),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	hubs, err := armeventhub.NewEventHubsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := hubs.CreateOrUpdate(ctx, ehGroup, ehNamespace, ehHub, armeventhub.Eventhub{
		Properties: &armeventhub.Properties{PartitionCount: to.Ptr[int64](3), MessageRetentionInDays: to.Ptr[int64](2)},
	}, nil); err != nil {
		return nil, err
	}

	if _, err := hubs.CreateOrUpdateAuthorizationRule(ctx, ehGroup, ehNamespace, ehHub, ehRule, armeventhub.AuthorizationRule{
		Properties: &armeventhub.AuthorizationRuleProperties{Rights: []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsListen)}},
	}, nil); err != nil {
		return nil, err
	}

	cgs, err := armeventhub.NewConsumerGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := cgs.CreateOrUpdate(ctx, ehGroup, ehNamespace, ehHub, ehConsumer, armeventhub.ConsumerGroup{
		Properties: &armeventhub.ConsumerGroupProperties{UserMetadata: to.Ptr("team-a")},
	}, nil); err != nil {
		return nil, err
	}

	if _, err := ns.CreateOrUpdateAuthorizationRule(ctx, ehGroup, ehNamespace, ehRule, armeventhub.AuthorizationRule{
		Properties: &armeventhub.AuthorizationRuleProperties{Rights: []*armeventhub.AccessRights{to.Ptr(armeventhub.AccessRightsSend)}},
	}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": ehGroup}, nil
}

// azEventHubWant is what azEventHubCreate wrote, as azEventHubRead reports it.
func azEventHubWant() servetest.Observed {
	return servetest.Observed{
		"consumerGroup.name":                    `"rt-workers"`,
		"consumerGroup.properties.userMetadata": `"team-a"`,
		"hub.name":                              `"rt-hub"`,
		"hub.properties.messageRetentionInDays": "2",
		"hub.properties.partitionCount":         "3",
		"hubRule.keys.keyName":                  `"rt-send"`,
		"namespace.location":                    `"eastus"`,
		"namespace.name":                        `"rtehnamespace"`,
		"namespace.sku.capacity":                "2",
		"namespace.sku.name":                    `"Standard"`,
		"namespace.sku.tier":                    `"Standard"`,
		"namespace.tags.env":                    `"prod"`,
		"rule.name":                             `"rt-send"`,
	}
}

// azEventHubRead reads every resource of the row, and the keys of the
// namespace rules and the hub rule: generated keys must survive too.
func azEventHubRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	g := r["group"]

	ns, err := armeventhub.NewNamespacesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	hubs, err := armeventhub.NewEventHubsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	cgs, err := armeventhub.NewConsumerGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	reads := []modelRead{
		{"namespace", func() (any, error) {
			v, err := ns.Get(ctx, g, ehNamespace, nil)
			return v.EHNamespace, err
		}},
		{"hub", func() (any, error) {
			v, err := hubs.Get(ctx, g, ehNamespace, ehHub, nil)
			return v.Eventhub, err
		}},
		{"consumerGroup", func() (any, error) {
			v, err := cgs.Get(ctx, g, ehNamespace, ehHub, ehConsumer, nil)
			return v.ConsumerGroup, err
		}},
		{"rule", func() (any, error) {
			v, err := ns.GetAuthorizationRule(ctx, g, ehNamespace, ehRule, nil)
			return v.AuthorizationRule, err
		}},
		{"rule.keys", func() (any, error) {
			v, err := ns.ListKeys(ctx, g, ehNamespace, ehRule, nil)
			return v.AccessKeys, err
		}},
		{"rootRule.keys", func() (any, error) {
			v, err := ns.ListKeys(ctx, g, ehNamespace, ehRootRule, nil)
			return v.AccessKeys, err
		}},
		{"hubRule.keys", func() (any, error) {
			v, err := hubs.ListKeys(ctx, g, ehNamespace, ehHub, ehRule, nil)
			return v.AccessKeys, err
		}},
	}

	return observeAll(reads)
}

// modelRead is one SDK read of a row: get returns the model, whose leaves
// go into the row's Observed under prefix.
type modelRead struct {
	prefix string
	get    func() (any, error)
}

// observeAll runs each read and adds its model under its prefix; the first
// failed read ends it, as not found when it is a 404.
func observeAll(reads []modelRead) (servetest.Observed, error) {
	obs := servetest.Observed{}

	for _, rd := range reads {
		v, err := rd.get()
		if err != nil {
			return nil, notFound(err)
		}

		if err := observe(obs, rd.prefix, v); err != nil {
			return nil, err
		}
	}

	return obs, nil
}

const (
	synGroup     = "rt-rg-synapse"
	synWorkspace = "rtsynapsews"
	synSQLPool   = "rtdwpool"
	synSpark     = "rtspark"
	synRuntime   = "rt-managed-ir"
)

func azSynapseCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, synGroup, nil); err != nil {
		return nil, err
	}

	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ws, err := f.NewWorkspacesClient().BeginCreateOrUpdate(ctx, synGroup, synWorkspace, armsynapse.Workspace{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		Properties: &armsynapse.WorkspaceProperties{
			DefaultDataLakeStorage: &armsynapse.DataLakeStorageAccountDetails{
				AccountURL: to.Ptr("https://rtlake.dfs.core.windows.net"), Filesystem: to.Ptr("synapsefs"),
			},
			SQLAdministratorLogin: to.Ptr("sqladmin"),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := ws.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	if err := azSynapseChildren(ctx, f); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": synGroup}, nil
}

// azSynapseWant is what azSynapseCreate wrote, as azSynapseRead reports it.
func azSynapseWant() servetest.Observed {
	return servetest.Observed{
		"integrationRuntime.name":                                `"rt-managed-ir"`,
		"integrationRuntime.properties.description":              `"managed IR"`,
		"sparkPool.location":                                     `"eastus"`,
		"sparkPool.name":                                         `"rtspark"`,
		"sparkPool.properties.nodeCount":                         "3",
		"sparkPool.properties.sparkVersion":                      `"3.3"`,
		"sqlPool.location":                                       `"eastus"`,
		"sqlPool.name":                                           `"rtdwpool"`,
		"sqlPool.properties.collation":                           `"SQL_Latin1_General_CP1_CI_AS"`,
		"sqlPool.sku.name":                                       `"DW100c"`,
		"workspace.location":                                     `"eastus"`,
		"workspace.name":                                         `"rtsynapsews"`,
		"workspace.properties.defaultDataLakeStorage.accountUrl": `"https://rtlake.dfs.core.windows.net"`,
		"workspace.properties.defaultDataLakeStorage.filesystem": `"synapsefs"`,
		"workspace.properties.sqlAdministratorLogin":             `"sqladmin"`,
		"workspace.tags.env":                                     `"prod"`,
	}
}

// azSynapseChildren makes a paused SQL pool, a Spark pool and a managed
// integration runtime under the row's workspace.
func azSynapseChildren(ctx context.Context, f *armsynapse.ClientFactory) error {
	pools := f.NewSQLPoolsClient()

	sp, err := pools.BeginCreate(ctx, synGroup, synWorkspace, synSQLPool, armsynapse.SQLPool{
		Location:   to.Ptr(azLocation),
		SKU:        &armsynapse.SKU{Name: to.Ptr("DW100c"), Tier: to.Ptr("DataWarehouse")},
		Properties: &armsynapse.SQLPoolResourceProperties{Collation: to.Ptr("SQL_Latin1_General_CP1_CI_AS")},
	}, nil)
	if err != nil {
		return err
	}

	if _, err := sp.PollUntilDone(ctx, azPollOpts()); err != nil {
		return err
	}

	pause, err := pools.BeginPause(ctx, synGroup, synWorkspace, synSQLPool, nil)
	if err != nil {
		return err
	}

	if _, err := pause.PollUntilDone(ctx, azPollOpts()); err != nil {
		return err
	}

	spark, err := f.NewBigDataPoolsClient().BeginCreateOrUpdate(ctx, synGroup, synWorkspace, synSpark, armsynapse.BigDataPoolResourceInfo{
		Location: to.Ptr(azLocation),
		Properties: &armsynapse.BigDataPoolResourceProperties{
			NodeCount: to.Ptr[int32](3), NodeSize: to.Ptr(armsynapse.NodeSizeSmall),
			NodeSizeFamily: to.Ptr(armsynapse.NodeSizeFamilyMemoryOptimized), SparkVersion: to.Ptr("3.3"),
		},
	}, nil)
	if err != nil {
		return err
	}

	if _, err := spark.PollUntilDone(ctx, azPollOpts()); err != nil {
		return err
	}

	ir, err := f.NewIntegrationRuntimesClient().BeginCreate(ctx, synGroup, synWorkspace, synRuntime, armsynapse.IntegrationRuntimeResource{
		Properties: &armsynapse.ManagedIntegrationRuntime{
			Type: to.Ptr(armsynapse.IntegrationRuntimeTypeManaged), Description: to.Ptr("managed IR"),
		},
	}, nil)
	if err != nil {
		return err
	}

	_, err = ir.PollUntilDone(ctx, azPollOpts())

	return err
}

func azSynapseRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	g := r["group"]

	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	reads := []modelRead{
		{"workspace", func() (any, error) {
			v, err := f.NewWorkspacesClient().Get(ctx, g, synWorkspace, nil)
			return v.Workspace, err
		}},
		{"sqlPool", func() (any, error) {
			v, err := f.NewSQLPoolsClient().Get(ctx, g, synWorkspace, synSQLPool, nil)
			return v.SQLPool, err
		}},
		{"sparkPool", func() (any, error) {
			v, err := f.NewBigDataPoolsClient().Get(ctx, g, synWorkspace, synSpark, nil)
			return v.BigDataPoolResourceInfo, err
		}},
		{"integrationRuntime", func() (any, error) {
			v, err := f.NewIntegrationRuntimesClient().Get(ctx, g, synWorkspace, synRuntime, nil)
			return v.IntegrationRuntimeResource, err
		}},
	}

	return observeAll(reads)
}

const (
	sqlControlGroup     = "rt-rg-synapse-sqlctl"
	sqlControlWorkspace = "rtsqlctlws"
)

// azSQLControlCreate makes a workspace and lets its managed identity control
// the SQL pools, which a new workspace does not.
func azSQLControlCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, sqlControlGroup, nil); err != nil {
		return nil, err
	}

	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ws, err := f.NewWorkspacesClient().BeginCreateOrUpdate(ctx, sqlControlGroup, sqlControlWorkspace, armsynapse.Workspace{
		Location: to.Ptr(azLocation),
		Identity: &armsynapse.ManagedIdentity{Type: to.Ptr(armsynapse.ResourceIdentityTypeSystemAssigned)},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := ws.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	set, err := f.NewWorkspaceManagedIdentitySQLControlSettingsClient().BeginCreateOrUpdate(ctx, sqlControlGroup, sqlControlWorkspace,
		armsynapse.ManagedIdentitySQLControlSettingsModel{
			Properties: &armsynapse.ManagedIdentitySQLControlSettingsModelProperties{
				GrantSQLControlToManagedIdentity: &armsynapse.ManagedIdentitySQLControlSettingsModelPropertiesGrantSQLControlToManagedIdentity{
					DesiredState: to.Ptr(armsynapse.DesiredStateEnabled),
				},
			},
		}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := set.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": sqlControlGroup, "workspace": sqlControlWorkspace}, nil
}

// azSQLControlWant is what azSQLControlCreate wrote, as azSQLControlRead
// reports it. The actual state follows the desired one.
func azSQLControlWant() servetest.Observed {
	return servetest.Observed{
		"setting.name": `"default"`,
		"setting.properties.grantSqlControlToManagedIdentity.actualState":  `"Enabled"`,
		"setting.properties.grantSqlControlToManagedIdentity.desiredState": `"Enabled"`,
	}
}

func azSQLControlRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	return observeAll([]modelRead{{"setting", func() (any, error) {
		v, err := f.NewWorkspaceManagedIdentitySQLControlSettingsClient().Get(ctx, r["group"], r["workspace"], nil)
		return v.ManagedIdentitySQLControlSettingsModel, err
	}}})
}

const (
	fwRuleGroup     = "rt-rg-synapse-fw"
	fwRuleWorkspace = "rtfwrulews"
	fwRuleName      = "rt-office"
)

// azFirewallRuleCreate makes a workspace that lets one address range in.
func azFirewallRuleCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, fwRuleGroup, nil); err != nil {
		return nil, err
	}

	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	ws, err := f.NewWorkspacesClient().BeginCreateOrUpdate(ctx, fwRuleGroup, fwRuleWorkspace,
		armsynapse.Workspace{Location: to.Ptr(azLocation)}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := ws.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	rule, err := f.NewIPFirewallRulesClient().BeginCreateOrUpdate(ctx, fwRuleGroup, fwRuleWorkspace, fwRuleName,
		armsynapse.IPFirewallRuleInfo{Properties: &armsynapse.IPFirewallRuleProperties{
			StartIPAddress: to.Ptr("10.1.0.1"), EndIPAddress: to.Ptr("10.1.0.20"),
		}}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := rule.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": fwRuleGroup, "workspace": fwRuleWorkspace, "rule": fwRuleName}, nil
}

// azFirewallRuleWant is what azFirewallRuleCreate wrote, as azFirewallRuleRead
// reports it.
func azFirewallRuleWant() servetest.Observed {
	return servetest.Observed{
		"list.value.0.name":              `"rt-office"`,
		"rule.name":                      `"rt-office"`,
		"rule.properties.endIpAddress":   `"10.1.0.20"`,
		"rule.properties.startIpAddress": `"10.1.0.1"`,
	}
}

func azFirewallRuleRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armsynapse.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	c := f.NewIPFirewallRulesClient()

	return observeAll([]modelRead{
		{"rule", func() (any, error) {
			v, err := c.Get(ctx, r["group"], r["workspace"], r["rule"], nil)
			return v.IPFirewallRuleInfo, err
		}},
		{"list", func() (any, error) {
			v, err := c.NewListByWorkspacePager(r["group"], r["workspace"], nil).NextPage(ctx)
			return v.IPFirewallRuleInfoListResult, err
		}},
	})
}

const (
	vnetGroup  = "rt-rg-vnet"
	vnetName   = "rt-vnet"
	vnetSubnet = "rt-subnet"
)

func azVNetCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, vnetGroup, nil); err != nil {
		return nil, err
	}

	c, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := c.BeginCreateOrUpdate(ctx, vnetGroup, vnetName, armnetwork.VirtualNetwork{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.30.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name: to.Ptr(vnetSubnet), Properties: &armnetwork.SubnetPropertiesFormat{AddressPrefix: to.Ptr("10.30.1.0/24")},
			}},
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": vnetGroup, "vnet": vnetName, "subnet": vnetSubnet}, nil
}

// azVNetWant is what azVNetCreate wrote, as azVNetRead reports it.
func azVNetWant() servetest.Observed {
	return servetest.Observed{
		"subnet.name":                     `"rt-subnet"`,
		"subnet.properties.addressPrefix": `"10.30.1.0/24"`,
		"vnet.location":                   `"eastus"`,
		"vnet.name":                       `"rt-vnet"`,
		"vnet.properties.addressSpace.addressPrefixes.0": `"10.30.0.0/16"`,
		"vnet.tags.env": `"prod"`,
	}
}

func azVNetRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	vc, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	v, err := vc.Get(ctx, r["group"], r["vnet"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	sc, err := armnetwork.NewSubnetsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	s, err := sc.Get(ctx, r["group"], r["vnet"], r["subnet"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "vnet", v.VirtualNetwork, "properties.subnets"); err != nil {
		return nil, err
	}

	return obs, observe(obs, "subnet", s.Subnet)
}

const (
	sqlGroup    = "rt-rg-sql"
	sqlServer   = "rt-sql-server"
	sqlDatabase = "rtdb"
)

func azSQLCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, sqlGroup, nil); err != nil {
		return nil, err
	}

	f, err := armsql.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	sp, err := f.NewServersClient().BeginCreateOrUpdate(ctx, sqlGroup, sqlServer, armsql.Server{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		Properties: &armsql.ServerProperties{
			AdministratorLogin: to.Ptr("rtadmin"), AdministratorLoginPassword: to.Ptr("not-a-secret-Rt1"), Version: to.Ptr("12.0"),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := sp.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	dp, err := f.NewDatabasesClient().BeginCreateOrUpdate(ctx, sqlGroup, sqlServer, sqlDatabase, armsql.Database{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"team": to.Ptr("data")},
		SKU: &armsql.SKU{Name: to.Ptr("S0"), Tier: to.Ptr("Standard")},
		Properties: &armsql.DatabaseProperties{
			Collation: to.Ptr("SQL_Latin1_General_CP1_CI_AS"), MaxSizeBytes: to.Ptr[int64](268435456000),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := dp.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": sqlGroup, "server": sqlServer, "database": sqlDatabase}, nil
}

// azSQLWant is what azSQLCreate wrote, as azSQLRead reports it.
func azSQLWant() servetest.Observed {
	return servetest.Observed{
		"database.location":                    `"eastus"`,
		"database.name":                        `"rtdb"`,
		"database.properties.collation":        `"SQL_Latin1_General_CP1_CI_AS"`,
		"database.properties.maxSizeBytes":     "268435456000",
		"database.sku.name":                    `"S0"`,
		"database.sku.tier":                    `"Standard"`,
		"database.tags.team":                   `"data"`,
		"server.location":                      `"eastus"`,
		"server.name":                          `"rt-sql-server"`,
		"server.properties.administratorLogin": `"rtadmin"`,
		"server.properties.version":            `"12.0"`,
		"server.tags.env":                      `"prod"`,
	}
}

func azSQLRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	f, err := armsql.NewClientFactory(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	s, err := f.NewServersClient().Get(ctx, r["group"], r["server"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	d, err := f.NewDatabasesClient().Get(ctx, r["group"], r["server"], r["database"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "server", s.Server); err != nil {
		return nil, err
	}

	return obs, observe(obs, "database", d.Database)
}

const (
	kvGroup  = "rt-rg-keyvault"
	kvVault  = "rt-kv-vault"
	kvSecret = "db-password"
	kvValue  = "kept across the round trip"
)

func azSecretsClient(inst *servetest.Instance, vault string) (*azsecrets.Client, error) {
	return azsecrets.NewClient(inst.URL[servetest.Azure]+"/"+vault, sdkCred(), &azsecrets.ClientOptions{
		ClientOptions:                        azureOpts(inst).ClientOptions,
		DisableChallengeResourceVerification: true,
	})
}

func azKeyVaultCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, kvGroup, nil); err != nil {
		return nil, err
	}

	c, err := armkeyvault.NewVaultsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := c.BeginCreateOrUpdate(ctx, kvGroup, kvVault, armkeyvault.VaultCreateOrUpdateParameters{
		Location: to.Ptr(azLocation), Tags: map[string]*string{"env": to.Ptr("prod")},
		Properties: &armkeyvault.VaultProperties{
			TenantID:       to.Ptr(azureTenant),
			SKU:            &armkeyvault.SKU{Family: to.Ptr(armkeyvault.SKUFamilyA), Name: to.Ptr(armkeyvault.SKUNameStandard)},
			AccessPolicies: []*armkeyvault.AccessPolicyEntry{}, EnableRbacAuthorization: to.Ptr(true),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	sc, err := azSecretsClient(e.Inst, kvVault)
	if err != nil {
		return nil, err
	}

	if _, err := sc.SetSecret(ctx, kvSecret, azsecrets.SetSecretParameters{
		Value: to.Ptr(kvValue), ContentType: to.Ptr("text/plain"), Tags: map[string]*string{"team": to.Ptr("data")},
	}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": kvGroup, "vault": kvVault, "secret": kvSecret}, nil
}

// azKeyVaultWant is what azKeyVaultCreate wrote, as azKeyVaultRead reports it.
func azKeyVaultWant() servetest.Observed {
	return servetest.Observed{
		"secret.contentType": "text/plain",
		"secret.tags.team":   "data",
		"secret.value":       kvValue,
		"vault.location":     `"eastus"`,
		"vault.name":         `"rt-kv-vault"`,
		"vault.properties.enableRbacAuthorization": "true",
		"vault.properties.sku.family":              `"A"`,
		"vault.properties.sku.name":                `"standard"`,
		"vault.properties.tenantId":                strconv.Quote(azureTenant),
		"vault.tags.env":                           `"prod"`,
	}
}

func azKeyVaultRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := armkeyvault.NewVaultsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	v, err := c.Get(ctx, r["group"], r["vault"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	if err := observe(obs, "vault", v.Vault); err != nil {
		return nil, err
	}

	sc, err := azSecretsClient(e.Inst, r["vault"])
	if err != nil {
		return nil, err
	}

	s, err := sc.GetSecret(ctx, r["secret"], "", nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs["secret.value"], obs["secret.contentType"] = deref(s.Value), deref(s.ContentType)
	obs["secret.version"], obs["secret.tags.team"] = s.ID.Version(), deref(s.Tags["team"])

	if s.Attributes != nil && s.Attributes.Created != nil {
		obs["secret.created"] = s.Attributes.Created.UTC().Format(time.RFC3339Nano)
	}

	return obs, nil
}

const (
	metricsRowGroup     = "rt-rg-metrics"
	metricsRowAccount   = "rtmetricsacct"
	metricsRowContainer = "rt-metrics"
)

// azMetricsCreate writes one blob of an own storage account and reads it
// twice: the blob service sends the metrics of each call.
func azMetricsCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, metricsRowGroup, nil); err != nil {
		return nil, err
	}

	id, err := azStorageAccount(ctx, e.Inst, metricsRowGroup, metricsRowAccount)
	if err != nil {
		return nil, err
	}

	c, err := azMetricsBlobs(e.Inst)
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateContainer(ctx, metricsRowContainer, nil); err != nil {
		return nil, err
	}

	if _, err := c.UploadBuffer(ctx, metricsRowContainer, blobRowKey, []byte(blobRowBody), nil); err != nil {
		return nil, err
	}

	for range 2 {
		if err := azMetricsGet(ctx, c); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{"account": id}, nil
}

func azMetricsBlobs(inst *servetest.Instance) (*azblob.Client, error) {
	return azblob.NewClientWithNoCredential(inst.URL[servetest.Azure]+"/"+metricsRowAccount+"/",
		&azblob.ClientOptions{ClientOptions: azureOpts(inst).ClientOptions})
}

func azMetricsGet(ctx context.Context, c *azblob.Client) error {
	out, err := c.DownloadStream(ctx, metricsRowContainer, blobRowKey, nil)
	if err != nil {
		return err
	}

	return drain(out.Body)
}

// azMetricsWant is what azMetricsCreate's calls sent, as azMetricsRead reports it.
func azMetricsWant() servetest.Observed {
	return servetest.Observed{"Ingress": "36 Bytes", "Egress": "72 Bytes"}
}

func azMetricsRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := armmonitor.NewMetricsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	res, err := c.List(ctx, r["account"], &armmonitor.MetricsClientListOptions{
		Metricnames: to.Ptr("Ingress,Egress"), Aggregation: to.Ptr("total"), Interval: to.Ptr("FULL"),
		Timespan: to.Ptr(now.Add(-24*time.Hour).Format(time.RFC3339) + "/" + now.Add(time.Hour).Format(time.RFC3339)),
	})
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}

	for _, m := range res.Value {
		for _, series := range m.Timeseries {
			for _, p := range series.Data {
				if p.Total != nil && m.Unit != nil {
					obs[deref(m.Name.Value)] = fmt.Sprintf("%v %s", *p.Total, *m.Unit)
				}
			}
		}
	}

	if len(obs) == 0 {
		return nil, fmt.Errorf("metrics of %s: %w", r["account"], servetest.ErrNotFound)
	}

	return obs, nil
}

// azMetricsCheck reads the blob once more: the restored series goes on.
func azMetricsCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	before, err := azMetricsRead(ctx, e, r)
	if err != nil {
		return err
	}

	c, err := azMetricsBlobs(e.Inst)
	if err != nil {
		return err
	}

	if err := azMetricsGet(ctx, c); err != nil {
		return err
	}

	after, err := azMetricsRead(ctx, e, r)
	if err != nil {
		return err
	}

	if before["Egress"] != "72 Bytes" || after["Egress"] != "108 Bytes" {
		return fmt.Errorf("%w: Egress is %q before one more read and %q after it", errMismatch, before["Egress"], after["Egress"])
	}

	return nil
}

const (
	s53Group    = "rt-rg-activity"
	s53Identity = "rt-activity-identity"
)

// azActivityCreate writes one resource, which the Activity Log records.
func azActivityCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, s53Group, nil); err != nil {
		return nil, err
	}

	c, err := armmsi.NewUserAssignedIdentitiesClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateOrUpdate(ctx, s53Group, s53Identity, armmsi.Identity{Location: to.Ptr(azLocation)}, nil); err != nil {
		return nil, err
	}

	return servetest.Ref{"since": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, nil
}

// azActivityWant is the event of azActivityCreate, as azActivityRead reports it.
func azActivityWant() servetest.Observed {
	return servetest.Observed{
		"events":    "4", // the group and the identity, each Started and Succeeded
		"operation": "Microsoft.ManagedIdentity/userAssignedIdentities/write",
		"resource": "/subscriptions/" + azureSubscription + "/resourceGroups/" + s53Group +
			"/providers/Microsoft.ManagedIdentity/userAssignedIdentities/" + s53Identity,
		"status": "Succeeded",
	}
}

func azActivityRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	c, err := armmonitor.NewActivityLogsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	var events []*armmonitor.EventData

	filter := fmt.Sprintf("eventTimestamp ge '%s' and resourceGroupName eq '%s'", r["since"], s53Group)
	for pager := c.NewListPager(filter, nil); pager.More(); {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, err
		}

		events = append(events, page.Value...)
	}

	if len(events) == 0 {
		return nil, fmt.Errorf("activity log of %s: %w", s53Group, servetest.ErrNotFound)
	}

	ev := events[0]

	return servetest.Observed{
		"events": strconv.Itoa(len(events)), "operation": deref(ev.OperationName.Value), "resource": deref(ev.ResourceID),
		"status": deref(ev.Status.Value), "id": deref(ev.EventDataID), "caller": deref(ev.Caller),
		"time": ev.EventTimestamp.UTC().Format(time.RFC3339Nano),
	}, nil
}

const failedEventGroup = "rt-rg-failed-event"

// azFailedEventCreate leaves a refused write in the Activity Log.
func azFailedEventCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, failedEventGroup, nil); err != nil {
		return nil, err
	}

	c, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	_, err = c.BeginCreateOrUpdate(ctx, failedEventGroup, "rt-refused", armnetwork.VirtualNetwork{
		Location: to.Ptr(azLocation),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("not-a-prefix")}},
		},
	}, nil)
	if httpStatusOf(err) != http.StatusBadRequest {
		return nil, fmt.Errorf("%w: a vnet with a bad prefix: %v, want 400", errUnexpected, err)
	}

	return servetest.Ref{}, nil
}

// azFailedEventWant is what azFailedEventCreate left, as azFailedEventRead
// reports it.
func azFailedEventWant() servetest.Observed {
	return servetest.Observed{"operation": vnetWrite, "status": "Failed", "level": "Error"}
}

func azFailedEventRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	events, err := activityEvents(ctx, e.Inst, sdkCred(), failedEventGroup)
	if err != nil {
		return nil, err
	}

	if len(events) == 0 {
		return nil, fmt.Errorf("activity log of %s: %w", failedEventGroup, servetest.ErrNotFound)
	}

	ev := events[len(events)-1]

	return servetest.Observed{
		"operation": operationOf(ev), "status": deref(ev.Status.Value), "level": deref((*string)(ev.Level)),
		"correlation": deref(ev.CorrelationID), "id": deref(ev.EventDataID),
	}, nil
}

const (
	whatIfGroup    = "rt-rg-whatif"
	invokeGroup    = "rt-rg-invoke"
	invokeCluster  = "rt-cassandra"
	invokePassword = "Kept-Passw0rd!"
)

// azWhatIfCreate is S43: it starts a what-if preview and keeps the URL its
// result is read from.
func azWhatIfCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, whatIfGroup, nil); err != nil {
		return nil, err
	}

	c, err := armresources.NewDeploymentsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	var first *http.Response

	_, err = c.BeginWhatIf(runtime.WithCaptureResponse(ctx, &first), whatIfGroup, "preview", armresources.DeploymentWhatIf{
		Properties: &armresources.DeploymentWhatIfProperties{
			Mode: to.Ptr(armresources.DeploymentModeIncremental),
			Template: json.RawMessage(`{
				"$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
				"contentVersion": "1.0.0.0",
				"resources": [{
					"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "previewed", "location": "eastus",
					"properties": {"addressSpace": {"addressPrefixes": ["10.70.0.0/16"]}}
				}]
			}`),
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	return azOperationRef(first)
}

func azWhatIfWant() servetest.Observed {
	return servetest.Observed{
		"result.status":                          `"Succeeded"`,
		"result.properties.changes.0.changeType": `"Create"`,
		"result.properties.changes.0.after.name": `"previewed"`,
	}
}

// azInvokeCreate is S47: it runs a nodetool command on a Managed Cassandra
// cluster and keeps the URL its output is read from.
func azInvokeCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, invokeGroup, nil); err != nil {
		return nil, err
	}

	c, err := armcosmos.NewCassandraClustersClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := c.BeginCreateUpdate(ctx, invokeGroup, invokeCluster, armcosmos.ClusterResource{
		Location: to.Ptr(azLocation),
		Properties: &armcosmos.ClusterResourceProperties{
			CassandraVersion:              to.Ptr("4.0"),
			InitialCassandraAdminPassword: to.Ptr(invokePassword),
			DelegatedManagementSubnetID: to.Ptr(azGroupID(invokeGroup) +
				"/providers/Microsoft.Network/virtualNetworks/v/subnets/s"),
		},
	}, nil)
	if err := azWait(ctx, p, err); err != nil {
		return nil, err
	}

	var first *http.Response

	if _, err := c.BeginInvokeCommand(runtime.WithCaptureResponse(ctx, &first), invokeGroup, invokeCluster,
		armcosmos.CommandPostBody{Command: to.Ptr("nodetool status"), Host: to.Ptr("10.0.0.4")}, nil); err != nil {
		return nil, err
	}

	return azOperationRef(first)
}

func azInvokeWant() servetest.Observed {
	return servetest.Observed{"result.commandOutput": `"executed \"nodetool status\" on 10.0.0.4"`}
}

func azOperationRef(first *http.Response) (servetest.Ref, error) {
	loc := first.Header.Get("Location")
	if first.StatusCode != http.StatusAccepted || loc == "" {
		return nil, fmt.Errorf("%w: answered %d, Location %q; want 202 and a Location", errMismatch, first.StatusCode, loc)
	}

	return servetest.Ref{"location": loc}, nil
}

// azOperationRead reads the result of an operation from its Location.
func azOperationRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet, r["location"], "", http.StatusOK)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "result", json.RawMessage(b))
}

const (
	stagedRowContainer = "rt-staged"
	stagedRowBlob      = "staged.txt"
	stagedRowBody      = "one block staged before the round trip"
)

func stagedBlockID() string { return base64.StdEncoding.EncodeToString([]byte("block-000001")) }

func azStagedBlob(inst *servetest.Instance) (*blockblob.Client, error) {
	c, err := azBlobClient(inst)
	if err != nil {
		return nil, err
	}

	return c.ServiceClient().NewContainerClient(stagedRowContainer).NewBlockBlobClient(stagedRowBlob), nil
}

// azStagedCreate stages one block and does not commit it.
func azStagedCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azureEnsureSubscription(ctx, e.Inst); err != nil {
		return nil, err
	}

	c, err := azBlobClient(e.Inst)
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateContainer(ctx, stagedRowContainer, nil); err != nil {
		return nil, err
	}

	bb, err := azStagedBlob(e.Inst)
	if err != nil {
		return nil, err
	}

	_, err = bb.StageBlock(ctx, stagedBlockID(), streaming.NopCloser(strings.NewReader(stagedRowBody)), nil)

	return servetest.Ref{"blob": stagedRowBlob}, err
}

// azStagedWant is what azStagedCreate wrote, as azStagedRead reports it.
func azStagedWant() servetest.Observed {
	return servetest.Observed{"uncommitted." + stagedBlockID(): fmt.Sprint(len(stagedRowBody))}
}

func azStagedRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	bb, err := azStagedBlob(e.Inst)
	if err != nil {
		return nil, err
	}

	out, err := bb.GetBlockList(ctx, blockblob.BlockListTypeAll, nil)
	if err != nil {
		return nil, notFound(err)
	}

	obs := servetest.Observed{}
	for _, b := range out.UncommittedBlocks {
		obs["uncommitted."+deref(b.Name)] = fmt.Sprint(deref64(b.Size))
	}

	return obs, nil
}

// azStagedCheck commits the staged block and downloads the blob.
func azStagedCheck(ctx context.Context, e *servetest.Env, _ servetest.Ref) error {
	bb, err := azStagedBlob(e.Inst)
	if err != nil {
		return err
	}

	if _, err := bb.CommitBlockList(ctx, []string{stagedBlockID()}, nil); err != nil {
		return err
	}

	out, err := bb.DownloadStream(ctx, nil)
	if err != nil {
		return err
	}
	defer out.Body.Close()

	b, err := io.ReadAll(out.Body)
	if err != nil {
		return err
	}

	if string(b) != stagedRowBody {
		return fmt.Errorf("%w: blob body %q, want %q", errMismatch, b, stagedRowBody)
	}

	return nil
}

const (
	tableName      = "rttable"
	tablePartition = "org"
	tableRow       = "alice"
	tableVisits    = 9007199254740993 // no float64 holds it
)

func azTableClient(inst *servetest.Instance) (*aztables.ServiceClient, error) {
	return aztables.NewServiceClientWithNoCredential(inst.URL[servetest.Azure]+"/",
		&aztables.ClientOptions{ClientOptions: azureOpts(inst).ClientOptions})
}

// azTableEntity is the entity of the Table Storage row, in the given color.
func azTableEntity(color string) ([]byte, error) {
	return json.Marshal(aztables.EDMEntity{
		Entity:     aztables.Entity{PartitionKey: tablePartition, RowKey: tableRow},
		Properties: map[string]any{"Color": color, "Visits": aztables.EDMInt64(tableVisits), "Active": true},
	})
}

func azTableCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azureEnsureSubscription(ctx, e.Inst); err != nil {
		return nil, err
	}

	c, err := azTableClient(e.Inst)
	if err != nil {
		return nil, err
	}

	if _, err := c.CreateTable(ctx, tableName, nil); err != nil {
		return nil, err
	}

	entity, err := azTableEntity("blue")
	if err != nil {
		return nil, err
	}

	if _, err := c.NewClient(tableName).AddEntity(ctx, entity, nil); err != nil {
		return nil, err
	}

	_, stamp, err := azTableGet(ctx, e)

	return servetest.Ref{"timestamp": stamp.Format(time.RFC3339Nano)}, err
}

// azTableGet reads the entity with its ETag and its Timestamp.
func azTableGet(ctx context.Context, e *servetest.Env) (map[string]any, time.Time, error) {
	c, err := azTableClient(e.Inst)
	if err != nil {
		return nil, time.Time{}, err
	}

	got, err := c.NewClient(tableName).GetEntity(ctx, tablePartition, tableRow, nil)
	if err != nil {
		return nil, time.Time{}, notFound(err)
	}

	var props map[string]any
	if err := json.Unmarshal(got.Value, &props); err != nil {
		return nil, time.Time{}, err
	}

	delete(props, "odata.metadata") // names the listener's port

	props["header.etag"] = string(got.ETag)
	stamp, _ := props["Timestamp"].(string)
	at, err := time.Parse(time.RFC3339Nano, stamp)

	return props, at, err
}

func azTableRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	props, _, err := azTableGet(ctx, e)
	if err != nil {
		return nil, err
	}

	obs := servetest.Observed{}

	return obs, observe(obs, "entity", props)
}

// azTableWant is what azTableCreate wrote, as azTableRead reports it.
func azTableWant() servetest.Observed {
	return servetest.Observed{
		"entity.PartitionKey": strconv.Quote(tablePartition), "entity.RowKey": strconv.Quote(tableRow),
		"entity.Color": `"blue"`, "entity.Active": "true", "entity.Visits": strconv.Quote(strconv.Itoa(tableVisits)),
	}
}

// azTableCheck upserts the entity after the round trip: its Timestamp is later
// than the one before, so its ETag is new.
func azTableCheck(ctx context.Context, e *servetest.Env, r servetest.Ref) error {
	c, err := azTableClient(e.Inst)
	if err != nil {
		return err
	}

	entity, err := azTableEntity("red")
	if err != nil {
		return err
	}

	if _, err := c.NewClient(tableName).UpsertEntity(ctx, entity, nil); err != nil {
		return err
	}

	_, at, err := azTableGet(ctx, e)
	if err != nil {
		return err
	}

	if before, err := time.Parse(time.RFC3339Nano, r["timestamp"]); err != nil || !at.After(before) {
		return fmt.Errorf("%w: Timestamp %s after an upsert, want later than %s", errMismatch, at, r["timestamp"])
	}

	return nil
}

const (
	azVMNetGroup = "rt-vm-network"
	azVMNetVM    = "rt-net-vm"
	azVMNetNIC   = "rt-net-nic"
)

func azVMNetID(kind, name string) string {
	return "/subscriptions/" + azureSubscription + "/resourceGroups/" + azVMNetGroup + "/providers/" + kind + "/" + name
}

// azVMNetCreate makes a subnet, a network interface in it and a VM that uses
// the interface.
func azVMNetCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, azVMNetGroup, nil); err != nil {
		return nil, err
	}

	hc := e.Inst.HTTPClient()

	for _, res := range []struct{ id, version, body string }{
		{
			azVMNetID("Microsoft.Network/virtualNetworks", "rt-net"), "2023-09-01",
			`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.71.0.0/16"]},` +
				`"subnets":[{"name":"rt-sub","properties":{"addressPrefix":"10.71.1.0/24"}}]}}`,
		},
		{
			azVMNetID("Microsoft.Network/networkInterfaces", azVMNetNIC), "2023-09-01",
			`{"location":"eastus","properties":{"ipConfigurations":[{"name":"ipconfig1","properties":{"subnet":{"id":"` +
				azVMNetID("Microsoft.Network/virtualNetworks", "rt-net") + `/subnets/rt-sub"}}}]}}`,
		},
		{
			azVMNetID("Microsoft.Compute/virtualMachines", azVMNetVM), "2023-09-01",
			`{"location":"eastus","properties":{"hardwareProfile":{"vmSize":"Standard_B1s"},` +
				`"osProfile":{"computerName":"rt","adminUsername":"azureuser"},"storageProfile":{"imageReference":` +
				`{"publisher":"Canonical","offer":"0001-com-ubuntu-server-jammy","sku":"22_04-lts","version":"latest"}},` +
				`"networkProfile":{"networkInterfaces":[{"id":"` + azVMNetID("Microsoft.Network/networkInterfaces", azVMNetNIC) + `"}]}}}`,
		},
	} {
		url := e.Inst.Listeners()[servetest.Azure] + res.id + "?api-version=" + res.version
		if _, err := restCall(ctx, hc, http.MethodPut, url, res.body, http.StatusOK, http.StatusCreated); err != nil {
			return nil, err
		}
	}

	return servetest.Ref{}, nil
}

func azVMNetWant() servetest.Observed {
	return servetest.Observed{
		"vm.nic":     azVMNetID("Microsoft.Network/networkInterfaces", azVMNetNIC),
		"nic.vm":     azVMNetID("Microsoft.Compute/virtualMachines", azVMNetVM),
		"nic.subnet": azVMNetID("Microsoft.Network/virtualNetworks", "rt-net") + "/subnets/rt-sub",
	}
}

func azVMNetRead(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
	type ref struct {
		ID string `json:"id"`
	}

	var vm struct {
		Properties struct {
			NetworkProfile struct {
				NetworkInterfaces []ref `json:"networkInterfaces"`
			} `json:"networkProfile"`
		} `json:"properties"`
	}

	var nic struct {
		Properties struct {
			VirtualMachine   ref `json:"virtualMachine"`
			IPConfigurations []struct {
				Properties struct {
					Subnet           ref    `json:"subnet"`
					PrivateIPAddress string `json:"privateIPAddress"`
				} `json:"properties"`
			} `json:"ipConfigurations"`
		} `json:"properties"`
	}

	for id, out := range map[string]any{
		azVMNetID("Microsoft.Compute/virtualMachines", azVMNetVM):    &vm,
		azVMNetID("Microsoft.Network/networkInterfaces", azVMNetNIC): &nic,
	} {
		b, err := restCall(ctx, e.Inst.HTTPClient(), http.MethodGet, e.Inst.Listeners()[servetest.Azure]+id+"?api-version=2023-09-01", "", http.StatusOK)
		if err != nil {
			return nil, notFound(err)
		}

		if err := json.Unmarshal(b, out); err != nil {
			return nil, err
		}
	}

	if len(vm.Properties.NetworkProfile.NetworkInterfaces) != 1 || len(nic.Properties.IPConfigurations) != 1 {
		return nil, fmt.Errorf("%w: the VM or its network interface lost its network: %+v %+v", errMismatch, vm, nic)
	}

	conf := nic.Properties.IPConfigurations[0].Properties

	return servetest.Observed{
		"vm.nic": vm.Properties.NetworkProfile.NetworkInterfaces[0].ID, "nic.vm": nic.Properties.VirtualMachine.ID,
		"nic.subnet": conf.Subnet.ID, "nic.ip": conf.PrivateIPAddress,
	}, nil
}

const subnetNSGGroup, subnetNSGVNet, subnetNSGName = "rt-subnet-nsg", "rt-nsg-vnet", "rt-nsg"

// azSubnetNSGCreate puts a network security group on a subnet.
func azSubnetNSGCreate(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
	if err := azGroup(ctx, e.Inst, subnetNSGGroup, nil); err != nil {
		return nil, err
	}

	nsgID, err := azureDenyNSG(ctx, e.Inst, subnetNSGGroup, subnetNSGName, "22")
	if err != nil {
		return nil, err
	}

	c, err := armnetwork.NewVirtualNetworksClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	p, err := c.BeginCreateOrUpdate(ctx, subnetNSGGroup, subnetNSGVNet, armnetwork.VirtualNetwork{
		Location: to.Ptr(azLocation),
		Properties: &armnetwork.VirtualNetworkPropertiesFormat{
			AddressSpace: &armnetwork.AddressSpace{AddressPrefixes: []*string{to.Ptr("10.31.0.0/16")}},
			Subnets: []*armnetwork.Subnet{{
				Name: to.Ptr(vnetSubnet),
				Properties: &armnetwork.SubnetPropertiesFormat{
					AddressPrefix: to.Ptr("10.31.1.0/24"), NetworkSecurityGroup: &armnetwork.SecurityGroup{ID: nsgID},
				},
			}},
		},
	}, nil)
	if err != nil {
		return nil, err
	}

	if _, err := p.PollUntilDone(ctx, azPollOpts()); err != nil {
		return nil, err
	}

	return servetest.Ref{"group": subnetNSGGroup, "vnet": subnetNSGVNet, "subnet": vnetSubnet}, nil
}

func azSubnetNSGWant() servetest.Observed {
	return servetest.Observed{"nsg": subnetNSGName, "subnets": vnetSubnet}
}

// azSubnetNSGRead reads the association from both sides.
func azSubnetNSGRead(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
	sc, err := armnetwork.NewSubnetsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	s, err := sc.Get(ctx, r["group"], r["vnet"], r["subnet"], nil)
	if err != nil {
		return nil, notFound(err)
	}

	gc, err := armnetwork.NewSecurityGroupsClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
	if err != nil {
		return nil, err
	}

	g, err := gc.Get(ctx, r["group"], subnetNSGName, nil)
	if err != nil {
		return nil, notFound(err)
	}

	out := servetest.Observed{"nsg": "", "subnets": ""}

	if s.Properties.NetworkSecurityGroup != nil {
		out["nsg"] = path.Base(deref(s.Properties.NetworkSecurityGroup.ID))
	}

	for _, sub := range g.Properties.Subnets {
		out["subnets"] += path.Base(deref(sub.ID))
	}

	return out, nil
}
