//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appcontainers/armappcontainers/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerregistry/armcontainerregistry"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/sqlvirtualmachine/armsqlvirtualmachine"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// azureComputeRows are the state round-trip rows of the Azure compute and
// container services. A service whose armXXX module is not in go.mod is driven
// through armresources.Client, the SDK's client for any ARM resource type.
// Elastic SAN volume groups and Dev Center projects are not served, so those
// two rows hold the parent resource only.
func azureComputeRows() []servetest.Case {
	return []servetest.Case{
		azRow("azure/acr/registry+webhook+replication", "rt-rg-acr", azACRParts("rt-rg-acr")...),
		acrTokenRow(),
		azRow("azure/aks/cluster+agent-pool+maintenance", "rt-rg-aks", azAKSParts("rt-rg-aks")...),
		azRow("azure/aks/aad-cluster", "rt-rg-aks-aad", azAKSEntraPart("rt-rg-aks-aad")),
		azRow("azure/aro/cluster", "rt-rg-arocompute", azAROParts("rt-rg-arocompute")...),
		azRow("azure/batch/account+pool", "rt-rg-batch", azBatchParts("rt-rg-batch")...),
		azRow("azure/containerapps/environment+app+secret+revision", "rt-rg-capps", azContainerAppParts("rt-rg-capps")...),
		azRow("azure/containerinstances/group+volume", "rt-rg-aci", azContainerGroupParts("rt-rg-aci")...),
		azRow("azure/functions/plan+app+settings", "rt-rg-func", azFunctionParts("rt-rg-func")...),
		azRow("azure/sqlvirtualmachine/sql-vm", "rt-rg-sqlvm", azSQLVMParts("rt-rg-sqlvm")...),
		azRow("azure/elasticsan/san", "rt-rg-esan", azElasticSANParts("rt-rg-esan")...),
		azRow("azure/managedlustre/file-system", "rt-rg-aml", azLustreParts("rt-rg-aml")...),
		azRow("azure/devcenter/dev-center", "rt-rg-devc", azDevCenterParts("rt-rg-devc")...),
		azRow("azure/armdeployments/group-deployment+operations", "rt-rg-deploy", azDeploymentParts("rt-rg-deploy")...),
	}
}

// azPart is one resource of an Azure row: the model its put sends and the call
// that reads it back. Every leaf of sent must come back in the read, but the
// ones skip names (write-only values).
type azPart struct {
	name string
	sent any
	skip []string
	put  azPut
	get  azGet
}

type (
	azPut func(context.Context, *servetest.Env) error
	azGet func(context.Context, *servetest.Env) (any, error)
)

// azRow is a row that creates its parts in order in resource group group and
// reads all of them. Its Want is every value the parts send.
func azRow(name, group string, parts ...azPart) servetest.Case {
	want := servetest.Observed{}

	var wantErr error

	for i := range parts {
		if p := &parts[i]; p.sent != nil && wantErr == nil {
			wantErr = observe(want, p.name, p.sent, p.skip...)
		}
	}

	return servetest.Case{
		Name: name,
		Want: want,
		Create: func(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
			if wantErr != nil {
				return nil, wantErr
			}

			if err := azGroup(ctx, e.Inst, group, nil); err != nil {
				return nil, err
			}

			for i := range parts {
				if parts[i].put == nil {
					continue
				}

				if err := parts[i].put(ctx, e); err != nil {
					return nil, fmt.Errorf("%s: %w", parts[i].name, err)
				}
			}

			return servetest.Ref{"group": group}, nil
		},
		Read: func(ctx context.Context, e *servetest.Env, _ servetest.Ref) (servetest.Observed, error) {
			reads := make([]modelRead, len(parts))
			for i := range parts {
				reads[i] = modelRead{parts[i].name, func() (any, error) { return parts[i].get(ctx, e) }}
			}

			return observeAll(reads)
		},
	}
}

// azClientFunc is the constructor every armXXX client has.
type azClientFunc[C any] func(string, azcore.TokenCredential, *arm.ClientOptions) (*C, error)

// azDo is a put through the client newClient builds.
func azDo[C any](newClient azClientFunc[C], call func(context.Context, *C) error) azPut {
	return func(ctx context.Context, e *servetest.Env) error {
		c, err := newClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
		if err != nil {
			return err
		}

		return call(ctx, c)
	}
}

// azRead is a read through the client newClient builds.
func azRead[C any](newClient azClientFunc[C], call func(context.Context, *C) (any, error)) azGet {
	return func(ctx context.Context, e *servetest.Env) (any, error) {
		c, err := newClient(azureSubscription, sdkCred(), azureOpts(e.Inst))
		if err != nil {
			return nil, err
		}

		return call(ctx, c)
	}
}

// azWait waits for a long-running call to finish.
func azWait[T any](ctx context.Context, p *runtime.Poller[T], err error) error {
	if err != nil {
		return err
	}

	_, err = p.PollUntilDone(ctx, azPollOpts())

	return err
}

// azResource is a part of any ARM type, sent and read with armresources.Client:
// id is its full resource id and api the api-version of its type.
func azResource(name, id, api string, res armresources.GenericResource, skip ...string) azPart {
	return azPart{
		name: name, sent: res, skip: skip,
		put: azDo(armresources.NewClient, func(ctx context.Context, c *armresources.Client) error {
			p, err := c.BeginCreateOrUpdateByID(ctx, id, api, res, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armresources.NewClient, func(ctx context.Context, c *armresources.Client) (any, error) {
			return c.GetByID(ctx, id, api, nil)
		}),
	}
}

// azAction is a read-only part that POSTs the action at id (listKeys and the
// like) and reads its body: a generated secret must survive too.
func azAction(name, id, action, api string) azPart {
	return azPart{name: name, get: func(ctx context.Context, e *servetest.Env) (any, error) {
		c, err := arm.NewClient("cloudemu/cmd/cloudemu", "v0.0.0", sdkCred(), azureOpts(e.Inst))
		if err != nil {
			return nil, err
		}

		req, err := runtime.NewRequest(ctx, http.MethodPost, runtime.JoinPaths(c.Endpoint(), id, action))
		if err != nil {
			return nil, err
		}

		q := req.Raw().URL.Query()
		q.Set("api-version", api)
		req.Raw().URL.RawQuery = q.Encode()

		resp, err := c.Pipeline().Do(req)
		if err != nil {
			return nil, err
		}

		if !runtime.HasStatusCode(resp, http.StatusOK) {
			return nil, runtime.NewResponseError(resp)
		}

		var out any

		return out, runtime.UnmarshalAsJSON(resp, &out)
	}}
}

// azTags is the tag set the rows give a resource.
func azTags(v string) map[string]*string {
	return map[string]*string{"env": to.Ptr("prod"), "row": to.Ptr(v)}
}

const (
	acrRegistry    = "rtacrregistry"
	acrWebhook     = "rthook"
	acrReplication = "westus2"
)

// acrTokenRow keeps a refresh token a registry client got before the round
// trip: the registry still exchanges it for an access token that signs in.
func acrTokenRow() servetest.Case {
	token := func(ctx context.Context, e *servetest.Env, path, form, field string) (string, error) {
		resp, err := rawCall(ctx, e.Inst, http.MethodPost, e.Inst.URL[servetest.Azure]+path, "service="+acrRegistry+".azurecr.io&"+form,
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if err != nil {
			return "", err
		}

		// The registry does not know a token from before a reset.
		if resp.Status == http.StatusUnauthorized && field == "access_token" {
			return "", fmt.Errorf("%w: the token is unknown", servetest.ErrNotFound)
		}

		t, _ := resp.jsonField(field).(string)

		return t, resp.want("POST "+path, http.StatusOK)
	}

	return servetest.Case{
		Name: "azure/acr/refresh-token", EnforceAuth: true, Want: servetest.Observed{"catalog": "200"},
		Gap: &servetest.Gap{Issues: []string{"D2"}, Symptom: `/oauth2/exchange: status 401`},
		Create: func(ctx context.Context, e *servetest.Env) (servetest.Ref, error) {
			refresh, err := token(ctx, e, "/oauth2/exchange", "grant_type=access_token&access_token="+
				azureJWT(armAudience, time.Now().Add(time.Hour)), "refresh_token")

			return servetest.Ref{"token": refresh}, err
		},
		Read: func(ctx context.Context, e *servetest.Env, r servetest.Ref) (servetest.Observed, error) {
			access, err := token(ctx, e, "/oauth2/token", "grant_type=refresh_token&refresh_token="+r["token"], "access_token")
			if err != nil {
				return nil, err
			}

			resp, err := rawCall(ctx, e.Inst, http.MethodGet, e.Inst.URL[servetest.Azure]+"/acr/v1/_catalog", "",
				map[string]string{"Authorization": "Bearer " + access})
			if err != nil {
				return nil, err
			}

			return servetest.Observed{"catalog": strconv.Itoa(resp.Status)}, nil
		},
	}
}

func azACRParts(rg string) []azPart {
	registry := armcontainerregistry.Registry{
		Location: to.Ptr(azLocation), Tags: azTags("acr"),
		SKU:      &armcontainerregistry.SKU{Name: to.Ptr(armcontainerregistry.SKUNamePremium)},
		Identity: &armcontainerregistry.IdentityProperties{Type: to.Ptr(armcontainerregistry.ResourceIdentityTypeSystemAssigned)},
		Properties: &armcontainerregistry.RegistryProperties{
			AdminUserEnabled: to.Ptr(true), DataEndpointEnabled: to.Ptr(true),
			Policies: &armcontainerregistry.Policies{
				RetentionPolicy: &armcontainerregistry.RetentionPolicy{Days: to.Ptr[int32](11), Status: to.Ptr(armcontainerregistry.PolicyStatusEnabled)},
			},
		},
	}
	replication := armcontainerregistry.Replication{
		Location: to.Ptr(acrReplication), Tags: azTags("replication"),
		Properties: &armcontainerregistry.ReplicationProperties{RegionEndpointEnabled: to.Ptr(false)},
	}

	return []azPart{
		{
			name: "registry", sent: registry,
			put: azDo(armcontainerregistry.NewRegistriesClient, func(ctx context.Context, c *armcontainerregistry.RegistriesClient) error {
				p, err := c.BeginCreate(ctx, rg, acrRegistry, registry, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcontainerregistry.NewRegistriesClient, func(ctx context.Context, c *armcontainerregistry.RegistriesClient) (any, error) {
				return c.Get(ctx, rg, acrRegistry, nil)
			}),
		},
		{
			name: "credentials",
			get: azRead(armcontainerregistry.NewRegistriesClient, func(ctx context.Context, c *armcontainerregistry.RegistriesClient) (any, error) {
				return c.ListCredentials(ctx, rg, acrRegistry, nil)
			}),
		},
		azACRWebhook(rg),
		{
			name: "callback",
			get: azRead(armcontainerregistry.NewWebhooksClient, func(ctx context.Context, c *armcontainerregistry.WebhooksClient) (any, error) {
				return c.GetCallbackConfig(ctx, rg, acrRegistry, acrWebhook, nil)
			}),
		},
		{
			name: "replication", sent: replication,
			put: azDo(armcontainerregistry.NewReplicationsClient, func(ctx context.Context, c *armcontainerregistry.ReplicationsClient) error {
				p, err := c.BeginCreate(ctx, rg, acrRegistry, acrReplication, replication, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcontainerregistry.NewReplicationsClient, func(ctx context.Context, c *armcontainerregistry.ReplicationsClient) (any, error) {
				return c.Get(ctx, rg, acrRegistry, acrReplication, nil)
			}),
		},
	}
}

func azACRWebhook(rg string) azPart {
	hook := armcontainerregistry.WebhookCreateParameters{
		Location: to.Ptr(azLocation), Tags: azTags("webhook"),
		Properties: &armcontainerregistry.WebhookPropertiesCreateParameters{
			ServiceURI: to.Ptr("https://hooks.example.com/acr"), Scope: to.Ptr("team/*"),
			Status:        to.Ptr(armcontainerregistry.WebhookStatusDisabled),
			Actions:       []*armcontainerregistry.WebhookAction{to.Ptr(armcontainerregistry.WebhookActionPush)},
			CustomHeaders: map[string]*string{"X-Row": to.Ptr("acr")},
		},
	}

	return azPart{
		// Webhooks_Get never returns the callback; getCallbackConfig does.
		name: "webhook", sent: hook, skip: []string{"properties.serviceUri", "properties.customHeaders"},
		put: azDo(armcontainerregistry.NewWebhooksClient, func(ctx context.Context, c *armcontainerregistry.WebhooksClient) error {
			p, err := c.BeginCreate(ctx, rg, acrRegistry, acrWebhook, hook, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armcontainerregistry.NewWebhooksClient, func(ctx context.Context, c *armcontainerregistry.WebhooksClient) (any, error) {
			return c.Get(ctx, rg, acrRegistry, acrWebhook, nil)
		}),
	}
}

const (
	rtAKSCluster     = "rt-aks"
	rtAKSPool        = "workers"
	rtAKSMaintenance = "default"
)

// azAKSEntraPart is a cluster only Microsoft Entra users can sign in to.
func azAKSEntraPart(rg string) azPart {
	const name = "rt-aks-aad"

	cluster := armcontainerservice.ManagedCluster{
		Location: to.Ptr(azLocation),
		Identity: &armcontainerservice.ManagedClusterIdentity{Type: to.Ptr(armcontainerservice.ResourceIdentityTypeSystemAssigned)},
		Properties: &armcontainerservice.ManagedClusterProperties{
			DNSPrefix: to.Ptr("rtaksaad"), DisableLocalAccounts: to.Ptr(true),
			AADProfile: &armcontainerservice.ManagedClusterAADProfile{
				Managed: to.Ptr(true), EnableAzureRBAC: to.Ptr(true), TenantID: to.Ptr("44444444-4444-4444-4444-444444444444"),
				AdminGroupObjectIDs: []*string{to.Ptr("55555555-5555-5555-5555-555555555555")},
			},
		},
	}

	return azPart{
		name: "cluster", sent: cluster,
		put: azDo(armcontainerservice.NewManagedClustersClient, func(ctx context.Context, c *armcontainerservice.ManagedClustersClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, name, cluster, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armcontainerservice.NewManagedClustersClient,
			func(ctx context.Context, c *armcontainerservice.ManagedClustersClient) (any, error) {
				return c.Get(ctx, rg, name, nil)
			}),
	}
}

func azAKSParts(rg string) []azPart {
	cluster := armcontainerservice.ManagedCluster{
		Location: to.Ptr(azLocation), Tags: azTags("aks"),
		SKU: &armcontainerservice.ManagedClusterSKU{
			Name: to.Ptr(armcontainerservice.ManagedClusterSKUNameBase), Tier: to.Ptr(armcontainerservice.ManagedClusterSKUTierStandard),
		},
		Identity: &armcontainerservice.ManagedClusterIdentity{Type: to.Ptr(armcontainerservice.ResourceIdentityTypeSystemAssigned)},
		Properties: &armcontainerservice.ManagedClusterProperties{
			DNSPrefix: to.Ptr("rtaks"),
			AgentPoolProfiles: []*armcontainerservice.ManagedClusterAgentPoolProfile{{
				Name: to.Ptr("system"), Count: to.Ptr[int32](2), VMSize: to.Ptr("Standard_D2s_v5"),
				Mode: to.Ptr(armcontainerservice.AgentPoolModeSystem), NodeLabels: map[string]*string{"tier": to.Ptr("system")},
			}},
			OidcIssuerProfile: &armcontainerservice.ManagedClusterOIDCIssuerProfile{Enabled: to.Ptr(true)},
		},
	}
	window := armcontainerservice.MaintenanceConfiguration{Properties: &armcontainerservice.MaintenanceConfigurationProperties{
		TimeInWeek: []*armcontainerservice.TimeInWeek{{
			Day: to.Ptr(armcontainerservice.WeekDaySunday), HourSlots: []*int32{to.Ptr[int32](1), to.Ptr[int32](2)},
		}},
	}}

	return []azPart{
		{
			name: "cluster", sent: cluster,
			put: azDo(armcontainerservice.NewManagedClustersClient, func(ctx context.Context, c *armcontainerservice.ManagedClustersClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, rtAKSCluster, cluster, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcontainerservice.NewManagedClustersClient,
				func(ctx context.Context, c *armcontainerservice.ManagedClustersClient) (any, error) {
					return c.Get(ctx, rg, rtAKSCluster, nil)
				}),
		},
		azAKSPool(rg),
		{
			name: "maintenance", sent: window,
			put: azDo(armcontainerservice.NewMaintenanceConfigurationsClient,
				func(ctx context.Context, c *armcontainerservice.MaintenanceConfigurationsClient) error {
					_, err := c.CreateOrUpdate(ctx, rg, rtAKSCluster, rtAKSMaintenance, window, nil)

					return err
				}),
			get: azRead(armcontainerservice.NewMaintenanceConfigurationsClient,
				func(ctx context.Context, c *armcontainerservice.MaintenanceConfigurationsClient) (any, error) {
					return c.Get(ctx, rg, rtAKSCluster, rtAKSMaintenance, nil)
				}),
		},
	}
}

func azAKSPool(rg string) azPart {
	pool := armcontainerservice.AgentPool{Properties: &armcontainerservice.ManagedClusterAgentPoolProfileProperties{
		Count: to.Ptr[int32](3), VMSize: to.Ptr("Standard_D4s_v5"), Mode: to.Ptr(armcontainerservice.AgentPoolModeUser),
		OSDiskSizeGB: to.Ptr[int32](64), MaxPods: to.Ptr[int32](50),
		EnableAutoScaling: to.Ptr(true), MinCount: to.Ptr[int32](1), MaxCount: to.Ptr[int32](5),
		AvailabilityZones: []*string{to.Ptr("1"), to.Ptr("2")},
		NodeLabels:        map[string]*string{"tier": to.Ptr("batch")},
		NodeTaints:        []*string{to.Ptr("dedicated=batch:NoSchedule")},
		Tags:              azTags("pool"),
		UpgradeSettings:   &armcontainerservice.AgentPoolUpgradeSettings{MaxSurge: to.Ptr("33%")},
	}}

	return azPart{
		name: "pool", sent: pool,
		put: azDo(armcontainerservice.NewAgentPoolsClient, func(ctx context.Context, c *armcontainerservice.AgentPoolsClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, rtAKSCluster, rtAKSPool, pool, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armcontainerservice.NewAgentPoolsClient, func(ctx context.Context, c *armcontainerservice.AgentPoolsClient) (any, error) {
			return c.Get(ctx, rg, rtAKSCluster, rtAKSPool, nil)
		}),
	}
}

func azAROParts(rg string) []azPart {
	const api = "2023-11-22"

	id := azGroupID(rg) + "/providers/Microsoft.RedHatOpenShift/openShiftClusters/rtaro"

	return []azPart{
		azResource("cluster", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("aro"),
			Properties: map[string]any{
				"clusterProfile":   map[string]any{"domain": "rtaro", "version": "4.16.0"},
				"apiserverProfile": map[string]any{"visibility": "Private"},
				"networkProfile":   map[string]any{"podCidr": "10.128.0.0/14", "serviceCidr": "172.30.0.0/16"},
				"masterProfile":    map[string]any{"vmSize": "Standard_D8s_v3"},
			},
		}),
		azAction("credentials", id, "listCredentials", api),
	}
}

func azBatchParts(rg string) []azPart {
	const api = "2024-07-01"

	id := azGroupID(rg) + "/providers/Microsoft.Batch/batchAccounts/rtbatch"

	return []azPart{
		azResource("account", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("batch"),
			Properties: map[string]any{
				"poolAllocationMode": "BatchService",
				"autoStorage": map[string]any{
					"storageAccountId": azGroupID(rg) + "/providers/Microsoft.Storage/storageAccounts/rtbatchstore",
				},
			},
		}),
		azAction("keys", id, "listKeys", api),
		azResource("pool", id+"/pools/rt-pool", api, armresources.GenericResource{
			Tags: azTags("pool"),
			Properties: map[string]any{
				"vmSize": "STANDARD_D2S_V3", "displayName": "Round trip pool",
				"deploymentConfiguration": map[string]any{
					"virtualMachineConfiguration": map[string]any{"nodeAgentSkuId": "batch.node.ubuntu 22.04"},
				},
				"scaleSettings": map[string]any{
					"fixedScale": map[string]any{"targetDedicatedNodes": 2, "targetLowPriorityNodes": 1, "resizeTimeout": "PT20M"},
				},
			},
		}),
	}
}

const (
	cappsEnv = "rt-cae"
	cappsApp = "rt-app"
)

func azContainerAppParts(rg string) []azPart {
	env := armappcontainers.ManagedEnvironment{
		Location: to.Ptr(azLocation), Tags: azTags("environment"),
		Properties: &armappcontainers.ManagedEnvironmentProperties{
			AppLogsConfiguration: &armappcontainers.AppLogsConfiguration{Destination: to.Ptr("azure-monitor")},
		},
	}
	dapr := armappcontainers.DaprComponent{Properties: &armappcontainers.DaprComponentProperties{
		ComponentType: to.Ptr("state.azure.blobstorage"), Version: to.Ptr("v1"),
		Metadata: []*armappcontainers.DaprMetadata{{Name: to.Ptr("containerName"), Value: to.Ptr("state")}},
		Scopes:   []*string{to.Ptr(cappsApp)},
	}}

	return []azPart{
		{
			name: "environment", sent: env,
			put: azDo(armappcontainers.NewManagedEnvironmentsClient, func(ctx context.Context, c *armappcontainers.ManagedEnvironmentsClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, cappsEnv, env, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armappcontainers.NewManagedEnvironmentsClient,
				func(ctx context.Context, c *armappcontainers.ManagedEnvironmentsClient) (any, error) {
					return c.Get(ctx, rg, cappsEnv, nil)
				}),
		},
		{
			name: "dapr", sent: dapr,
			put: azDo(armappcontainers.NewDaprComponentsClient, func(ctx context.Context, c *armappcontainers.DaprComponentsClient) error {
				_, err := c.CreateOrUpdate(ctx, rg, cappsEnv, "rt-state", dapr, nil)

				return err
			}),
			get: azRead(armappcontainers.NewDaprComponentsClient, func(ctx context.Context, c *armappcontainers.DaprComponentsClient) (any, error) {
				return c.Get(ctx, rg, cappsEnv, "rt-state", nil)
			}),
		},
		azContainerApp(rg),
		{
			name: "secrets",
			get: azRead(armappcontainers.NewContainerAppsClient, func(ctx context.Context, c *armappcontainers.ContainerAppsClient) (any, error) {
				return c.ListSecrets(ctx, rg, cappsApp, nil)
			}),
		},
		{
			name: "revisions",
			get: azRead(armappcontainers.NewContainerAppsRevisionsClient,
				func(ctx context.Context, c *armappcontainers.ContainerAppsRevisionsClient) (any, error) {
					return c.NewListRevisionsPager(rg, cappsApp, nil).NextPage(ctx)
				}),
		},
	}
}

func azContainerApp(rg string) azPart {
	app := armappcontainers.ContainerApp{
		Location: to.Ptr(azLocation), Tags: azTags("app"),
		Properties: &armappcontainers.ContainerAppProperties{
			ManagedEnvironmentID: to.Ptr(azGroupID(rg) + "/providers/Microsoft.App/managedEnvironments/" + cappsEnv),
			Configuration: &armappcontainers.Configuration{
				ActiveRevisionsMode: to.Ptr(armappcontainers.ActiveRevisionsModeMultiple),
				Ingress:             &armappcontainers.Ingress{External: to.Ptr(true), TargetPort: to.Ptr[int32](8080)},
				Secrets:             []*armappcontainers.Secret{{Name: to.Ptr("api-key"), Value: to.Ptr("kept-secret")}},
			},
			Template: &armappcontainers.Template{
				RevisionSuffix: to.Ptr("first"),
				Containers: []*armappcontainers.Container{{
					Name: to.Ptr("web"), Image: to.Ptr("nginx:1.27"),
					Resources: &armappcontainers.ContainerResources{CPU: to.Ptr(0.5), Memory: to.Ptr("1Gi")},
					Env:       []*armappcontainers.EnvironmentVar{{Name: to.Ptr("API_KEY"), SecretRef: to.Ptr("api-key")}},
				}},
				Scale: &armappcontainers.Scale{MinReplicas: to.Ptr[int32](1), MaxReplicas: to.Ptr[int32](4)},
			},
		},
	}

	return azPart{
		// A read returns the secret's name only; listSecrets returns its value.
		name: "app", sent: app, skip: []string{"properties.configuration.secrets.0.value"},
		put: azDo(armappcontainers.NewContainerAppsClient, func(ctx context.Context, c *armappcontainers.ContainerAppsClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, cappsApp, app, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armappcontainers.NewContainerAppsClient, func(ctx context.Context, c *armappcontainers.ContainerAppsClient) (any, error) {
			return c.Get(ctx, rg, cappsApp, nil)
		}),
	}
}

func azContainerGroupParts(rg string) []azPart {
	return []azPart{
		azResource("group", azGroupID(rg)+"/providers/Microsoft.ContainerInstance/containerGroups/rt-group", "2023-05-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("group"),
				Properties: map[string]any{
					"osType": "Linux", "restartPolicy": "OnFailure",
					"containers": []any{map[string]any{"name": "web", "properties": map[string]any{
						"image": "nginx:1.27", "command": []any{"nginx", "-g", "daemon off;"},
						"environmentVariables": []any{map[string]any{"name": "MODE", "value": "prod"}},
						"ports":                []any{map[string]any{"port": 80, "protocol": "TCP"}},
						"resources":            map[string]any{"requests": map[string]any{"cpu": 1, "memoryInGB": 1.5}},
						"volumeMounts":         []any{map[string]any{"name": "scratch", "mountPath": "/scratch"}},
					}}},
					"ipAddress": map[string]any{
						"type": "Public", "dnsNameLabel": "rtgroup", "ports": []any{map[string]any{"port": 80, "protocol": "TCP"}},
					},
					"volumes": []any{map[string]any{"name": "scratch", "azureFile": map[string]any{
						"shareName": "scratch", "storageAccountName": "rtacistore", "readOnly": true,
					}}},
				},
			}),
	}
}

const (
	funcPlan = "rt-plan"
	funcApp  = "rt-func-app"
)

func azFunctionParts(rg string) []azPart {
	plan := armappservice.Plan{
		Location: to.Ptr(azLocation), Tags: azTags("plan"), Kind: to.Ptr("linux"),
		SKU:        &armappservice.SKUDescription{Name: to.Ptr("P1v3"), Tier: to.Ptr("PremiumV3"), Capacity: to.Ptr[int32](2)},
		Properties: &armappservice.PlanProperties{Reserved: to.Ptr(true)},
	}
	settings := armappservice.StringDictionary{Properties: map[string]*string{
		"FUNCTIONS_WORKER_RUNTIME": to.Ptr("python"), "FEATURE_FLAG": to.Ptr("on"),
	}}

	return []azPart{
		{
			name: "plan", sent: plan,
			put: azDo(armappservice.NewPlansClient, func(ctx context.Context, c *armappservice.PlansClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, funcPlan, plan, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armappservice.NewPlansClient, func(ctx context.Context, c *armappservice.PlansClient) (any, error) {
				return c.Get(ctx, rg, funcPlan, nil)
			}),
		},
		azFunctionApp(rg),
		{
			name: "settings", sent: settings,
			put: azDo(armappservice.NewWebAppsClient, func(ctx context.Context, c *armappservice.WebAppsClient) error {
				_, err := c.UpdateApplicationSettings(ctx, rg, funcApp, settings, nil)

				return err
			}),
			get: azRead(armappservice.NewWebAppsClient, func(ctx context.Context, c *armappservice.WebAppsClient) (any, error) {
				return c.ListApplicationSettings(ctx, rg, funcApp, nil)
			}),
		},
	}
}

func azFunctionApp(rg string) azPart {
	site := armappservice.Site{
		Location: to.Ptr(azLocation), Tags: azTags("site"), Kind: to.Ptr("functionapp,linux"),
		Identity: &armappservice.ManagedServiceIdentity{Type: to.Ptr(armappservice.ManagedServiceIdentityTypeSystemAssigned)},
		Properties: &armappservice.SiteProperties{
			ServerFarmID: to.Ptr(azGroupID(rg) + "/providers/Microsoft.Web/serverfarms/" + funcPlan),
			HTTPSOnly:    to.Ptr(true), Reserved: to.Ptr(true),
			SiteConfig: &armappservice.SiteConfig{LinuxFxVersion: to.Ptr("Python|3.11"), AlwaysOn: to.Ptr(true)},
		},
	}

	return azPart{
		name: "app", sent: site,
		put: azDo(armappservice.NewWebAppsClient, func(ctx context.Context, c *armappservice.WebAppsClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, funcApp, site, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armappservice.NewWebAppsClient, func(ctx context.Context, c *armappservice.WebAppsClient) (any, error) {
			return c.Get(ctx, rg, funcApp, nil)
		}),
	}
}

func azSQLVMParts(rg string) []azPart {
	const name = "rt-sqlvm"

	vm := armsqlvirtualmachine.SQLVirtualMachine{
		Location: to.Ptr(azLocation), Tags: azTags("sqlvm"),
		Properties: &armsqlvirtualmachine.Properties{
			VirtualMachineResourceID: to.Ptr(azGroupID(rg) + "/providers/Microsoft.Compute/virtualMachines/" + name),
			SQLServerLicenseType:     to.Ptr(armsqlvirtualmachine.SQLServerLicenseTypeAHUB),
			SQLManagement:            to.Ptr(armsqlvirtualmachine.SQLManagementModeFull),
			SQLImageSKU:              to.Ptr(armsqlvirtualmachine.SQLImageSKUEnterprise),
			SQLImageOffer:            to.Ptr("SQL2022-WS2022"),
			AutoPatchingSettings: &armsqlvirtualmachine.AutoPatchingSettings{
				Enable: to.Ptr(true), DayOfWeek: to.Ptr(armsqlvirtualmachine.DayOfWeekSunday),
				MaintenanceWindowStartingHour: to.Ptr[int32](2), MaintenanceWindowDuration: to.Ptr[int32](60),
			},
		},
	}

	return []azPart{{
		name: "sqlvm", sent: vm,
		put: azDo(armsqlvirtualmachine.NewSQLVirtualMachinesClient,
			func(ctx context.Context, c *armsqlvirtualmachine.SQLVirtualMachinesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, name, vm, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armsqlvirtualmachine.NewSQLVirtualMachinesClient,
			func(ctx context.Context, c *armsqlvirtualmachine.SQLVirtualMachinesClient) (any, error) {
				return c.Get(ctx, rg, name, nil)
			}),
	}}
}

func azElasticSANParts(rg string) []azPart {
	return []azPart{
		azResource("san", azGroupID(rg)+"/providers/Microsoft.ElasticSan/elasticSans/rt-san", "2024-05-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("san"),
				SKU: &armresources.SKU{Name: to.Ptr("Premium_LRS"), Tier: to.Ptr("Premium")},
				Properties: map[string]any{
					"baseSizeTiB": 3, "extendedCapacitySizeTiB": 2, "availabilityZones": []any{"2"}, "publicNetworkAccess": "Disabled",
				},
			}),
	}
}

func azLustreParts(rg string) []azPart {
	return []azPart{
		azResource("fs", azGroupID(rg)+"/providers/Microsoft.StorageCache/amlFilesystems/rt-aml", "2023-05-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("aml"),
				SKU: &armresources.SKU{Name: to.Ptr("AMLFS-Durable-Premium-125")},
				Properties: map[string]any{
					"storageCapacityTiB": 32,
					"filesystemSubnet":   azGroupID(rg) + "/providers/Microsoft.Network/virtualNetworks/rt-vnet/subnets/fs",
					"maintenanceWindow":  map[string]any{"dayOfWeek": "Friday", "timeOfDayUTC": "22:00"},
					"hsm": map[string]any{"settings": map[string]any{
						"container":        azGroupID(rg) + "/providers/Microsoft.Storage/storageAccounts/rtaml/blobServices/default/containers/data",
						"loggingContainer": azGroupID(rg) + "/providers/Microsoft.Storage/storageAccounts/rtaml/blobServices/default/containers/logs",
						"importPrefix":     "/in",
					}},
				},
			}),
	}
}

func azDevCenterParts(rg string) []azPart {
	return []azPart{
		azResource("devcenter", azGroupID(rg)+"/providers/Microsoft.DevCenter/devcenters/rt-devcenter", "2024-02-01",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("devcenter"),
				Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
				Properties: map[string]any{
					"displayName":            "Round trip dev center",
					"projectCatalogSettings": map[string]any{"catalogItemSyncEnableStatus": "Enabled"},
				},
			}),
	}
}

// azDeploymentParts deploys a template that creates a virtual network and
// returns an output.
func azDeploymentParts(rg string) []azPart {
	const name = "rt-deployment"

	deployment := armresources.Deployment{
		Tags: azTags("deployment"),
		Properties: &armresources.DeploymentProperties{
			Mode:       to.Ptr(armresources.DeploymentModeIncremental),
			Parameters: map[string]any{"prefix": map[string]any{"value": "10.42.0.0/16"}},
			Template: json.RawMessage(`{
				"$schema": "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#",
				"contentVersion": "1.0.0.0",
				"parameters": {"prefix": {"type": "string"}},
				"resources": [{
					"type": "Microsoft.Network/virtualNetworks", "apiVersion": "2023-09-01", "name": "rt-deployed", "location": "eastus",
					"properties": {"addressSpace": {"addressPrefixes": ["[parameters('prefix')]"]}}
				}],
				"outputs": {"range": {"type": "string", "value": "[parameters('prefix')]"}}
			}`),
		},
	}

	return []azPart{
		{
			// Deployments_Get never returns the template, only its hash.
			name: "deployment", sent: deployment, skip: []string{"properties.template"},
			put: azDo(armresources.NewDeploymentsClient, func(ctx context.Context, c *armresources.DeploymentsClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, name, deployment, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armresources.NewDeploymentsClient, func(ctx context.Context, c *armresources.DeploymentsClient) (any, error) {
				return c.Get(ctx, rg, name, nil)
			}),
		},
		{
			name: "operations",
			get: azRead(armresources.NewDeploymentOperationsClient, func(ctx context.Context, c *armresources.DeploymentOperationsClient) (any, error) {
				return c.NewListPager(rg, name, nil).NextPage(ctx)
			}),
		},
	}
}
