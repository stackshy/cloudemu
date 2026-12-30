package azure_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/providers/azure/aks"
	"github.com/stackshy/cloudemu/v2/providers/azure/apimanagement"
	"github.com/stackshy/cloudemu/v2/providers/azure/armdeployments"
	"github.com/stackshy/cloudemu/v2/providers/azure/containerapps"
	"github.com/stackshy/cloudemu/v2/providers/azure/cosmospostgresql"
	"github.com/stackshy/cloudemu/v2/providers/azure/eventhub"
	"github.com/stackshy/cloudemu/v2/providers/azure/kusto"
	"github.com/stackshy/cloudemu/v2/providers/azure/loadbalancer"
	"github.com/stackshy/cloudemu/v2/providers/azure/managedcassandra"
	"github.com/stackshy/cloudemu/v2/providers/azure/postgresflex"
	"github.com/stackshy/cloudemu/v2/providers/azure/resourcegroups"
	"github.com/stackshy/cloudemu/v2/providers/azure/servicebus"
	"github.com/stackshy/cloudemu/v2/providers/azure/sqlvirtualmachine"
	"github.com/stackshy/cloudemu/v2/providers/azure/synapse"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	"github.com/stackshy/cloudemu/v2/providers/azure/vnet"
	"github.com/stackshy/cloudemu/v2/providers/operations"
	aksdriver "github.com/stackshy/cloudemu/v2/services/aks/driver"
	apimdriver "github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
	deploydriver "github.com/stackshy/cloudemu/v2/services/armdeployments/driver"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	appsdriver "github.com/stackshy/cloudemu/v2/services/containerapps/driver"
	cpgdriver "github.com/stackshy/cloudemu/v2/services/cosmospostgresql/driver"
	ehdriver "github.com/stackshy/cloudemu/v2/services/eventhub/driver"
	kustodriver "github.com/stackshy/cloudemu/v2/services/kusto/driver"
	lbdriver "github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	mcdriver "github.com/stackshy/cloudemu/v2/services/managedcassandra/driver"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	sqlvmdriver "github.com/stackshy/cloudemu/v2/services/sqlvirtualmachine/driver"
	synapsedriver "github.com/stackshy/cloudemu/v2/services/synapse/driver"
)

const (
	opSub = "11111111-2222-3333-4444-555555555555"
	opRG  = "rg-ops"
	west  = "westus2"
)

// The headers ARM answers an operation with.
const (
	statusOnly   = "status"
	locationOnly = "location"
	bothHeaders  = "both"
)

// opStep is one call of a marked method. location is the location in the poll
// path, "" for a path without one. A step with no verb leaves no operation.
type opStep struct {
	name     string
	call     func(ctx context.Context) error
	verb     string
	location string
	headers  string
	target   string
}

type opEnv struct {
	opts  *config.Options
	chain *intercept.Chain
}

// checkOperations runs the steps in order through a recording chain and checks
// the operation each of them leaves.
func checkOperations(t *testing.T, service string, steps func(e opEnv) []opStep) {
	t.Helper()

	opts := config.NewOptions()
	reg := operations.New(opts.Clock, operations.Limits{Total: 1000})
	e := opEnv{opts: opts, chain: intercept.New(opts, "azure", intercept.WithOperations(reg))}
	base := scope.WithSubscription(t.Context(), opSub)

	for _, s := range steps(e) {
		ctx := opdriver.WithSlot(base)
		if err := s.call(ctx); err != nil {
			t.Fatalf("%s %s: %v", service, s.name, err)
		}

		op, ok := opdriver.SlotFrom(ctx).Operation()
		if ok != (s.verb != "") {
			t.Errorf("%s %s left an operation: %v, want %v", service, s.name, ok, !ok)
		}

		if ok && s.verb != "" {
			checkOperation(t, service, &s, &op)
		}
	}
}

func checkOperation(t *testing.T, service string, s *opStep, op *opdriver.Operation) {
	t.Helper()

	if op.Kind != opdriver.KindARM || op.Service != service || op.Parent != opSub || op.Type != s.verb {
		t.Errorf("%s %s: operation = %+v, want %s in %s", service, s.name, op, s.verb, opSub)
	}

	if op.Name != strings.ToLower(op.Name) || !strings.HasPrefix(op.Name, "/subscriptions/"+opSub+"/") {
		t.Errorf("%s %s: name = %q", service, s.name, op.Name)
	}

	if s.location != "" && !strings.Contains(op.Name, "/providers/"+strings.ToLower(service)+"/locations/"+s.location+"/") {
		t.Errorf("%s %s: name = %q, want location %s", service, s.name, op.Name, s.location)
	}

	headers := bothHeaders

	switch op.ResultPath {
	case "":
		headers = statusOnly
	case op.Name:
		headers = locationOnly
	}

	if headers != s.headers {
		t.Errorf("%s %s: headers = %s, want %s (result path %q)", service, s.name, headers, s.headers, op.ResultPath)
	}

	if !strings.HasSuffix(strings.ToLower(op.Target), strings.ToLower(s.target)) {
		t.Errorf("%s %s: target = %q, want ...%s", service, s.name, op.Target, s.target)
	}
}

// errOf drops the results of a call, for the steps' calls.
func errOf[T any](_ T, err error) error { return err }

func errOf2[T, U any](_ T, _ U, err error) error { return err }

func TestClusterOperations(t *testing.T) {
	checkOperations(t, "Microsoft.ContainerService", func(e opEnv) []opStep {
		m := aks.NewAPI(aks.New(e.opts), e.chain, "aks")
		target := opRG + "/providers/Microsoft.ContainerService/managedClusters/c"

		return []opStep{
			{name: "create", call: func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateCluster(ctx, aksdriver.ClusterInput{Subscription: opSub, ResourceGroup: opRG, Name: "c", Location: west}))
			}},
			{"stop", func(ctx context.Context) error { return errOf(m.StopCluster(ctx, opRG, "c")) }, "stop", "eastus", statusOnly, target},
			{"start", func(ctx context.Context) error { return errOf(m.StartCluster(ctx, opRG, "c")) }, "start", "eastus", statusOnly, target},
		}
	})
}

func TestContainerAppsOperations(t *testing.T) {
	checkOperations(t, "Microsoft.App", func(e opEnv) []opStep {
		m := containerapps.NewAPI(containerapps.New(e.opts), e.chain, "containerapps")
		env := func(ctx context.Context) error {
			return errOf2(m.CreateOrUpdateEnvironment(ctx, opSub, opRG, "env", appsdriver.EnvironmentInput{Location: "West US 2"}))
		}
		envID := "/subscriptions/" + opSub + "/resourceGroups/" + opRG + "/providers/Microsoft.App/managedEnvironments/env"

		return []opStep{
			{"environment", env, "create", west, statusOnly, "/managedEnvironments/env"},
			{name: "environment again", call: env},
			{"app", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateApp(ctx, opSub, opRG, "app", &appsdriver.AppInput{Location: west, EnvironmentID: envID}))
			}, "create", west, statusOnly, "/containerApps/app"},
			{"job", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateJob(ctx, opSub, opRG, "job", &appsdriver.JobInput{
					EnvironmentID: envID, Configuration: appsdriver.JobConfiguration{ReplicaTimeout: 60},
				}))
			}, "create", "eastus", statusOnly, "/jobs/job"},
		}
	})
}

func TestAPIManagementOperations(t *testing.T) {
	checkOperations(t, "Microsoft.ApiManagement", func(e opEnv) []opStep {
		m := apimanagement.NewAPI(apimanagement.New(e.opts), e.chain, "apimanagement")
		sku, capacity := "Developer", int32(1)
		in := &apimdriver.ServiceInput{
			SkuName: &sku, SkuCapacity: &capacity,
			Properties: json.RawMessage(`{"publisherName":"p","publisherEmail":"p@example.com"}`),
		}
		create := func(ctx context.Context) error {
			return errOf2(m.CreateOrUpdateService(ctx, opSub, opRG, "api", west, in))
		}

		return []opStep{
			{"create", create, "createOrUpdate", west, statusOnly, "/service/api"},
			{"update", func(ctx context.Context) error {
				return errOf(m.UpdateService(ctx, opSub, opRG, "api", in))
			}, "update", west, statusOnly, "/service/api"},
			{"delete", func(ctx context.Context) error {
				return errOf(m.DeleteService(ctx, opSub, opRG, "api"))
			}, "delete", "global", statusOnly, "/service/api"},
			{name: "delete again", call: func(ctx context.Context) error { return errOf(m.DeleteService(ctx, opSub, opRG, "api")) }},
			{"purge", func(ctx context.Context) error {
				return errOf(m.PurgeDeletedService(ctx, opSub, west, "api"))
			}, "purge", west, statusOnly, "/deletedservices/api"},
		}
	})
}

func TestPostgresFlexOperations(t *testing.T) {
	checkOperations(t, "Microsoft.DBforPostgreSQL", func(e opEnv) []opStep {
		m := postgresflex.NewAPI(postgresflex.New(e.opts), e.chain, "postgresflex")
		step := func(name, verb, target string, call func(ctx context.Context) error) opStep {
			return opStep{name, call, verb, "eastus", statusOnly, "/flexibleServers/pg" + target}
		}

		return []opStep{
			step("create", "create", "", func(ctx context.Context) error {
				return errOf(m.CreateInstance(ctx, rdsdriver.InstanceConfig{ID: "pg", MasterUsername: "admin1", MasterUserPassword: "x"}))
			}),
			step("update", "update", "", func(ctx context.Context) error {
				return errOf(m.ModifyInstance(ctx, "pg", rdsdriver.ModifyInstanceInput{AllocatedStorage: 64}))
			}),
			step("restart", "restart", "", func(ctx context.Context) error { return m.RebootInstance(ctx, "pg") }),
			step("database", "create", "/databases/db", func(ctx context.Context) error {
				return errOf(m.CreateDatabase(ctx, rdsdriver.DatabaseConfig{Server: "pg", Name: "db"}))
			}),
			step("drop database", "delete", "/databases/db", func(ctx context.Context) error { return m.DeleteDatabase(ctx, "pg", "db") }),
			step("rule", "create", "/firewallRules/fw", func(ctx context.Context) error {
				return errOf(m.CreateFirewallRule(ctx, rdsdriver.FirewallRuleConfig{
					Server: "pg", Name: "fw", StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.2",
				}))
			}),
			step("drop rule", "delete", "/firewallRules/fw", func(ctx context.Context) error { return m.DeleteFirewallRule(ctx, "pg", "fw") }),
			step("parameter", "update", "/configurations/max_connections", func(ctx context.Context) error {
				return errOf(m.SetConfiguration(ctx, rdsdriver.ConfigurationConfig{Server: "pg", Name: "max_connections", Value: "200"}))
			}),
			step("stop", "stop", "", func(ctx context.Context) error { return m.StopInstance(ctx, "pg") }),
			step("start", "start", "", func(ctx context.Context) error { return m.StartInstance(ctx, "pg") }),
			step("delete", "delete", "", func(ctx context.Context) error { return m.DeleteInstance(ctx, "pg") }),
		}
	})
}

func TestCosmosPostgreSQLOperations(t *testing.T) {
	checkOperations(t, "Microsoft.DBforPostgreSQL", func(e opEnv) []opStep {
		m := cosmospostgresql.NewAPI(cosmospostgresql.New(e.opts), e.chain, "cosmospostgresql")
		create := func(ctx context.Context) error {
			return errOf2(m.CreateOrUpdateCluster(ctx, cpgdriver.CreateClusterConfig{
				Name: "cpg", ResourceGroup: opRG, Location: west, AdministratorLoginPassword: "x",
			}))
		}
		step := func(verb string, call func(ctx context.Context, rg, name string) error) opStep {
			return opStep{
				verb, func(ctx context.Context) error { return call(ctx, opRG, "cpg") }, verb, "global", locationOnly, "/serverGroupsv2/cpg",
			}
		}

		return []opStep{{name: "create", call: create}, step("restart", m.RestartCluster), step("stop", m.StopCluster), step("start", m.StartCluster)}
	})
}

func TestManagedCassandraOperations(t *testing.T) {
	checkOperations(t, "Microsoft.DocumentDB", func(e opEnv) []opStep {
		m := managedcassandra.NewAPI(managedcassandra.New(e.opts), e.chain, "managedcassandra")

		return []opStep{
			{name: "create", call: func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateCluster(ctx, mcdriver.CreateClusterConfig{
					Name: "cas", ResourceGroup: opRG, Location: west,
					DelegatedManagementSubnetID: "/subscriptions/" + opSub + "/subnets/s", InitialCassandraAdminPassword: "x",
				}))
			}},
			{"deallocate", func(ctx context.Context) error {
				return errOf(m.DeallocateCluster(ctx, opRG, "cas"))
			}, "deallocate", "global", statusOnly, "/cassandraClusters/cas"},
			{"start", func(ctx context.Context) error {
				return errOf(m.StartCluster(ctx, opRG, "cas"))
			}, "start", "global", statusOnly, "/cassandraClusters/cas"},
		}
	})
}

func TestSQLVirtualMachineOperations(t *testing.T) {
	checkOperations(t, "Microsoft.SqlVirtualMachine", func(e opEnv) []opStep {
		m := sqlvirtualmachine.NewAPI(sqlvirtualmachine.New(e.opts), e.chain, "sqlvirtualmachine")
		target := "/sqlVirtualMachines/vm"
		remove := func(ctx context.Context) error { return errOf(m.Delete(ctx, opSub, opRG, "vm")) }

		return []opStep{
			{"create", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdate(ctx, opSub, opRG, "vm", &sqlvmdriver.Input{
					Location: west, Properties: sqlvmdriver.Properties{
						VirtualMachineResourceID: "/subscriptions/" + opSub + "/resourceGroups/" + opRG + "/providers/Microsoft.Compute/virtualMachines/vm",
					},
				}))
			}, "createOrUpdate", west, statusOnly, target},
			{"tags", func(ctx context.Context) error {
				return errOf(m.UpdateTags(ctx, opSub, opRG, "vm", map[string]string{"a": "b"}))
			}, "update", west, statusOnly, target},
			{"delete", remove, "delete", "global", statusOnly, target},
			{name: "delete again", call: remove},
		}
	})
}

func TestMessagingNamespaceOperations(t *testing.T) {
	checkOperations(t, "Microsoft.ServiceBus", func(e opEnv) []opStep {
		m := servicebus.NewAPI(servicebus.New(e.opts), e.chain, "servicebus")
		ref := mqdriver.AzureNamespaceRef{Subscription: opSub, ResourceGroup: opRG, Name: "ops-ns"}

		return []opStep{{"put", func(ctx context.Context) error {
			return errOf2(m.PutNamespace(ctx, ref, &mqdriver.AzureNamespaceInput{Location: west}))
		}, "createOrUpdate", west, statusOnly, "/namespaces/ops-ns"}}
	})

	checkOperations(t, "Microsoft.EventHub", func(e opEnv) []opStep {
		m := eventhub.NewAPI(eventhub.New(e.opts), e.chain, "eventhub")
		ref := ehdriver.NamespaceRef{Subscription: opSub, ResourceGroup: opRG, Name: "ns"}
		remove := func(ctx context.Context) error { return errOf(m.DeleteNamespace(ctx, ref)) }

		return []opStep{
			{"put", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateNamespace(ctx, ref, ehdriver.NamespaceInput{Location: west}))
			}, "createOrUpdate", west, statusOnly, "/namespaces/ns"},
			{"delete", remove, "delete", "global", statusOnly, "/namespaces/ns"},
			{name: "delete again", call: remove},
		}
	})
}

func TestSynapseOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Synapse", func(e opEnv) []opStep {
		m := synapse.NewAPI(synapse.New(), e.chain, "synapse")
		ws := synapsedriver.WorkspaceRef{Subscription: opSub, ResourceGroup: opRG, Name: "ws"}
		step := func(verb, child string, call func(ctx context.Context) error) opStep {
			return opStep{verb + child, call, verb, west, statusOnly, "/workspaces/ws" + child}
		}

		return []opStep{
			step("createOrUpdate", "", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateWorkspace(ctx, ws, &synapsedriver.WorkspaceInput{Location: west}))
			}),
			step("update", "", func(ctx context.Context) error {
				return errOf(m.UpdateWorkspace(ctx, ws, &synapsedriver.WorkspaceInput{Tags: map[string]string{"a": "b"}}))
			}),
			step("createOrUpdate", "/sqlPools/sp", func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateSQLPool(ctx, ws, "sp", &synapsedriver.SQLPoolInput{Location: west}))
			}),
			step("pause", "/sqlPools/sp", func(ctx context.Context) error { return errOf(m.PauseSQLPool(ctx, ws, "sp")) }),
			step("resume", "/sqlPools/sp", func(ctx context.Context) error { return errOf(m.ResumeSQLPool(ctx, ws, "sp")) }),
			step("delete", "/sqlPools/sp", func(ctx context.Context) error { return errOf(m.DeleteSQLPool(ctx, ws, "sp")) }),
			step("createOrUpdate", "/bigDataPools/bp", func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateBigDataPool(ctx, ws, "bp", &synapsedriver.BigDataPoolInput{Location: west}))
			}),
			step("delete", "/bigDataPools/bp", func(ctx context.Context) error { return errOf(m.DeleteBigDataPool(ctx, ws, "bp")) }),
			step("createOrUpdate", "/integrationRuntimes/ir", func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateIntegrationRuntime(ctx, ws, "ir", json.RawMessage(`{"type":"Managed"}`)))
			}),
			step("start", "/integrationRuntimes/ir", func(ctx context.Context) error { return errOf(m.StartIntegrationRuntime(ctx, ws, "ir")) }),
			step("stop", "/integrationRuntimes/ir", func(ctx context.Context) error { return m.StopIntegrationRuntime(ctx, ws, "ir") }),
			step("delete", "/integrationRuntimes/ir", func(ctx context.Context) error { return errOf(m.DeleteIntegrationRuntime(ctx, ws, "ir")) }),
			step("createOrUpdate", "/firewallRules/fw", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateFirewallRule(ctx, ws, "fw", synapsedriver.FirewallRuleRange{
					StartIPAddress: "10.0.0.1", EndIPAddress: "10.0.0.2",
				}))
			}),
			step("delete", "/firewallRules/fw", func(ctx context.Context) error { return errOf(m.DeleteFirewallRule(ctx, ws, "fw")) }),
			step("replaceAllIpFirewallRules", "", func(ctx context.Context) error { return m.ReplaceAllFirewallRules(ctx, ws, nil) }),
			{"delete", func(ctx context.Context) error {
				return errOf(m.DeleteWorkspace(ctx, ws))
			}, "delete", "global", statusOnly, "/workspaces/ws"},
		}
	})
}

func TestKustoOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Kusto", func(e opEnv) []opStep {
		m := kusto.NewAPI(kusto.New(e.opts), e.chain, "kusto")
		ref := kustodriver.ClusterRef{Subscription: opSub, ResourceGroup: opRG, Name: "adx"}
		step := func(verb, child string, call func(ctx context.Context) error) opStep {
			return opStep{verb + child, call, verb, west, statusOnly, "/clusters/adx" + child}
		}

		return []opStep{
			step("createOrUpdate", "", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateCluster(ctx, ref, kustodriver.ClusterInput{Location: west}))
			}),
			step("update", "", func(ctx context.Context) error {
				return errOf(m.UpdateCluster(ctx, ref, kustodriver.ClusterInput{Tags: map[string]string{"a": "b"}}))
			}),
			step("stop", "", func(ctx context.Context) error { return m.StopCluster(ctx, ref) }),
			step("start", "", func(ctx context.Context) error { return m.StartCluster(ctx, ref) }),
			step("createOrUpdate", "/databases/db", func(ctx context.Context) error {
				return errOf2(m.CreateOrUpdateDatabase(ctx, ref, "db", kustodriver.DatabaseInput{Location: west}))
			}),
			step("update", "/databases/db", func(ctx context.Context) error {
				return errOf(m.UpdateDatabase(ctx, ref, "db", kustodriver.DatabaseInput{HotCachePeriod: "P1D"}))
			}),
			step("delete", "/databases/db", func(ctx context.Context) error { return errOf(m.DeleteDatabase(ctx, ref, "db")) }),
			{"delete", func(ctx context.Context) error {
				return errOf(m.DeleteCluster(ctx, ref))
			}, "delete", "global", statusOnly, "/clusters/adx"},
		}
	})
}

func TestLoadBalancerOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Network", func(e opEnv) []opStep {
		m := loadbalancer.NewAPI(loadbalancer.New(e.opts), e.chain, "loadbalancer")
		step := func(location, child string, call func(ctx context.Context) error) opStep {
			return opStep{"put" + child, call, "createOrUpdate", location, statusOnly, "/loadBalancers/lb" + child}
		}
		lb := lbdriver.AzureLoadBalancer{
			Name: "lb", ResourceGroup: opRG, Location: west, Frontends: []lbdriver.AzureLBFrontend{{Name: "fe"}},
		}

		return []opStep{
			step(west, "", func(ctx context.Context) error { return errOf(m.CreateOrUpdateAzureLoadBalancer(ctx, opRG, "lb", lb)) }),
			step(west, "/backendAddressPools/be", func(ctx context.Context) error {
				return errOf(m.UpsertAzureLBBackendPool(ctx, opRG, "lb", "be"))
			}),
			step(west, "/inboundNatRules/nat", func(ctx context.Context) error {
				return errOf(m.UpsertAzureLBNatRule(ctx, opRG, "lb", "nat",
					lbdriver.AzureLBNatRule{Name: "nat", FrontendPort: 80, BackendPort: 80, FrontendName: "fe"}))
			}),
		}
	})
}

// put and remove are the steps of the network and compute tests.
func put(name, location, target string, call func(ctx context.Context) error) opStep {
	return opStep{"put " + name, call, "createOrUpdate", location, statusOnly, target}
}

func remove(name, target string, call func(ctx context.Context) error) opStep {
	return opStep{"delete " + name, call, "delete", "eastus", bothHeaders, target}
}

func TestNetworkOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Network", func(e opEnv) []opStep {
		mock := vnet.New(e.opts)
		m := vnet.NewAPI(mock, e.chain, "vnet")

		var vpc, subnet, nsg, table, ip, nat string

		keep := func(dst *string, id string) { *dst = id }

		return []opStep{
			// The location of a virtual network is on its request.
			put("vnet", "westus", "", func(ctx context.Context) error {
				v, err := m.CreateVPC(scope.WithRegion(ctx, "West US"), netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"})
				if err == nil {
					keep(&vpc, v.ID)
				}

				return err
			}),
			put("vnet metadata", west, "", func(ctx context.Context) error {
				return m.PutAzureVNetMetadata(ctx, vpc, netdriver.AzureVNetMetadata{Location: west})
			}),
			put("subnet", west, "", func(ctx context.Context) error {
				s, err := m.CreateSubnet(ctx, netdriver.SubnetConfig{VPCID: vpc, CIDRBlock: "10.0.1.0/24"})
				if err == nil {
					keep(&subnet, s.ID)
				}

				return err
			}),
			put("subnet again", west, "", func(ctx context.Context) error { return m.UpdateSubnetCIDR(ctx, subnet, "10.0.1.0/24") }),
			put("nsg", "eastus", "", func(ctx context.Context) error {
				g, err := m.CreateSecurityGroup(ctx, netdriver.SecurityGroupConfig{Name: "nsg", VPCID: vpc})
				if err == nil {
					keep(&nsg, g.ID)
				}

				return err
			}),
			put("nsg metadata", west, "", func(ctx context.Context) error {
				return m.PutAzureNSGMetadata(ctx, nsg, netdriver.AzureNSGMetadata{Location: west})
			}),
			put("rule", west, "/securityRules/r", func(ctx context.Context) error {
				return errOf(m.UpsertAzureNSGRule(ctx, nsg, netdriver.AzureNSGRule{
					Name: "r", Protocol: "Tcp", Access: "Allow", Direction: "Inbound", Priority: 100,
					SourceAddressPrefix: "*", DestinationAddressPrefix: "*", SourcePortRange: "*", DestinationPortRange: "80",
				}))
			}),
			remove("rule", "/securityRules/r", func(ctx context.Context) error { return m.DeleteAzureNSGRule(ctx, nsg, "r") }),
			put("route table", "eastus", "", func(ctx context.Context) error {
				r, err := m.CreateRouteTable(ctx, netdriver.RouteTableConfig{VPCID: vpc})
				if err == nil {
					keep(&table, r.ID)
				}

				return err
			}),
			put("route table metadata", west, "", func(ctx context.Context) error {
				return m.PutAzureRouteTableMetadata(ctx, table, netdriver.AzureRouteTableMetadata{Location: west})
			}),
			put("route", west, "/routes/r", func(ctx context.Context) error {
				return errOf(m.UpsertAzureRoute(ctx, table, netdriver.AzureRoute{Name: "r", AddressPrefix: "0.0.0.0/0", NextHopType: "Internet"}))
			}),
			remove("route", "/routes/r", func(ctx context.Context) error { return m.DeleteAzureRoute(ctx, table, "r") }),
			put("peering", west, "/virtualNetworkPeerings/p", func(ctx context.Context) error {
				remote, err := mock.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.1.0.0/16"})
				if err != nil {
					return err
				}

				return errOf(m.UpsertAzureVNetPeering(ctx, vpc, netdriver.AzureVNetPeering{Name: "p", RemoteVirtualNetworkID: remote.ID}))
			}),
			remove("peering", "/virtualNetworkPeerings/p", func(ctx context.Context) error { return m.DeleteAzureVNetPeering(ctx, vpc, "p") }),
			put("public ip", west, "", func(ctx context.Context) error {
				a, err := m.AllocateAddress(ctx, netdriver.ElasticIPConfig{Location: west})
				if err == nil {
					keep(&ip, a.AllocationID)
				}

				return err
			}),
			put("public ip again", west, "", func(ctx context.Context) error {
				return m.UpdateAzurePublicIP(ctx, ip, netdriver.ElasticIPConfig{Location: west})
			}),
			put("nat", west, "", func(ctx context.Context) error {
				n, err := m.CreateNATGateway(ctx, netdriver.NATGatewayConfig{SubnetID: subnet, Location: west})
				if err == nil {
					keep(&nat, n.ID)
				}

				return err
			}),
			put("nic", west, "/networkInterfaces/nic", func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateNetworkInterface(ctx, opRG, "nic", netdriver.AzureNICConfig{
					Location: west, IPConfigs: []netdriver.AzureIPConfig{{Name: "ip", SubnetID: subnet, Primary: true}},
				}))
			}),
			remove("nic", "/networkInterfaces/nic", func(ctx context.Context) error { return m.DeleteNetworkInterface(ctx, opRG, "nic") }),
			put("gateway", west, "/virtualNetworkGateways/gw", func(ctx context.Context) error {
				m.PutAzureVirtualNetworkGateway(ctx, netdriver.AzureVirtualNetworkGateway{Name: "gw", ResourceGroup: opRG, Location: west})
				return nil
			}),
			remove("gateway", "/virtualNetworkGateways/gw", func(ctx context.Context) error {
				m.DeleteAzureVirtualNetworkGateway(ctx, opRG, "gw")
				return nil
			}),
			{name: "delete gateway again", call: func(ctx context.Context) error {
				m.DeleteAzureVirtualNetworkGateway(ctx, opRG, "gw")
				return nil
			}},
			put("asg", west, "/applicationSecurityGroups/asg", func(ctx context.Context) error {
				m.PutAzureApplicationSecurityGroup(ctx, netdriver.AzureApplicationSecurityGroup{Name: "asg", ResourceGroup: opRG, Location: west})
				return nil
			}),
			put("endpoint", west, "/privateEndpoints/pe", func(ctx context.Context) error {
				m.PutAzurePrivateEndpoint(ctx, netdriver.AzurePrivateEndpoint{Name: "pe", ResourceGroup: opRG, Location: west})
				return nil
			}),
			put("zone group", west, "/privateEndpoints/pe/privateDnsZoneGroups/z", func(ctx context.Context) error {
				return errOf2(m.PutAzurePrivateDNSZoneGroup(ctx, opRG, "pe", netdriver.AzurePrivateDNSZoneGroup{Name: "z"}))
			}),
			remove("zone group", "/privateDnsZoneGroups/z", func(ctx context.Context) error {
				return m.DeleteAzurePrivateDNSZoneGroup(ctx, opRG, "pe", "z")
			}),
			put("generic", west, "/ipGroups/group", func(ctx context.Context) error {
				return errOf2(m.PutAzureNetworkResource(ctx, netdriver.AzureNetworkResource{
					Type: netdriver.AzureTypeIPGroups, Name: "group", ResourceGroup: opRG, Location: west,
				}))
			}),
			remove("generic", "/ipGroups/group", func(ctx context.Context) error {
				return m.DeleteAzureNetworkResource(ctx, netdriver.AzureTypeIPGroups, opRG, "group")
			}),
			remove("nat", "", func(ctx context.Context) error { return m.DeleteNATGateway(ctx, nat) }),
			remove("public ip", "", func(ctx context.Context) error { return m.ReleaseAddress(ctx, ip) }),
			remove("route table", "", func(ctx context.Context) error { return m.DeleteRouteTable(ctx, table) }),
			remove("nsg", "", func(ctx context.Context) error { return m.DeleteSecurityGroup(ctx, nsg) }),
			remove("subnet", "", func(ctx context.Context) error { return m.DeleteSubnet(ctx, subnet) }),
			remove("vnet", "", func(ctx context.Context) error { return m.DeleteVPC(ctx, vpc) }),
		}
	})
}

func TestComputeOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Compute", func(e opEnv) []opStep {
		m := virtualmachines.NewAPI(virtualmachines.New(e.opts), e.chain, "virtualmachines")

		var vm, disk string

		accepted := func(verb, target string, call func(ctx context.Context) error) opStep {
			return opStep{verb, call, verb, "eastus", bothHeaders, target}
		}
		ids := func() []string { return []string{vm} }

		return []opStep{
			{name: "run", call: func(ctx context.Context) error {
				out, err := m.RunInstances(ctx, computedriver.InstanceConfig{ImageID: "img", InstanceType: "Standard_B1s"}, 1)
				if err == nil {
					vm = out[0].ID
				}

				return err
			}},
			{name: "start none", call: func(ctx context.Context) error { return m.StartInstances(ctx, nil) }},
			accepted("powerOff", "", func(ctx context.Context) error { return m.PowerOff(ctx, vm) }),
			accepted("start", "", func(ctx context.Context) error { return m.StartInstances(ctx, ids()) }),
			accepted("restart", "", func(ctx context.Context) error { return m.RebootInstances(ctx, ids()) }),
			accepted("assessPatches", "", func(ctx context.Context) error { return errOf(m.AssessPatches(ctx, vm)) }),
			accepted("runCommand", "", func(ctx context.Context) error { return errOf(m.RunCommand(ctx, vm)) }),
			accepted("reapply", "", func(ctx context.Context) error { return m.Reapply(ctx, vm) }),
			accepted("deallocate", "", func(ctx context.Context) error { return m.Deallocate(ctx, vm) }),
			accepted("delete", "", func(ctx context.Context) error { return m.DeleteInstances(ctx, ids()) }),
			accepted("createOrUpdate", "", func(ctx context.Context) error {
				d, err := m.CreateVolume(ctx, computedriver.VolumeConfig{Size: 8})
				if err == nil {
					disk = d.ID
				}

				return err
			}),
			accepted("createOrUpdate", "", func(ctx context.Context) error {
				return errOf(m.UpdateVolume(ctx, disk, computedriver.VolumeConfig{Size: 16}))
			}),
			accepted("createOrUpdate", "", func(ctx context.Context) error {
				return errOf(m.CreateSnapshot(ctx, computedriver.SnapshotConfig{VolumeID: disk}))
			}),
			accepted("delete", "", func(ctx context.Context) error { return m.DeleteVolume(ctx, disk) }),
			put("gallery", "eastus", "/galleries/g", func(ctx context.Context) error {
				return errOf(m.PutGallery(ctx, computedriver.AzureGallery{Name: "g", Subscription: opSub, ResourceGroup: opRG, Location: west}))
			}),
			put("gallery image", "eastus", "/galleries/g/images/i", func(ctx context.Context) error {
				return errOf(m.PutGalleryImage(ctx, computedriver.AzureGalleryImage{
					Name: "i", Subscription: opSub, ResourceGroup: opRG, Gallery: "g", Location: west,
					Publisher: "p", Offer: "o", SKU: "s", OSType: "Linux", OSState: "Generalized",
				}))
			}),
			remove("gallery image", "/galleries/g/images/i", func(ctx context.Context) error {
				return m.DeleteGalleryImage(ctx, opSub, opRG, "g", "i")
			}),
			remove("gallery", "/galleries/g", func(ctx context.Context) error { return m.DeleteGallery(ctx, opSub, opRG, "g") }),
		}
	})
}

func TestResourceManagerOperations(t *testing.T) {
	checkOperations(t, "Microsoft.Resources", func(e opEnv) []opStep {
		m := armdeployments.NewAPI(armdeployments.New(), e.chain, "armdeployments")
		d := &deploydriver.Deployment{Subscription: opSub, ResourceGroup: opRG, Name: "d", CorrelationID: "C-1"}
		drop := func(ctx context.Context) error { return errOf(m.DeleteDeployment(ctx, opSub, opRG, "d")) }

		return []opStep{
			{"deploy", func(ctx context.Context) error {
				return errOf(m.CreateOrUpdateDeployment(ctx, d))
			}, armdeployments.OperationDeploy, "", statusOnly, "/deployments/d"},
			{"delete", drop, armdeployments.OperationDelete, "", locationOnly, "/deployments/d"},
			{name: "delete again", call: drop},
		}
	})

	checkOperations(t, "Microsoft.Resources", func(e opEnv) []opStep {
		m := resourcegroups.NewAPI(resourcegroups.New(e.opts), e.chain, "resourcegroups")
		inner := vnet.NewAPI(vnet.New(e.opts), e.chain, "vnet")
		m.Put(opSub, opRG, map[string]any{"location": west})
		m.Put(opSub, "target", map[string]any{"location": west})

		const movedID = "/subscriptions/" + opSub + "/resourceGroups/" + opRG + "/providers/Microsoft.Fake/things/a"

		registry := containers.NewRegistry(containers.Cascade)
		registry.Register(anyMover{})
		registry.Register(networkMaker{inner})
		m.SetMembers(registry)

		return []opStep{
			{"move", func(ctx context.Context) error {
				return m.Move(ctx, opSub, opRG, "/subscriptions/"+opSub+"/resourceGroups/target", []string{movedID}, false)
			}, resourcegroups.OperationMove, "", locationOnly, "/resourceGroups/" + opRG},
			// The deletes of what is in the group leave the request the group's
			// own operation.
			{"delete", func(ctx context.Context) error {
				return errOf(m.DeleteResourceGroup(ctx, opSub, opRG))
			}, resourcegroups.OperationDelete, "", locationOnly, "/resourceGroups/" + opRG},
		}
	})
}

// anyMover moves every resource.
type anyMover struct{}

func (anyMover) CheckMove(context.Context, scope.Move) error { return nil }

func (anyMover) Move(context.Context, scope.Move) error { return nil }

// networkMaker is a member whose purge is itself a long-running call.
type networkMaker struct{ *vnet.API }

func (n networkMaker) Purge(ctx context.Context, _ scope.Scope) error {
	return errOf(n.CreateVPC(ctx, netdriver.VPCConfig{CIDRBlock: "10.0.0.0/16"}))
}

// TestFailedCallLeavesNoOperation: a call the provider refuses starts nothing.
func TestFailedCallLeavesNoOperation(t *testing.T) {
	opts := config.NewOptions()
	reg := operations.New(opts.Clock, operations.Limits{Total: 10})
	m := kusto.NewAPI(kusto.New(opts), intercept.New(opts, "azure", intercept.WithOperations(reg)), "kusto")

	err := m.StopCluster(t.Context(), kustodriver.ClusterRef{Subscription: opSub, ResourceGroup: opRG, Name: "none"})
	if err == nil {
		t.Fatal("StopCluster of a missing cluster succeeded")
	}

	if ops, err := reg.ListOperations(t.Context(), opSub, opdriver.Filter{}); err != nil || len(ops) != 0 {
		t.Errorf("operations = %+v, %v; want none", ops, err)
	}
}

// TestFactoryRecordsMarkedOperations: a marked method called through the
// factory's API leaves its record.
func TestFactoryRecordsMarkedOperations(t *testing.T) {
	p := azure.New()
	ctx := scope.WithSubscription(t.Context(), opSub)

	disk, err := p.VirtualMachines.CreateVolume(ctx, computedriver.VolumeConfig{Size: 8})
	if err != nil {
		t.Fatal(err)
	}

	if err := p.VirtualMachines.DeleteVolume(ctx, disk.ID); err != nil {
		t.Fatal(err)
	}

	ops, err := p.Operations.ListOperations(ctx, opSub, opdriver.Filter{Service: "Microsoft.Compute"})
	if err != nil || len(ops) != 2 {
		t.Fatalf("operations = %+v, %v; want a create and a delete", ops, err)
	}

	for _, op := range ops {
		if op.Target != disk.ID || op.Kind != opdriver.KindARM {
			t.Errorf("operation = %+v, want one on %s", op, disk.ID)
		}
	}
}
