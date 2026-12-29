package azure

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/subscriptions/driver"
)

// notMembers are the services that keep nothing a group delete has to find, by
// Provider field, each with the reason.
func notMembers() map[string]string {
	return map[string]string{
		"Monitor": "metrics and the activity log are read-only views, and its alerts and action groups are copies of " +
			"Insights resources, which that member deletes",
		"CostManagement":    "read-only queries over the inventory",
		"ManagementLocks":   "a lock at or below the group blocks the delete; the locks on a deleted resource go as an extension",
		"PredefinedTags":    "tag names of a subscription, not inside a resource group",
		"RPRegistration":    "resource providers are registered in a subscription",
		"ResourceGroups":    "owns the groups and runs the delete",
		"Subscriptions":     "a subscription contains the groups and stays when one is deleted",
		"Operations":        "the records of a deleted group still answer its polls",
		"PropertyOverlay":   "holds properties of other resources, which go as an extension when their resource is deleted",
		"ResourceDiscovery": "read-only inventory of the other services",
	}
}

// memberMocks returns the stores behind the member table. A storage account
// brings its queues and tables.
func memberMocks(p *Provider) map[any]bool {
	out := map[any]bool{}

	for _, m := range p.members() {
		if s, ok := m.Member.(storageMember); ok {
			out[s.Mock], out[s.queues], out[s.tables] = true, true, true
			continue
		}

		out[m.Member] = true
	}

	return out
}

// services returns the store of each service of p by its Provider field.
func services(p *Provider) map[string]any {
	out := map[string]any{}

	v := reflect.ValueOf(p).Elem()
	for i := range v.NumField() {
		f := v.Field(i)
		if f.Kind() != reflect.Pointer {
			continue
		}

		if mock := f.Elem().FieldByName("Mock"); mock.IsValid() {
			f = mock
		}

		out[v.Type().Field(i).Name] = f.Interface()
	}

	return out
}

// TestGuardAzureMembersRegistered: every service of the Provider is in the
// member table or in notMembers with a reason. Without it, its resources
// outlive their group and are missing from the group's list.
func TestGuardAzureMembersRegistered(t *testing.T) {
	t.Run("deletes report", checkDeletesReported)

	p := New()
	mocks, all, exempt := memberMocks(p), services(p), notMembers()

	if _, err := p.ResourceGroups.ListResourceGroups(t.Context(), "nope"); cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("the group store does not ask Provider.Subscriptions which subscriptions exist: %v", err)
	}

	for _, m := range p.members() {
		if m.list == nil {
			t.Errorf("%T does not say how its resources are listed", m.Member)
		}
	}

	for name, mock := range all {
		_, isExempt := exempt[name]

		switch {
		case !mocks[mock] && !isExempt:
			t.Errorf("Provider.%s is not in members(): add it, or name in notMembers why a group delete leaves it alone", name)
		case mocks[mock] && isExempt:
			t.Errorf("Provider.%s is in members(): delete it from notMembers", name)
		}
	}

	for name := range exempt {
		if all[name] == nil {
			t.Errorf("notMembers names %s, which is no service of the Provider", name)
		}
	}
}

// TestPurgedServicesStayMembers pins services whose resources a group delete has
// always removed, so that none of them moves to notMembers.
func TestPurgedServicesStayMembers(t *testing.T) {
	p := New()
	mocks, all := memberMocks(p), services(p)

	for _, name := range []string{
		"VirtualMachines", "VNet", "LB", "AppGateway", "Firewall", "Bastion", "FrontDoor", "PrivateDNS", "BlobStorage",
		"ManagedIdentity", "LoadTesting", "SignalR", "WebPubSub", "Communication", "DigitalTwins", "ManagedGrafana", "DevCenter",
		"Purview", "ChaosStudio", "ElasticSan", "ManagedLustre", "AppConfiguration", "RedisEnterprise", "HealthcareApis",
		"MongoCluster", "Batch", "StreamAnalytics", "RecoveryServices", "IoTHub", "APIManagement", "Logic", "SQLVirtualMachine",
		"ContainerApps", "Synapse", "AppInsights", "DataFactory",
	} {
		if !mocks[all[name]] {
			t.Errorf("%s is no longer in members()", name)
		}
	}
}

// A resource group lives in a subscription, so every resource goes through the
// subscription check of its group.
func TestGroupsNeedASubscription(t *testing.T) {
	p := New()
	body := map[string]any{"location": "eastus"}

	_, err := p.ResourceGroups.CreateOrUpdateResourceGroup(t.Context(), "nope", "rg", body)
	if cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("create in an unknown subscription: %v, want %s", err, driver.ReasonNotFound)
	}

	if _, err := p.ResourceGroups.DeleteResourceGroup(t.Context(), "nope", "rg"); cerrors.ReasonOf(err) != driver.ReasonNotFound {
		t.Errorf("delete in an unknown subscription: %v, want %s", err, driver.ReasonNotFound)
	}

	p.ResourceGroups.Put(p.SubscriptionID, "rg", body)

	const target = "/subscriptions/nope/resourceGroups/rg"
	for sub, dst := range map[string]string{p.SubscriptionID: target, "nope": target + "2"} {
		if err := p.ResourceGroups.Move(t.Context(), sub, "rg", dst, []string{"x"}, false); cerrors.ReasonOf(err) != driver.ReasonNotFound {
			t.Errorf("move from %s to %s: %v, want %s", sub, dst, err, driver.ReasonNotFound)
		}
	}

	if _, err := p.Subscriptions.CreateSubscription(t.Context(), "nope"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.ResourceGroups.CreateOrUpdateResourceGroup(t.Context(), "nope", "rg", body); err != nil {
		t.Errorf("create after the subscription was added: %v", err)
	}
}

// TestMemberPhases: compute lets go of NICs and disks before the network users
// go, and those go before the network.
func TestMemberPhases(t *testing.T) {
	p := New()

	for name, tc := range map[string]struct {
		member any
		want   int
	}{
		"VirtualMachines": {p.VirtualMachines.Mock, scope.PurgePhaseCompute},
		"LB":              {p.LB.Mock, scope.PurgePhaseNetworkUsers},
		"AppGateway":      {p.AppGateway.Mock, scope.PurgePhaseNetworkUsers},
		"Firewall":        {p.Firewall.Mock, scope.PurgePhaseNetworkUsers},
		"Bastion":         {p.Bastion.Mock, scope.PurgePhaseNetworkUsers},
		"FrontDoor":       {p.FrontDoor.Mock, scope.PurgePhaseNetworkUsers},
		"VNet":            {p.VNet.Mock, scope.PurgePhaseNetwork},
		"PrivateDNS":      {p.PrivateDNS.Mock, scope.PurgePhaseNetwork},
	} {
		ph, ok := tc.member.(scope.PurgePhaser)
		if !ok || ph.PurgePhase() != tc.want {
			t.Errorf("%s is not purged in phase %d", name, tc.want)
		}
	}
}

// TestEmptyGroupHoldsNothing: no service claims a resource in a group that was
// never used, and purging it is no error.
func TestEmptyGroupHoldsNothing(t *testing.T) {
	p := New()
	in := scope.Scope{Subscription: p.SubscriptionID, ResourceGroup: "never-used"}

	for _, m := range p.members() {
		if id, err := m.Holds(context.Background(), in); err != nil || id != "" {
			t.Errorf("%T holds %q, %v", m.Member, id, err)
		}

		if err := m.Purge(context.Background(), in); err != nil {
			t.Errorf("%T purge: %v", m.Member, err)
		}
	}
}

// notReported are the deletes that report no ARM id, by reason.
func notReported() map[string][]string {
	return map[string][]string{
		"data plane: the item has no ARM id": {
			"acr.DeleteImage", "acr.DeleteRepository", "acr.DeleteTag", "ai.DeleteAssistant", "ai.DeleteThread",
			"blobstorage.DeleteBlobSnapshot", "blobstorage.DeleteBlobSnapshots", "blobstorage.DeleteBlobVersion", "blobstorage.DeleteObject",
			"blobstorage.ReleaseContainerLease", "blobstorage.ReleaseLease", "cache.Delete", "cosmosdb.DeleteDocument", "cosmosdb.DeleteItem",
			"databricks.DeleteCatalog", "databricks.DeleteCluster", "databricks.DeleteClusterPolicy", "databricks.DeleteDBFS",
			"databricks.DeleteExternalLocation", "databricks.DeleteGitCredential", "databricks.DeleteInstancePool",
			"databricks.DeleteJob", "databricks.DeleteMetastore", "databricks.DeletePipeline", "databricks.DeletePrincipal",
			"databricks.DeleteRepo", "databricks.DeleteRun", "databricks.DeleteSQLWarehouse", "databricks.DeleteSchema",
			"databricks.DeleteSecret", "databricks.DeleteSecretACL", "databricks.DeleteSecretScope",
			"databricks.DeleteServingEndpoint", "databricks.DeleteStorageCredential", "databricks.DeleteTable",
			"databricks.DeleteToken", "databricks.DeleteVolume", "databricks.DeleteWorkspaceObject",
			"keyvault.DeleteCertificate", "keyvault.DeleteCertificateContacts",
			"keyvault.DeleteCertificateIssuer", "keyvault.DeleteKey", "keyvault.DeleteKeyVaultSecret", "keyvault.DeleteSecret",
			"loadbalancer.DeregisterTargets", "loganalytics.DeleteLogStream", "notificationhubs.DeleteRegistration",
			"search.DeleteAlias", "search.DeleteDataSource", "search.DeleteIndex", "search.DeleteIndexer", "search.DeleteSkillset",
			"search.DeleteSynonymMap", "servicebus.DeleteMessage", "servicebus.DeleteMessageBatch",
		},
		"part of a resource that stays, or that another delete reports": {
			"acr.DeleteLifecyclePolicy", "blobstorage.DeleteBlobImmutabilityPolicy",
			"blobstorage.DeleteBucketPolicy", "blobstorage.DeleteBucketTagging", "blobstorage.DeleteCORSConfig",
			"blobstorage.DeleteObjectTagging", "cosmosdb.DeleteIndex", "functions.DeleteFunctionConcurrency",
			"functions.DeleteSiteMeta", "search.DeleteQueryKey", "vnet.DeleteAzureNSGMetadata",
			"vnet.DeleteAzureRouteTableMetadata", "vnet.DeleteAzureVNetMetadata", "vnet.DeleteRoute",
		},
		"portable model only: Azure has no such resource": {
			"dns.DeleteHealthCheck", "functions.DeleteAlias", "functions.DeleteEventSourceMapping", "functions.DeleteLayerVersion",
			"iam.DeleteAccessKey", "iam.DeleteGroup", "iam.DeleteInstanceProfile", "iam.DeletePolicy", "iam.DeletePolicyVersion",
			"iam.DeleteRole", "iam.DeleteUser", "loadbalancer.DeleteListener", "loadbalancer.DeleteLoadBalancer",
			"loadbalancer.DeleteRule", "loadbalancer.DeleteTargetGroup", "loganalytics.DeleteMetricFilter",
			"loganalytics.DeleteSubscriptionFilter", "mysqlflex.DeleteCluster", "mysqlflex.DeleteClusterSnapshot",
			"mysqlflex.DeleteSnapshot", "postgresflex.DeleteCluster", "postgresflex.DeleteClusterSnapshot",
			"postgresflex.DeleteSnapshot", "sql.DeleteClusterSnapshot", "sql.DeleteSnapshot",
			"virtualmachines.DeleteLaunchTemplate", "virtualmachines.DeleteScalingPolicy", "vnet.DeleteFlowLog",
			"vnet.DeleteInternetGateway", "vnet.DeleteNetworkACL", "vnet.DeletePeeringConnection", "vnet.DeleteVPCEndpoint",
		},
		"the store does not know the ARM id; the delete of the account or database covers it": {
			"cosmosdb.DeleteTable", "servicebus.DeleteQueue",
		},
		"the purge of extensions itself, or the group delete, which reports to the registry": {
			"eventgrid.DeleteScopedSubscriptionsUnder", "iam.DeleteRoleAssignmentsUnder", "resourcegroups.DeleteResourceGroup",
			"tagsatscope.Delete",
		},
	}
}

// checkDeletesReported: every delete of a member reports the ARM id, so
// the tags, locks, event subscriptions and diagnostic settings on the resource
// go with it. A delete without a report must be in notReported with its reason.
func checkDeletesReported(t *testing.T) {
	allowed := map[string]bool{}

	for _, names := range notReported() {
		for _, n := range names {
			allowed[n] = true
		}
	}

	for _, m := range New().members() {
		if _, ok := m.Member.(reporter); !ok && reflect.TypeOf(m.Member) != reflect.TypeOf(New().ScopeTags.Mock) {
			t.Errorf("%T does not embed containers.Reporter", m.Member)
		}
	}

	dirs, err := filepath.Glob("*/container.go")
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no provider package found: %v", err)
	}

	for _, file := range dirs {
		pkg := filepath.Dir(file)
		for name, reports := range deleteMethods(t, pkg) {
			key := pkg + "." + name

			switch {
			case !reports && !allowed[key]:
				t.Errorf("%s reports no deleted ARM id: defer m.Deleted or m.DeletedID as its first statement", key)
			case reports && allowed[key]:
				t.Errorf("%s reports its id now: delete it from notReported", key)
			}

			delete(allowed, key)
		}
	}

	for key := range allowed {
		t.Errorf("notReported names %s, which is no delete of a member", key)
	}
}

// deleteMethods returns the exported deletes of the Mock in dir and whether each
// one reports: itself, or through the method of the Mock it calls.
func deleteMethods(t *testing.T, dir string) map[string]bool {
	t.Helper()

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}

	calls := map[string][]string{}

	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, "_gen.go") {
			continue
		}

		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}

		for _, d := range parsed.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv != nil && receiver(fn) == "Mock" {
				calls[fn.Name.Name] = callsOf(fn)
			}
		}
	}

	out := map[string]bool{}

	for name := range calls {
		if strings.HasPrefix(name, "Delete") || strings.HasPrefix(name, "Release") || strings.HasPrefix(name, "Deregister") {
			out[name] = reports(calls, name, map[string]bool{})
		}
	}

	return out
}

func receiver(fn *ast.FuncDecl) string {
	star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return ""
	}

	id, _ := star.X.(*ast.Ident)
	if id == nil {
		return ""
	}

	return id.Name
}

// callsOf returns the names of the methods fn calls.
func callsOf(fn *ast.FuncDecl) []string {
	var out []string

	ast.Inspect(fn, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
				out = append(out, sel.Sel.Name)
			}
		}

		return true
	})

	return out
}

func reports(calls map[string][]string, name string, seen map[string]bool) bool {
	if name == "Deleted" || name == "DeletedID" {
		return true
	}

	if seen[name] {
		return false
	}

	seen[name] = true

	return slices.ContainsFunc(calls[name], func(c string) bool { return reports(calls, c, seen) })
}
