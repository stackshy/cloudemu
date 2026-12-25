//go:build unix

package main

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/apimanagement/armapimanagement/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cognitiveservices/armcognitiveservices"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/logic/armlogic"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/notificationhubs/armnotificationhubs"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// azureIntegrationRows are the state round-trip rows of the Azure integration,
// AI and monitoring services. App Configuration key values, email services,
// Digital Twins endpoints, IoT devices and Web PubSub hubs are not served, so
// those rows hold the resources that are.
func azureIntegrationRows() []servetest.Case {
	return []servetest.Case{
		azRow("azure/ai/account+deployment", "rt-rg-ai", azAIParts("rt-rg-ai")...),
		azRow("azure/apimanagement/service+api+product", "rt-rg-apim", azAPIMParts("rt-rg-apim")...),
		azRow("azure/appconfiguration/store", "rt-rg-appcs", azAppConfigParts("rt-rg-appcs")...),
		azRow("azure/appinsights/component", "rt-rg-appi", azAppInsightsParts("rt-rg-appi")...),
		azRow("azure/communication/service", "rt-rg-acs", azCommunicationParts("rt-rg-acs")...),
		azRow("azure/digitaltwins/instance", "rt-rg-dt", azDigitalTwinsParts("rt-rg-dt")...),
		azRow("azure/healthcareapis/workspace+fhir+dicom", "rt-rg-health", azHealthcareParts("rt-rg-health")...),
		azRow("azure/iothub/hub+consumer-group", "rt-rg-iot", azIoTHubParts("rt-rg-iot")...),
		azRow("azure/logic/workflow", "rt-rg-logic", azLogicParts("rt-rg-logic")...),
		azRow("azure/notificationhubs/namespace+hub+rule", "rt-rg-nh", azNotificationHubParts("rt-rg-nh")...),
		azRow("azure/signalr/service", "rt-rg-signalr", azSignalRParts("rt-rg-signalr")...),
		azRow("azure/webpubsub/service", "rt-rg-wps", azWebPubSubParts("rt-rg-wps")...),
	}
}

const (
	aiAccount    = "rtopenai"
	aiDeployment = "chat"
)

func azAIParts(rg string) []azPart {
	account := armcognitiveservices.Account{
		Location: to.Ptr(azLocation), Tags: azTags("ai"), Kind: to.Ptr("OpenAI"),
		SKU:      &armcognitiveservices.SKU{Name: to.Ptr("S0")},
		Identity: &armcognitiveservices.Identity{Type: to.Ptr(armcognitiveservices.ResourceIdentityTypeSystemAssigned)},
		Properties: &armcognitiveservices.AccountProperties{
			CustomSubDomainName: to.Ptr("rtopenai"), PublicNetworkAccess: to.Ptr(armcognitiveservices.PublicNetworkAccessDisabled),
			NetworkACLs: &armcognitiveservices.NetworkRuleSet{
				DefaultAction: to.Ptr(armcognitiveservices.NetworkRuleActionDeny),
				IPRules:       []*armcognitiveservices.IPRule{{Value: to.Ptr("203.0.113.10")}},
			},
		},
	}
	deployment := armcognitiveservices.Deployment{
		SKU: &armcognitiveservices.SKU{Name: to.Ptr("Standard"), Capacity: to.Ptr[int32](7)},
		Properties: &armcognitiveservices.DeploymentProperties{
			Model: &armcognitiveservices.DeploymentModel{
				Format: to.Ptr("OpenAI"), Name: to.Ptr("gpt-4o"), Version: to.Ptr("2024-08-06"),
			},
			VersionUpgradeOption: to.Ptr(armcognitiveservices.DeploymentModelVersionUpgradeOptionNoAutoUpgrade),
		},
	}

	return []azPart{
		{
			name: "account", sent: account,
			put: azDo(armcognitiveservices.NewAccountsClient, func(ctx context.Context, c *armcognitiveservices.AccountsClient) error {
				p, err := c.BeginCreate(ctx, rg, aiAccount, account, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcognitiveservices.NewAccountsClient, func(ctx context.Context, c *armcognitiveservices.AccountsClient) (any, error) {
				return c.Get(ctx, rg, aiAccount, nil)
			}),
		},
		{
			name: "keys",
			get: azRead(armcognitiveservices.NewAccountsClient, func(ctx context.Context, c *armcognitiveservices.AccountsClient) (any, error) {
				return c.ListKeys(ctx, rg, aiAccount, nil)
			}),
		},
		{
			name: "deployment", sent: deployment,
			put: azDo(armcognitiveservices.NewDeploymentsClient, func(ctx context.Context, c *armcognitiveservices.DeploymentsClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, aiAccount, aiDeployment, deployment, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcognitiveservices.NewDeploymentsClient,
				func(ctx context.Context, c *armcognitiveservices.DeploymentsClient) (any, error) {
					return c.Get(ctx, rg, aiAccount, aiDeployment, nil)
				}),
		},
	}
}

const (
	apimService = "rt-apim"
	apimAPI     = "orders"
	apimProduct = "gold"
	apimValue   = "backend-key"
)

func azAPIMParts(rg string) []azPart {
	service := armapimanagement.ServiceResource{
		Location: to.Ptr(azLocation), Tags: azTags("apim"),
		SKU: &armapimanagement.ServiceSKUProperties{Name: to.Ptr(armapimanagement.SKUTypeDeveloper), Capacity: to.Ptr[int32](1)},
		Properties: &armapimanagement.ServiceProperties{
			PublisherEmail: to.Ptr("api@example.com"), PublisherName: to.Ptr("Round trip"),
			NotificationSenderEmail: to.Ptr("noreply@example.com"),
		},
	}

	return []azPart{
		{
			name: "service", sent: service,
			put: azDo(armapimanagement.NewServiceClient, func(ctx context.Context, c *armapimanagement.ServiceClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, apimService, service, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armapimanagement.NewServiceClient, func(ctx context.Context, c *armapimanagement.ServiceClient) (any, error) {
				return c.Get(ctx, rg, apimService, nil)
			}),
		},
		azAPIMAPI(rg),
		azAPIMProduct(rg),
		azAPIMNamedValue(rg),
		{
			name: "namedValue.secret",
			get: azRead(armapimanagement.NewNamedValueClient, func(ctx context.Context, c *armapimanagement.NamedValueClient) (any, error) {
				return c.ListValue(ctx, rg, apimService, apimValue, nil)
			}),
		},
	}
}

func azAPIMAPI(rg string) azPart {
	api := armapimanagement.APICreateOrUpdateParameter{Properties: &armapimanagement.APICreateOrUpdateProperties{
		DisplayName: to.Ptr("Orders"), Path: to.Ptr("orders/v1"), Description: to.Ptr("orders api"),
		ServiceURL: to.Ptr("https://orders.example.com"), Protocols: []*armapimanagement.Protocol{to.Ptr(armapimanagement.ProtocolHTTPS)},
		SubscriptionRequired: to.Ptr(false),
		SubscriptionKeyParameterNames: &armapimanagement.SubscriptionKeyParameterNamesContract{
			Header: to.Ptr("X-Orders-Key"), Query: to.Ptr("orders-key"),
		},
	}}

	return azPart{
		name: "api", sent: api,
		put: azDo(armapimanagement.NewAPIClient, func(ctx context.Context, c *armapimanagement.APIClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, apimService, apimAPI, api, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armapimanagement.NewAPIClient, func(ctx context.Context, c *armapimanagement.APIClient) (any, error) {
			return c.Get(ctx, rg, apimService, apimAPI, nil)
		}),
	}
}

func azAPIMProduct(rg string) azPart {
	product := armapimanagement.ProductContract{Properties: &armapimanagement.ProductContractProperties{
		DisplayName: to.Ptr("Gold"), Description: to.Ptr("gold plan"), Terms: to.Ptr("be nice"),
		State: to.Ptr(armapimanagement.ProductStatePublished), SubscriptionRequired: to.Ptr(true), ApprovalRequired: to.Ptr(true),
		SubscriptionsLimit: to.Ptr[int32](4),
	}}

	return azPart{
		name: "product", sent: product,
		put: azDo(armapimanagement.NewProductClient, func(ctx context.Context, c *armapimanagement.ProductClient) error {
			_, err := c.CreateOrUpdate(ctx, rg, apimService, apimProduct, product, nil)

			return err
		}),
		get: azRead(armapimanagement.NewProductClient, func(ctx context.Context, c *armapimanagement.ProductClient) (any, error) {
			return c.Get(ctx, rg, apimService, apimProduct, nil)
		}),
	}
}

func azAPIMNamedValue(rg string) azPart {
	value := armapimanagement.NamedValueCreateContract{Properties: &armapimanagement.NamedValueCreateContractProperties{
		DisplayName: to.Ptr("backend-key"), Value: to.Ptr("kept-secret"), Secret: to.Ptr(true), Tags: []*string{to.Ptr("backend")},
	}}

	return azPart{
		// A read never returns the value of a secret; ListValue does.
		name: "namedValue", sent: value, skip: []string{"properties.value"},
		put: azDo(armapimanagement.NewNamedValueClient, func(ctx context.Context, c *armapimanagement.NamedValueClient) error {
			p, err := c.BeginCreateOrUpdate(ctx, rg, apimService, apimValue, value, nil)

			return azWait(ctx, p, err)
		}),
		get: azRead(armapimanagement.NewNamedValueClient, func(ctx context.Context, c *armapimanagement.NamedValueClient) (any, error) {
			return c.Get(ctx, rg, apimService, apimValue, nil)
		}),
	}
}

func azAppConfigParts(rg string) []azPart {
	const api = "2023-03-01"

	id := azGroupID(rg) + "/providers/Microsoft.AppConfiguration/configurationStores/rtappconfig"

	return []azPart{
		azResource("store", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("appconfig"), SKU: &armresources.SKU{Name: to.Ptr("standard")},
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"publicNetworkAccess": "Disabled", "disableLocalAuth": false, "softDeleteRetentionInDays": 3, "enablePurgeProtection": true,
			},
		}),
		azAction("keys", id, "listKeys", api),
	}
}

func azAppInsightsParts(rg string) []azPart {
	return []azPart{
		azResource("component", azGroupID(rg)+"/providers/Microsoft.Insights/components/rt-appi", "2020-02-02",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("appinsights"), Kind: to.Ptr("web"),
				Properties: map[string]any{
					"Application_Type": "web", "RetentionInDays": 60, "SamplingPercentage": 25, "DisableIpMasking": true,
					"IngestionMode": "LogAnalytics", "publicNetworkAccessForQuery": "Disabled",
					"WorkspaceResourceId": azGroupID(rg) + "/providers/Microsoft.OperationalInsights/workspaces/rt-law",
				},
			}),
	}
}

func azCommunicationParts(rg string) []azPart {
	const api = "2023-04-01"

	id := azGroupID(rg) + "/providers/Microsoft.Communication/communicationServices/rtacs"

	return []azPart{
		azResource("service", id, api, armresources.GenericResource{
			Location: to.Ptr("global"), Tags: azTags("communication"),
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"dataLocation":  "Europe",
				"linkedDomains": []any{azGroupID(rg) + "/providers/Microsoft.Communication/emailServices/rt-mail/domains/example.com"},
			},
		}),
		azAction("keys", id, "listKeys", api),
	}
}

func azDigitalTwinsParts(rg string) []azPart {
	return []azPart{
		azResource("instance", azGroupID(rg)+"/providers/Microsoft.DigitalTwins/digitalTwinsInstances/rt-twins", "2023-01-31",
			armresources.GenericResource{
				Location: to.Ptr(azLocation), Tags: azTags("digitaltwins"),
				Identity:   &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
				Properties: map[string]any{"publicNetworkAccess": "Disabled"},
			}),
	}
}

func azHealthcareParts(rg string) []azPart {
	const api = "2022-06-01"

	id := azGroupID(rg) + "/providers/Microsoft.HealthcareApis/workspaces/rthealth"

	return []azPart{
		azResource("workspace", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("health"), Properties: map[string]any{"publicNetworkAccess": "Disabled"},
		}),
		azResource("fhir", id+"/fhirservices/rtfhir", api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("fhir"), Kind: to.Ptr("fhir-R4"),
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"authenticationConfiguration": map[string]any{
					"authority": "https://login.microsoftonline.com/rt", "audience": "https://rtfhir.example.com", "smartProxyEnabled": true,
				},
				"corsConfiguration": map[string]any{
					"origins": []any{"https://example.com"}, "headers": []any{"*"}, "methods": []any{"GET"}, "maxAge": 600,
					"allowCredentials": false,
				},
			},
		}),
		azResource("dicom", id+"/dicomservices/rtdicom", api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("dicom"),
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
		}),
	}
}

func azIoTHubParts(rg string) []azPart {
	const api = "2023-06-30"

	id := azGroupID(rg) + "/providers/Microsoft.Devices/IotHubs/rt-iothub"

	return []azPart{
		azResource("hub", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("iothub"),
			SKU: &armresources.SKU{Name: to.Ptr("S1"), Capacity: to.Ptr[int32](2)},
			Properties: map[string]any{
				"eventHubEndpoints": map[string]any{"events": map[string]any{"partitionCount": 8, "retentionTimeInDays": 3}},
				"cloudToDevice":     map[string]any{"maxDeliveryCount": 20, "defaultTtlAsIso8601": "PT2H"},
				"minTlsVersion":     "1.2",
			},
		}),
		azAction("keys", id, "listkeys", api),
		azResource("consumerGroup", id+"/eventHubEndpoints/events/ConsumerGroups/workers", api, armresources.GenericResource{
			Properties: map[string]any{"name": "workers"},
		}),
	}
}

func azLogicParts(rg string) []azPart {
	const name = "rt-workflow"

	workflow := armlogic.Workflow{
		Location: to.Ptr(azLocation), Tags: azTags("logic"),
		Properties: &armlogic.WorkflowProperties{
			State:      to.Ptr(armlogic.WorkflowStateDisabled),
			Parameters: map[string]*armlogic.WorkflowParameter{"stage": {Type: to.Ptr(armlogic.ParameterTypeString), Value: "prod"}},
			Definition: map[string]any{
				"$schema":        "https://schema.management.azure.com/providers/Microsoft.Logic/schemas/2016-06-01/workflowdefinition.json#",
				"contentVersion": "1.0.0.0",
				"parameters":     map[string]any{"stage": map[string]any{"type": "String"}},
				"triggers":       map[string]any{"hourly": map[string]any{"type": "Recurrence", "recurrence": map[string]any{"frequency": "Hour", "interval": 6}}},
				"actions":        map[string]any{"wait": map[string]any{"type": "Compose", "inputs": "kept"}},
			},
		},
	}

	return []azPart{{
		name: "workflow", sent: workflow,
		put: azDo(armlogic.NewWorkflowsClient, func(ctx context.Context, c *armlogic.WorkflowsClient) error {
			_, err := c.CreateOrUpdate(ctx, rg, name, workflow, nil)

			return err
		}),
		get: azRead(armlogic.NewWorkflowsClient, func(ctx context.Context, c *armlogic.WorkflowsClient) (any, error) {
			return c.Get(ctx, rg, name, nil)
		}),
	}}
}

const (
	nhNamespace = "rtnhnamespace"
	nhHub       = "rt-push"
	nhRule      = "rt-listen"
)

func azNotificationHubParts(rg string) []azPart {
	namespace := armnotificationhubs.NamespaceCreateOrUpdateParameters{
		Location: to.Ptr(azLocation), Tags: azTags("notificationhubs"),
		SKU: &armnotificationhubs.SKU{Name: to.Ptr(armnotificationhubs.SKUNameStandard)},
		Properties: &armnotificationhubs.NamespaceProperties{
			Enabled: to.Ptr(true), NamespaceType: to.Ptr(armnotificationhubs.NamespaceTypeNotificationHub),
		},
	}
	hub := armnotificationhubs.NotificationHubCreateOrUpdateParameters{
		Location: to.Ptr(azLocation), Tags: azTags("hub"),
		Properties: &armnotificationhubs.NotificationHubProperties{RegistrationTTL: to.Ptr("10675199.02:48:05.4775807")},
	}

	return []azPart{
		{
			name: "namespace", sent: namespace,
			put: azDo(armnotificationhubs.NewNamespacesClient, func(ctx context.Context, c *armnotificationhubs.NamespacesClient) error {
				_, err := c.CreateOrUpdate(ctx, rg, nhNamespace, namespace, nil)

				return err
			}),
			get: azRead(armnotificationhubs.NewNamespacesClient, func(ctx context.Context, c *armnotificationhubs.NamespacesClient) (any, error) {
				return c.Get(ctx, rg, nhNamespace, nil)
			}),
		},
		{
			name: "hub", sent: hub,
			put: azDo(armnotificationhubs.NewClient, func(ctx context.Context, c *armnotificationhubs.Client) error {
				_, err := c.CreateOrUpdate(ctx, rg, nhNamespace, nhHub, hub, nil)

				return err
			}),
			get: azRead(armnotificationhubs.NewClient, func(ctx context.Context, c *armnotificationhubs.Client) (any, error) {
				return c.Get(ctx, rg, nhNamespace, nhHub, nil)
			}),
		},
		azNotificationHubRule(rg),
		{
			name: "rule.keys",
			get: azRead(armnotificationhubs.NewClient, func(ctx context.Context, c *armnotificationhubs.Client) (any, error) {
				return c.ListKeys(ctx, rg, nhNamespace, nhHub, nhRule, nil)
			}),
		},
		{
			name: "rootRule.keys",
			get: azRead(armnotificationhubs.NewNamespacesClient, func(ctx context.Context, c *armnotificationhubs.NamespacesClient) (any, error) {
				return c.ListKeys(ctx, rg, nhNamespace, ehRootRule, nil)
			}),
		},
	}
}

func azNotificationHubRule(rg string) azPart {
	rule := armnotificationhubs.SharedAccessAuthorizationRuleCreateOrUpdateParameters{
		Properties: &armnotificationhubs.SharedAccessAuthorizationRuleProperties{
			Rights: []*armnotificationhubs.AccessRights{to.Ptr(armnotificationhubs.AccessRightsListen)},
		},
	}

	return azPart{
		name: "rule", sent: rule,
		put: azDo(armnotificationhubs.NewClient, func(ctx context.Context, c *armnotificationhubs.Client) error {
			_, err := c.CreateOrUpdateAuthorizationRule(ctx, rg, nhNamespace, nhHub, nhRule, rule, nil)

			return err
		}),
		get: azRead(armnotificationhubs.NewClient, func(ctx context.Context, c *armnotificationhubs.Client) (any, error) {
			return c.GetAuthorizationRule(ctx, rg, nhNamespace, nhHub, nhRule, nil)
		}),
	}
}

func azSignalRParts(rg string) []azPart {
	const api = "2023-02-01"

	id := azGroupID(rg) + "/providers/Microsoft.SignalRService/signalR/rtsignalr"

	return []azPart{
		azResource("signalr", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("signalr"), Kind: to.Ptr("SignalR"),
			SKU:      &armresources.SKU{Name: to.Ptr("Standard_S1"), Capacity: to.Ptr[int32](2)},
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"cors":                map[string]any{"allowedOrigins": []any{"https://example.com"}},
				"features":            []any{map[string]any{"flag": "ServiceMode", "value": "Serverless"}},
				"publicNetworkAccess": "Enabled",
				"networkACLs": map[string]any{
					"defaultAction": "Deny", "publicNetwork": map[string]any{"allow": []any{"ClientConnection"}},
				},
			},
		}),
		azAction("keys", id, "listKeys", api),
	}
}

func azWebPubSubParts(rg string) []azPart {
	const api = "2023-02-01"

	id := azGroupID(rg) + "/providers/Microsoft.SignalRService/webPubSub/rtwebpubsub"

	return []azPart{
		azResource("webpubsub", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("webpubsub"),
			SKU:      &armresources.SKU{Name: to.Ptr("Standard_S1"), Capacity: to.Ptr[int32](2)},
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"disableLocalAuth": false, "publicNetworkAccess": "Enabled",
				"liveTraceConfiguration": map[string]any{
					"enabled": "true", "categories": []any{map[string]any{"name": "ConnectivityLogs", "enabled": "true"}},
				},
				"networkACLs": map[string]any{
					"defaultAction": "Deny", "publicNetwork": map[string]any{"allow": []any{"ServerConnection"}},
				},
			},
		}),
		azAction("keys", id, "listKeys", api),
	}
}
