//go:build unix

package main

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/cosmosforpostgresql/armcosmosforpostgresql"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/mongocluster/armmongocluster"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/mysql/armmysqlflexibleservers"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/postgresql/armpostgresqlflexibleservers"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/redis/armredis/v3"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armresources"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/search/armsearch"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azqueue"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
)

// azureDataRows are the state round-trip rows of the Azure database and data
// services.
func azureDataRows() []servetest.Case {
	return []servetest.Case{
		azRow("azure/cache/redis+firewall-rule+patch-schedule", "rt-rg-redis", azRedisParts("rt-rg-redis")...),
		azRow("azure/redisenterprise/cluster+database", "rt-rg-redisent", azRedisEnterpriseParts("rt-rg-redisent")...),
		azRow("azure/cosmospostgresql/cluster+firewall-rule+role", "rt-rg-citus", azCitusParts("rt-rg-citus")...),
		azRow("azure/mongocluster/cluster+firewall-rule", "rt-rg-mongo", azMongoParts("rt-rg-mongo")...),
		azRow("azure/mysqlflex/server+database+configuration", "rt-rg-mysql", azMySQLParts("rt-rg-mysql")...),
		azRow("azure/postgresflex/server+database+configuration", "rt-rg-pgflex", azPostgresParts("rt-rg-pgflex")...),
		azRow("azure/datafactory/factory", "rt-rg-adf", azDataFactoryParts("rt-rg-adf")...),
		azRow("azure/purview/account", "rt-rg-purview", azPurviewParts("rt-rg-purview")...),
		azRow("azure/streamanalytics/job+input+output+transformation", "rt-rg-asa", azStreamParts("rt-rg-asa")...),
		azRow("azure/search/service+keys", "rt-rg-search", azSearchParts("rt-rg-search")...),
		azRow("azure/queuestorage/queue+message", "rt-rg-queue", azQueueParts()...),
		azRow("azure/recoveryservices/vault+backup-policy", "rt-rg-rsv", azRecoveryParts("rt-rg-rsv")...),
	}
}

const (
	redisName     = "rtrediscache"
	redisRule     = "office"
	azDBPassword  = "Kept-Passw0rd!"
	azDBAdmin     = "rtadmin"
	azDBRuleStart = "203.0.113.10"
	azDBRuleEnd   = "203.0.113.20"
)

func azRedisParts(rg string) []azPart {
	cache := armredis.CreateParameters{
		Location: to.Ptr(azLocation), Tags: azTags("redis"), Zones: []*string{to.Ptr("1")},
		Identity: &armredis.ManagedServiceIdentity{Type: to.Ptr(armredis.ManagedServiceIdentityTypeSystemAssigned)},
		Properties: &armredis.CreateProperties{
			SKU: &armredis.SKU{
				Name: to.Ptr(armredis.SKUNamePremium), Family: to.Ptr(armredis.SKUFamilyP), Capacity: to.Ptr[int32](2),
			},
			EnableNonSSLPort: to.Ptr(true), MinimumTLSVersion: to.Ptr(armredis.TLSVersionOne2), ShardCount: to.Ptr[int32](2),
			PublicNetworkAccess: to.Ptr(armredis.PublicNetworkAccessDisabled),
			RedisConfiguration: &armredis.CommonPropertiesRedisConfiguration{
				MaxmemoryPolicy: to.Ptr("allkeys-lru"), NotifyKeyspaceEvents: to.Ptr("KEA"),
			},
		},
	}
	rule := armredis.FirewallRule{Properties: &armredis.FirewallRuleProperties{
		StartIP: to.Ptr(azDBRuleStart), EndIP: to.Ptr(azDBRuleEnd),
	}}

	return []azPart{
		{
			name: "redis", sent: cache,
			put: azDo(armredis.NewClient, func(ctx context.Context, c *armredis.Client) error {
				p, err := c.BeginCreate(ctx, rg, redisName, cache, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armredis.NewClient, func(ctx context.Context, c *armredis.Client) (any, error) {
				return c.Get(ctx, rg, redisName, nil)
			}),
		},
		{
			name: "keys",
			get: azRead(armredis.NewClient, func(ctx context.Context, c *armredis.Client) (any, error) {
				return c.ListKeys(ctx, rg, redisName, nil)
			}),
		},
		{
			name: "rule", sent: rule,
			put: azDo(armredis.NewFirewallRulesClient, func(ctx context.Context, c *armredis.FirewallRulesClient) error {
				_, err := c.CreateOrUpdate(ctx, rg, redisName, redisRule, rule, nil)

				return err
			}),
			get: azRead(armredis.NewFirewallRulesClient, func(ctx context.Context, c *armredis.FirewallRulesClient) (any, error) {
				return c.Get(ctx, rg, redisName, redisRule, nil)
			}),
		},
		azRedisSchedule(rg),
	}
}

func azRedisSchedule(rg string) azPart {
	schedule := armredis.PatchSchedule{Properties: &armredis.ScheduleEntries{ScheduleEntries: []*armredis.ScheduleEntry{{
		DayOfWeek: to.Ptr(armredis.DayOfWeekSaturday), StartHourUTC: to.Ptr[int32](3), MaintenanceWindow: to.Ptr("PT6H"),
	}}}}

	return azPart{
		name: "schedule", sent: schedule,
		put: azDo(armredis.NewPatchSchedulesClient, func(ctx context.Context, c *armredis.PatchSchedulesClient) error {
			_, err := c.CreateOrUpdate(ctx, rg, redisName, armredis.DefaultNameDefault, schedule, nil)

			return err
		}),
		get: azRead(armredis.NewPatchSchedulesClient, func(ctx context.Context, c *armredis.PatchSchedulesClient) (any, error) {
			return c.Get(ctx, rg, redisName, armredis.DefaultNameDefault, nil)
		}),
	}
}

func azRedisEnterpriseParts(rg string) []azPart {
	const api = "2024-10-01"

	id := azGroupID(rg) + "/providers/Microsoft.Cache/redisEnterprise/rtredisent"
	database := id + "/databases/default"

	return []azPart{
		azResource("cluster", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("redisenterprise"),
			SKU:        &armresources.SKU{Name: to.Ptr("Enterprise_E10"), Capacity: to.Ptr[int32](4)},
			Properties: map[string]any{"minimumTlsVersion": "1.2"},
		}),
		azResource("database", database, api, armresources.GenericResource{Properties: map[string]any{
			"clientProtocol": "Plaintext", "clusteringPolicy": "EnterpriseCluster", "evictionPolicy": "NoEviction", "port": 10001,
			"modules":     []any{map[string]any{"name": "RediSearch"}},
			"persistence": map[string]any{"aofEnabled": true, "aofFrequency": "1s"},
		}}),
		azAction("keys", database, "listKeys", api),
	}
}

const citusName = "rt-citus"

func azCitusParts(rg string) []azPart {
	cluster := armcosmosforpostgresql.Cluster{
		Location: to.Ptr(azLocation), Tags: azTags("citus"),
		Properties: &armcosmosforpostgresql.ClusterProperties{
			AdministratorLoginPassword: to.Ptr(azDBPassword), PostgresqlVersion: to.Ptr("15"), CitusVersion: to.Ptr("12.1"),
			CoordinatorVCores: to.Ptr[int32](4), CoordinatorStorageQuotaInMb: to.Ptr[int32](262144),
			CoordinatorServerEdition: to.Ptr("GeneralPurpose"), NodeCount: to.Ptr[int32](2), NodeVCores: to.Ptr[int32](8),
			NodeStorageQuotaInMb: to.Ptr[int32](524288), NodeServerEdition: to.Ptr("MemoryOptimized"),
			EnableHa: to.Ptr(true), PreferredPrimaryZone: to.Ptr("2"),
			MaintenanceWindow: &armcosmosforpostgresql.MaintenanceWindow{
				CustomWindow: to.Ptr("Enabled"), DayOfWeek: to.Ptr[int32](6), StartHour: to.Ptr[int32](2), StartMinute: to.Ptr[int32](30),
			},
		},
	}
	role := armcosmosforpostgresql.Role{Properties: &armcosmosforpostgresql.RoleProperties{Password: to.Ptr(azDBPassword)}}

	return []azPart{
		{
			name: "cluster", sent: cluster, skip: []string{"properties.administratorLoginPassword"},
			put: azDo(armcosmosforpostgresql.NewClustersClient, func(ctx context.Context, c *armcosmosforpostgresql.ClustersClient) error {
				p, err := c.BeginCreate(ctx, rg, citusName, cluster, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcosmosforpostgresql.NewClustersClient,
				func(ctx context.Context, c *armcosmosforpostgresql.ClustersClient) (any, error) {
					return c.Get(ctx, rg, citusName, nil)
				}),
		},
		azCitusRule(rg),
		{
			name: "role", sent: role, skip: []string{"properties.password"},
			put: azDo(armcosmosforpostgresql.NewRolesClient, func(ctx context.Context, c *armcosmosforpostgresql.RolesClient) error {
				p, err := c.BeginCreate(ctx, rg, citusName, "analyst", role, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armcosmosforpostgresql.NewRolesClient, func(ctx context.Context, c *armcosmosforpostgresql.RolesClient) (any, error) {
				return c.Get(ctx, rg, citusName, "analyst", nil)
			}),
		},
	}
}

func azCitusRule(rg string) azPart {
	rule := armcosmosforpostgresql.FirewallRule{Properties: &armcosmosforpostgresql.FirewallRuleProperties{
		StartIPAddress: to.Ptr(azDBRuleStart), EndIPAddress: to.Ptr(azDBRuleEnd),
	}}

	return azPart{
		name: "rule", sent: rule,
		put: azDo(armcosmosforpostgresql.NewFirewallRulesClient,
			func(ctx context.Context, c *armcosmosforpostgresql.FirewallRulesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, citusName, redisRule, rule, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armcosmosforpostgresql.NewFirewallRulesClient,
			func(ctx context.Context, c *armcosmosforpostgresql.FirewallRulesClient) (any, error) {
				return c.Get(ctx, rg, citusName, redisRule, nil)
			}),
	}
}

func azMongoParts(rg string) []azPart {
	const name = "rt-mongo"

	cluster := armmongocluster.MongoCluster{
		Location: to.Ptr(azLocation), Tags: azTags("mongo"),
		Properties: &armmongocluster.Properties{
			Administrator: &armmongocluster.AdministratorProperties{UserName: to.Ptr(azDBAdmin), Password: to.Ptr(azDBPassword)},
			ServerVersion: to.Ptr("7.0"),
			Compute:       &armmongocluster.ComputeProperties{Tier: to.Ptr("M40")},
			Storage:       &armmongocluster.StorageProperties{SizeGb: to.Ptr[int64](256)},
			Sharding:      &armmongocluster.ShardingProperties{ShardCount: to.Ptr[int32](2)},
			HighAvailability: &armmongocluster.HighAvailabilityProperties{
				TargetMode: to.Ptr(armmongocluster.HighAvailabilityModeSameZone),
			},
			PublicNetworkAccess: to.Ptr(armmongocluster.PublicNetworkAccessEnabled),
		},
	}
	rule := armmongocluster.FirewallRule{Properties: &armmongocluster.FirewallRuleProperties{
		StartIPAddress: to.Ptr(azDBRuleStart), EndIPAddress: to.Ptr(azDBRuleEnd),
	}}

	return []azPart{
		{
			name: "cluster", sent: cluster, skip: []string{"properties.administrator.password"},
			put: azDo(armmongocluster.NewMongoClustersClient, func(ctx context.Context, c *armmongocluster.MongoClustersClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, name, cluster, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armmongocluster.NewMongoClustersClient, func(ctx context.Context, c *armmongocluster.MongoClustersClient) (any, error) {
				return c.Get(ctx, rg, name, nil)
			}),
		},
		{
			name: "rule", sent: rule,
			put: azDo(armmongocluster.NewFirewallRulesClient, func(ctx context.Context, c *armmongocluster.FirewallRulesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, name, redisRule, rule, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armmongocluster.NewFirewallRulesClient, func(ctx context.Context, c *armmongocluster.FirewallRulesClient) (any, error) {
				return c.Get(ctx, rg, name, redisRule, nil)
			}),
		},
	}
}

const (
	mysqlName = "rt-mysql"
	pgName    = "rt-postgres"
	azDBName  = "orders"
)

func azMySQLParts(rg string) []azPart {
	server := armmysqlflexibleservers.Server{
		Location: to.Ptr(azLocation), Tags: azTags("mysql"),
		SKU: &armmysqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D2ds_v4"), Tier: to.Ptr(armmysqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armmysqlflexibleservers.ServerProperties{
			AdministratorLogin: to.Ptr(azDBAdmin), AdministratorLoginPassword: to.Ptr(azDBPassword),
			AvailabilityZone: to.Ptr("2"), Version: to.Ptr(armmysqlflexibleservers.ServerVersionEight021),
			Storage: &armmysqlflexibleservers.Storage{
				StorageSizeGB: to.Ptr[int32](64), Iops: to.Ptr[int32](700), AutoGrow: to.Ptr(armmysqlflexibleservers.EnableStatusEnumDisabled),
			},
			Backup: &armmysqlflexibleservers.Backup{
				BackupRetentionDays: to.Ptr[int32](14), GeoRedundantBackup: to.Ptr(armmysqlflexibleservers.EnableStatusEnumDisabled),
			},
			HighAvailability: &armmysqlflexibleservers.HighAvailability{
				Mode: to.Ptr(armmysqlflexibleservers.HighAvailabilityModeZoneRedundant), StandbyAvailabilityZone: to.Ptr("3"),
			},
		},
	}
	database := armmysqlflexibleservers.Database{Properties: &armmysqlflexibleservers.DatabaseProperties{
		Charset: to.Ptr("latin1"), Collation: to.Ptr("latin1_swedish_ci"),
	}}

	return []azPart{
		{
			name: "server", sent: server, skip: []string{"properties.administratorLoginPassword"},
			put: azDo(armmysqlflexibleservers.NewServersClient, func(ctx context.Context, c *armmysqlflexibleservers.ServersClient) error {
				p, err := c.BeginCreate(ctx, rg, mysqlName, server, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armmysqlflexibleservers.NewServersClient,
				func(ctx context.Context, c *armmysqlflexibleservers.ServersClient) (any, error) {
					return c.Get(ctx, rg, mysqlName, nil)
				}),
		},
		{
			name: "database", sent: database,
			put: azDo(armmysqlflexibleservers.NewDatabasesClient, func(ctx context.Context, c *armmysqlflexibleservers.DatabasesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, mysqlName, azDBName, database, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armmysqlflexibleservers.NewDatabasesClient,
				func(ctx context.Context, c *armmysqlflexibleservers.DatabasesClient) (any, error) {
					return c.Get(ctx, rg, mysqlName, azDBName, nil)
				}),
		},
		azMySQLConfiguration(rg),
		azMySQLRule(rg),
	}
}

func azMySQLConfiguration(rg string) azPart {
	setting := armmysqlflexibleservers.Configuration{Properties: &armmysqlflexibleservers.ConfigurationProperties{
		Value: to.Ptr("250"), Source: to.Ptr(armmysqlflexibleservers.ConfigurationSourceUserOverride),
	}}

	return azPart{
		name: "configuration", sent: setting,
		put: azDo(armmysqlflexibleservers.NewConfigurationsClient,
			func(ctx context.Context, c *armmysqlflexibleservers.ConfigurationsClient) error {
				p, err := c.BeginUpdate(ctx, rg, mysqlName, "max_connections", setting, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armmysqlflexibleservers.NewConfigurationsClient,
			func(ctx context.Context, c *armmysqlflexibleservers.ConfigurationsClient) (any, error) {
				return c.Get(ctx, rg, mysqlName, "max_connections", nil)
			}),
	}
}

func azMySQLRule(rg string) azPart {
	rule := armmysqlflexibleservers.FirewallRule{Properties: &armmysqlflexibleservers.FirewallRuleProperties{
		StartIPAddress: to.Ptr(azDBRuleStart), EndIPAddress: to.Ptr(azDBRuleEnd),
	}}

	return azPart{
		name: "rule", sent: rule,
		put: azDo(armmysqlflexibleservers.NewFirewallRulesClient,
			func(ctx context.Context, c *armmysqlflexibleservers.FirewallRulesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, mysqlName, redisRule, rule, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armmysqlflexibleservers.NewFirewallRulesClient,
			func(ctx context.Context, c *armmysqlflexibleservers.FirewallRulesClient) (any, error) {
				return c.Get(ctx, rg, mysqlName, redisRule, nil)
			}),
	}
}

func azPostgresParts(rg string) []azPart {
	server := armpostgresqlflexibleservers.Server{
		Location: to.Ptr(azLocation), Tags: azTags("postgres"),
		SKU: &armpostgresqlflexibleservers.SKU{
			Name: to.Ptr("Standard_D4s_v3"), Tier: to.Ptr(armpostgresqlflexibleservers.SKUTierGeneralPurpose),
		},
		Properties: &armpostgresqlflexibleservers.ServerProperties{
			AdministratorLogin: to.Ptr(azDBAdmin), AdministratorLoginPassword: to.Ptr(azDBPassword),
			AvailabilityZone: to.Ptr("1"), Version: to.Ptr(armpostgresqlflexibleservers.ServerVersionFourteen),
			Storage: &armpostgresqlflexibleservers.Storage{StorageSizeGB: to.Ptr[int32](256)},
			Backup: &armpostgresqlflexibleservers.Backup{
				BackupRetentionDays: to.Ptr[int32](21), GeoRedundantBackup: to.Ptr(armpostgresqlflexibleservers.GeoRedundantBackupEnumEnabled),
			},
			HighAvailability: &armpostgresqlflexibleservers.HighAvailability{
				Mode: to.Ptr(armpostgresqlflexibleservers.HighAvailabilityModeZoneRedundant), StandbyAvailabilityZone: to.Ptr("2"),
			},
		},
	}
	database := armpostgresqlflexibleservers.Database{Properties: &armpostgresqlflexibleservers.DatabaseProperties{
		Charset: to.Ptr("UTF8"), Collation: to.Ptr("de_DE.utf8"),
	}}

	return []azPart{
		{
			name: "server", sent: server, skip: []string{"properties.administratorLoginPassword"},
			put: azDo(armpostgresqlflexibleservers.NewServersClient, func(ctx context.Context, c *armpostgresqlflexibleservers.ServersClient) error {
				p, err := c.BeginCreate(ctx, rg, pgName, server, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armpostgresqlflexibleservers.NewServersClient,
				func(ctx context.Context, c *armpostgresqlflexibleservers.ServersClient) (any, error) {
					return c.Get(ctx, rg, pgName, nil)
				}),
		},
		{
			name: "database", sent: database,
			put: azDo(armpostgresqlflexibleservers.NewDatabasesClient,
				func(ctx context.Context, c *armpostgresqlflexibleservers.DatabasesClient) error {
					p, err := c.BeginCreate(ctx, rg, pgName, azDBName, database, nil)

					return azWait(ctx, p, err)
				}),
			get: azRead(armpostgresqlflexibleservers.NewDatabasesClient,
				func(ctx context.Context, c *armpostgresqlflexibleservers.DatabasesClient) (any, error) {
					return c.Get(ctx, rg, pgName, azDBName, nil)
				}),
		},
		azPostgresConfiguration(rg),
		azPostgresRule(rg),
	}
}

func azPostgresConfiguration(rg string) azPart {
	setting := armpostgresqlflexibleservers.Configuration{Properties: &armpostgresqlflexibleservers.ConfigurationProperties{
		Value: to.Ptr("300"), Source: to.Ptr("user-override"),
	}}

	return azPart{
		name: "configuration", sent: setting,
		put: azDo(armpostgresqlflexibleservers.NewConfigurationsClient,
			func(ctx context.Context, c *armpostgresqlflexibleservers.ConfigurationsClient) error {
				p, err := c.BeginUpdate(ctx, rg, pgName, "max_connections", setting, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armpostgresqlflexibleservers.NewConfigurationsClient,
			func(ctx context.Context, c *armpostgresqlflexibleservers.ConfigurationsClient) (any, error) {
				return c.Get(ctx, rg, pgName, "max_connections", nil)
			}),
	}
}

func azPostgresRule(rg string) azPart {
	rule := armpostgresqlflexibleservers.FirewallRule{Properties: &armpostgresqlflexibleservers.FirewallRuleProperties{
		StartIPAddress: to.Ptr(azDBRuleStart), EndIPAddress: to.Ptr(azDBRuleEnd),
	}}

	return azPart{
		name: "rule", sent: rule,
		put: azDo(armpostgresqlflexibleservers.NewFirewallRulesClient,
			func(ctx context.Context, c *armpostgresqlflexibleservers.FirewallRulesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, pgName, redisRule, rule, nil)

				return azWait(ctx, p, err)
			}),
		get: azRead(armpostgresqlflexibleservers.NewFirewallRulesClient,
			func(ctx context.Context, c *armpostgresqlflexibleservers.FirewallRulesClient) (any, error) {
				return c.Get(ctx, rg, pgName, redisRule, nil)
			}),
	}
}

// azDataFactoryParts stops at the factory: linked services, datasets and
// pipelines are not served.
func azDataFactoryParts(rg string) []azPart {
	const api = "2018-06-01"

	id := azGroupID(rg) + "/providers/Microsoft.DataFactory/factories/rtfactory"

	return []azPart{
		azResource("factory", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("factory"),
			Identity: &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{
				"publicNetworkAccess": "Disabled",
				"globalParameters":    map[string]any{"stage": map[string]any{"type": "String", "value": "prod"}},
			},
		}),
	}
}

func azPurviewParts(rg string) []azPart {
	const api = "2021-12-01"

	id := azGroupID(rg) + "/providers/Microsoft.Purview/accounts/rtpurview"

	return []azPart{
		azResource("account", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("purview"),
			Identity:   &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{"publicNetworkAccess": "Disabled", "managedResourceGroupName": "rt-purview-managed"},
		}),
		azAction("keys", id, "listkeys", api),
	}
}

func azStreamParts(rg string) []azPart {
	const api = "2021-10-01-preview"

	id := azGroupID(rg) + "/providers/Microsoft.StreamAnalytics/streamingjobs/rtjob"
	eventHub := func(hub string) map[string]any {
		return map[string]any{"type": "Microsoft.ServiceBus/EventHub", "properties": map[string]any{
			"serviceBusNamespace": "rtasans", "eventHubName": hub, "sharedAccessPolicyName": "RootManageSharedAccessKey",
		}}
	}
	asJSON := map[string]any{"type": "Json", "properties": map[string]any{"encoding": "UTF8"}}

	return []azPart{
		azResource("job", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("stream"),
			Properties: map[string]any{
				"sku": map[string]any{"name": "Standard"}, "eventsOutOfOrderPolicy": "Drop", "outputErrorPolicy": "Drop",
				"eventsOutOfOrderMaxDelayInSeconds": 3, "eventsLateArrivalMaxDelayInSeconds": 7, "compatibilityLevel": "1.2",
			},
		}),
		azResource("input", id+"/inputs/in", api, armresources.GenericResource{Properties: map[string]any{
			"type": "Stream", "datasource": eventHub("in"), "serialization": asJSON,
		}}),
		azResource("output", id+"/outputs/out", api, armresources.GenericResource{Properties: map[string]any{
			"datasource": eventHub("out"), "serialization": asJSON,
		}}),
		azResource("transformation", id+"/transformations/main", api, armresources.GenericResource{Properties: map[string]any{
			"streamingUnits": 6, "query": "SELECT * INTO out FROM [in]",
		}}),
	}
}

const searchName = "rtsearch"

func azSearchParts(rg string) []azPart {
	service := armsearch.Service{
		Location: to.Ptr(azLocation), Tags: azTags("search"),
		SKU: &armsearch.SKU{Name: to.Ptr(armsearch.SKUNameStandard)},
		Properties: &armsearch.ServiceProperties{
			ReplicaCount: to.Ptr[int32](3), PartitionCount: to.Ptr[int32](2),
			HostingMode:         to.Ptr(armsearch.HostingModeDefault),
			PublicNetworkAccess: to.Ptr(armsearch.PublicNetworkAccessDisabled),
			SemanticSearch:      to.Ptr(armsearch.SearchSemanticSearchFree),
			NetworkRuleSet:      &armsearch.NetworkRuleSet{IPRules: []*armsearch.IPRule{{Value: to.Ptr(azDBRuleStart)}}},
		},
	}

	return []azPart{
		{
			name: "service", sent: service,
			put: azDo(armsearch.NewServicesClient, func(ctx context.Context, c *armsearch.ServicesClient) error {
				p, err := c.BeginCreateOrUpdate(ctx, rg, searchName, service, nil, nil)

				return azWait(ctx, p, err)
			}),
			get: azRead(armsearch.NewServicesClient, func(ctx context.Context, c *armsearch.ServicesClient) (any, error) {
				return c.Get(ctx, rg, searchName, nil, nil)
			}),
		},
		{
			name: "adminKeys",
			get: azRead(armsearch.NewAdminKeysClient, func(ctx context.Context, c *armsearch.AdminKeysClient) (any, error) {
				return c.Get(ctx, rg, searchName, nil, nil)
			}),
		},
		{
			name: "queryKeys",
			put: azDo(armsearch.NewQueryKeysClient, func(ctx context.Context, c *armsearch.QueryKeysClient) error {
				_, err := c.Create(ctx, rg, searchName, "reader", nil, nil)

				return err
			}),
			get: azRead(armsearch.NewQueryKeysClient, func(ctx context.Context, c *armsearch.QueryKeysClient) (any, error) {
				return c.NewListBySearchServicePager(rg, searchName, nil, nil).NextPage(ctx)
			}),
		},
	}
}

const (
	queueName    = "rt-jobs"
	queueMessage = "message kept across the round trip"
)

func azQueueClient(e *servetest.Env) (*azqueue.QueueClient, error) {
	c, err := azqueue.NewServiceClientWithNoCredential(e.Inst.URL[servetest.Azure]+"/",
		&azqueue.ClientOptions{ClientOptions: azureOpts(e.Inst).ClientOptions})
	if err != nil {
		return nil, err
	}

	return c.NewQueueClient(queueName), nil
}

func azQueueParts() []azPart {
	return []azPart{
		{
			name: "queue",
			sent: map[string]any{"metadata": map[string]any{"Owner": "rt"}, "messages": 1},
			put: func(ctx context.Context, e *servetest.Env) error {
				c, err := azQueueClient(e)
				if err != nil {
					return err
				}

				_, err = c.Create(ctx, &azqueue.CreateOptions{Metadata: map[string]*string{"Owner": to.Ptr("rt")}})

				return err
			},
			get: func(ctx context.Context, e *servetest.Env) (any, error) {
				c, err := azQueueClient(e)
				if err != nil {
					return nil, err
				}

				p, err := c.GetProperties(ctx, nil)

				return map[string]any{"metadata": p.Metadata, "messages": p.ApproximateMessagesCount}, err
			},
		},
		{
			name: "peek",
			sent: map[string]any{"message": queueMessage},
			put: func(ctx context.Context, e *servetest.Env) error {
				c, err := azQueueClient(e)
				if err != nil {
					return err
				}

				_, err = c.EnqueueMessage(ctx, queueMessage, &azqueue.EnqueueMessageOptions{TimeToLive: to.Ptr[int32](3600)})

				return err
			},
			get: func(ctx context.Context, e *servetest.Env) (any, error) {
				c, err := azQueueClient(e)
				if err != nil {
					return nil, err
				}

				p, err := c.PeekMessages(ctx, nil)
				if err != nil || len(p.Messages) == 0 {
					return nil, err
				}

				m := p.Messages[0]

				return map[string]any{
					"message": m.MessageText, "id": m.MessageID, "inserted": m.InsertionTime, "expires": m.ExpirationTime,
					"dequeued": m.DequeueCount,
				}, nil
			},
		},
	}
}

func azRecoveryParts(rg string) []azPart {
	const (
		api       = "2023-04-01"
		backupAPI = "2023-02-01"
	)

	id := azGroupID(rg) + "/providers/Microsoft.RecoveryServices/vaults/rtvault"

	return []azPart{
		azResource("vault", id, api, armresources.GenericResource{
			Location: to.Ptr(azLocation), Tags: azTags("vault"),
			SKU:        &armresources.SKU{Name: to.Ptr("RS0"), Tier: to.Ptr("Standard")},
			Identity:   &armresources.Identity{Type: to.Ptr(armresources.ResourceIdentityTypeSystemAssigned)},
			Properties: map[string]any{"publicNetworkAccess": "Disabled"},
		}),
		azResource("policy", id+"/backupPolicies/nightly", backupAPI, armresources.GenericResource{Properties: map[string]any{
			"backupManagementType": "AzureIaasVM", "instantRpRetentionRangeInDays": 3, "timeZone": "UTC",
			"schedulePolicy": map[string]any{
				"schedulePolicyType": "SimpleSchedulePolicy", "scheduleRunFrequency": "Daily",
				"scheduleRunTimes": []any{"2026-01-01T23:00:00Z"},
			},
			"retentionPolicy": map[string]any{
				"retentionPolicyType": "LongTermRetentionPolicy",
				"dailySchedule": map[string]any{
					"retentionTimes":    []any{"2026-01-01T23:00:00Z"},
					"retentionDuration": map[string]any{"count": 14, "durationType": "Days"},
				},
			},
		}}),
		azResource("storageConfig", id+"/backupstorageconfig/vaultstorageconfig", backupAPI, armresources.GenericResource{
			Properties: map[string]any{"storageModelType": "LocallyRedundant", "storageType": "LocallyRedundant"},
		}),
	}
}
