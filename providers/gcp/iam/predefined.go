package iam

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	resourceManagerService = "resourcemanager"
	allChildTypes          = "*"
	anyBucketProject       = "_"

	serviceDomain  = ".googleapis.com"
	storageService = "storage"

	projectsSeg      = "projects"
	foldersSeg       = "folders"
	organizationsSeg = "organizations"

	minResourcePath = 2 // a collection and an ID
	// maxStoragePath splits projects/_/buckets/{b}/objects/{o} into its parts;
	// the object name may itself contain slashes.
	maxStoragePath = 6
)

var servicePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// QueryGrantableRoles returns the predefined roles, and the custom roles of the
// project or organization the resource is or lives in, that have a permission
// for the resource or for the resources below it.
// https://cloud.google.com/iam/docs/viewing-grantable-roles
func (m *Mock) QueryGrantableRoles(ctx context.Context, fullResourceName string) (*driver.GCPGrantableRoles, error) {
	resource, err := requireResourceName(fullResourceName)
	if err != nil {
		return nil, err
	}

	applies := scopeOfResource(resource, gcproles.HasResource)
	out := &driver.GCPGrantableRoles{Scope: resource.customRoleScope()}

	for _, r := range gcproles.Roles() {
		if applies.includesAny(r.Permissions) || applies.includesAny(unlistedPermissions(r.Name)) {
			out.Predefined = append(out.Predefined, r.Name)
		}
	}

	if out.Scope == "" {
		return out, nil
	}

	// A fresh request drops a caller's scope.AllProjects, which would list the
	// roles of other projects. Cancellation and deadline stay on ctx.
	custom, err := m.ListRoles(scope.WithRequest(ctx, scope.Request{Project: out.Scope}))
	if err != nil {
		return nil, err
	}

	out.Custom = slices.DeleteFunc(custom, func(r driver.RoleInfo) bool {
		var def struct{ IncludedPermissions []string }

		// A definition the portable API stored need not be JSON.
		return json.Unmarshal([]byte(r.AssumeRolePolicyDoc), &def) != nil || !applies.includesAny(def.IncludedPermissions)
	})

	return out, nil
}

// QueryTestablePermissions returns the permissions of the resource and of the
// resources below it. A project or a folder does not list the permissions that
// are only usable above it.
// https://cloud.google.com/iam/docs/reference/rest/v1/permissions/queryTestablePermissions
func (*Mock) QueryTestablePermissions(_ context.Context, fullResourceName string) ([]gcproles.Permission, error) {
	resource, err := requireResourceName(fullResourceName)
	if err != nil {
		return nil, err
	}

	applies := scopeOfResource(resource, gcproles.HasResource)
	level := resource.level()

	return slices.DeleteFunc(gcproles.Permissions(), func(p gcproles.Permission) bool {
		return !applies.includes(p.Name) || !usableAt(p.Name, level)
	}), nil
}

// resourceName is a full resource name, such as
// //compute.googleapis.com/projects/p/zones/z/instances/i.
// https://cloud.google.com/iam/docs/full-resource-names
type resourceName struct {
	service string   // "compute"
	path    []string // "projects", "p", "zones", "z", "instances", "i"
}

// requireResourceName parses the fullResourceName of a request.
func requireResourceName(full string) (resourceName, error) {
	if full == "" {
		return resourceName{}, cerrors.New(cerrors.InvalidArgument, "Invalid argument: fullResourceName is required.")
	}

	name, ok := parseResourceName(full)
	if !ok {
		return resourceName{}, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for full_resource_name: %s"+
			". It must be a full resource name, for example //cloudresourcemanager.googleapis.com/projects/my-project.",
			strconv.Quote(full))
	}

	return name, nil
}

func parseResourceName(full string) (resourceName, bool) {
	rest, hasSlashes := strings.CutPrefix(full, "//")
	host, path, _ := strings.Cut(rest, "/")
	service, isGoogle := strings.CutSuffix(host, serviceDomain)

	if !hasSlashes || !isGoogle || !servicePattern.MatchString(service) {
		return resourceName{}, false
	}

	limit := -1
	if service == storageService {
		limit = maxStoragePath
	}

	parts := strings.SplitN(path, "/", limit)
	if len(parts) < minResourcePath || slices.Contains(parts, "") {
		return resourceName{}, false
	}

	return resourceName{service: service, path: parts}, true
}

// level is the level of the resource in the resource hierarchy.
func (n resourceName) level() resourceLevel {
	switch n.path[0] {
	case organizationsSeg:
		return levelOrganization
	case foldersSeg:
		return levelFolder
	}

	return levelProject
}

// customRoleScope is the role scope that holds the custom roles of the project
// or organization the resource is or lives in, or "" when it is in neither.
func (n resourceName) customRoleScope() string {
	switch n.path[0] {
	case projectsSeg:
		// "_" stands for no particular project, as in a bucket name.
		if n.path[1] == anyBucketProject {
			return ""
		}

		return n.path[1]
	case organizationsSeg:
		return driver.GCPOrgScopePrefix + n.path[1]
	}

	return ""
}

// permissionService is the service name that the permissions of an API service
// start with ("resourcemanager" for cloudresourcemanager.googleapis.com). It is
// the API's own name for the services not listed.
func permissionService(api string) string {
	switch api {
	case "cloudresourcemanager":
		return resourceManagerService
	case "cloudbilling":
		return "billing"
	case "bigtableadmin":
		return "bigtable"
	case "sqladmin":
		return "cloudsql"
	case "firestore":
		return "datastore"
	}

	return api
}

// unlistedPermissions returns the permissions of a predefined role that the
// roles reference does not list, so the catalog lacks them. They only decide
// where the role is grantable.
// https://cloud.google.com/spanner/docs/iam#database-roles
func unlistedPermissions(role string) []string {
	if role == "roles/spanner.databaseRoleUser" {
		return []string{"spanner.databaseRoles.use"}
	}

	return nil
}

// childTypes maps a resource type to the types that live below it, for the types
// whose allow policy also covers other types. allChildTypes stands for every type
// of the service. The permission names do not show which type is below which, so
// the table follows the resource paths of each API. A type that is not listed
// matches only the permissions for itself.
// https://cloud.google.com/iam/docs/resource-types-with-policies
func childTypes() map[string]string {
	return map[string]string{
		"aiplatform.dataItems":     "annotations",
		"aiplatform.datasets":      "annotationSpecs annotations dataItems datasetVersions",
		"aiplatform.entityTypes":   "features",
		"aiplatform.featureGroups": "featureMonitors features",
		"aiplatform.featurestores": "entityTypes features",
		"aiplatform.reasoningEngines": "memories memoryRevisions reasoningEngineRuntimeRevisions " +
			"sandboxEnvironments sessionEvents sessions",
		"analyticshub.dataExchanges": "listings queryTemplates",
		"apigateway.apis":            "apiconfigs",
		"apigee.environments": "archivedeployments caches deployments flowhooks keystorealiases keystores " +
			"keyvaluemapentries keyvaluemaps queries references resourcefiles targetservers traceconfig " +
			"traceconfigoverrides tracesessions",
		"artifactregistry.repositories": "aptartifacts attachments dockerimages files kfpartifacts mavenartifacts " +
			"npmpackages packages pythonpackages rules tags versions yumartifacts",
		"beyondcorp.securityGateways": "sgApplications",
		"bigquery.datasets":           "models routines rowAccessPolicies tables",
		"bigquery.tables":             "rowAccessPolicies",
		"bigtable.instances": "appProfiles authorizedViews backups clusters hotTablets keyvisualizer logicalViews " +
			"materializedViews memoryLayers schemaBundles tables",
		"bigtable.tables":               "authorizedViews schemaBundles",
		"cloudbuild.connections":        "repositories",
		"clouddeploy.deliveryPipelines": "automationRuns automations jobRuns releases rollouts",
		"cloudkms.cryptoKeys":           "cryptoKeyVersions",
		"cloudkms.keyRings":             "cryptoKeyVersions cryptoKeys importJobs",
		"cloudsql.instances":            "backupRuns databases schemas sslCerts users",
		"cloudtasks.queues":             "tasks",
		"connectors.connections":        "actions entities entityTypes eventSubscriptions",
		"container.clusters":            allChildTypes,
		"datacatalog.entryGroups":       "entries",
		"datacatalog.taxonomies":        "categories",
		"dataform.repositories": "commentThreads comments compilationResults releaseConfigs workflowConfigs " +
			"workflowInvocations workspaces",
		"dataplex.entryGroups": "entries entryLinks",
		"dataplex.lakes": "assetActions assets content entities environments lakeActions partitions tasks " +
			"zoneActions zones",
		"dataplex.zones":      "assetActions assets entities partitions zoneActions",
		"datastore.databases": allChildTypes,
		"discoveryengine.collections": "agentFiles agentIamProposals agents analytics answers assistAnswers assistants " +
			"branches cannedQueries completionConfigs completionSuggestions connectorRuns controls conversations " +
			"dataConnectors dataStores documents engines models schemas servingConfigs sessions siteSearchEngines " +
			"sitemaps suggestionDenyListEntries targetSites userEvents widgetConfigs",
		"discoveryengine.dataStores": "answers branches completionConfigs completionSuggestions controls conversations " +
			"documents models schemas servingConfigs sessions siteSearchEngines sitemaps suggestionDenyListEntries " +
			"targetSites userEvents widgetConfigs",
		"discoveryengine.engines": "agentFiles agentIamProposals agents analytics answers assistAnswers assistants " +
			"cannedQueries completionConfigs controls conversations servingConfigs sessions widgetConfigs",
		"dns.managedZones":    "changes dnsKeys managedZoneOperations resourceRecordSets",
		"gkehub.memberships":  "membershipbindings membershipfeatures rbacrolebindings",
		"healthcare.datasets": allChildTypes,
		"iam.serviceAccounts": "serviceAccountApiKeyBindings serviceAccountKeys",
		"iam.workforcePools": "workforcePoolInstalledApps workforcePoolProviderKeys " +
			"workforcePoolProviderScimGroups workforcePoolProviderScimUsers workforcePoolProviders " +
			"workforcePoolSubjects",
		"logging.buckets":             "links views",
		"metastore.databases":         "tables",
		"metastore.services":          "backups databases imports migrations tables",
		"networkconnectivity.hubs":    "groups hubRouteTables hubRoutes",
		"privateca.caPools":           "certificateAuthorities certificateRevocationLists certificates",
		"proximitybeacon.beacons":     "attachments",
		"resourcemanager.tagKeys":     "tagHolds tagValueBindings tagValues",
		"resourcemanager.tagValues":   "tagHolds tagValueBindings",
		"run.jobs":                    "executions tasks",
		"run.services":                "configurations revisions routes",
		"secretmanager.secrets":       "versions",
		"securitycenter.sources":      "findingexternalsystems findings findingsecuritymarks",
		"servicedirectory.namespaces": "endpoints services",
		"servicedirectory.services":   "endpoints",
		"spanner.databases":           "backupSchedules databaseOperations databaseRoles sessions",
		"spanner.instances": "backupOperations backupSchedules backups databaseOperations databaseRoles databases " +
			"instanceOperations instancePartitionOperations instancePartitions sessions",
		"storage.buckets":                  "anywhereCaches bucketOperations folders managedFolders multipartUploads objects",
		"storage.managedFolders":           "folders multipartUploads objects",
		"visionai.clusters":                "analyses events series streams",
		"workflows.workflows":              "callbacks executions stepEntries",
		"workstations.workstationClusters": "workstationConfigs workstations",
		"workstations.workstationConfigs":  "workstations",
	}
}

// permissionScope is the set of permissions that apply to a resource or to the
// resources below it.
type permissionScope struct {
	everything bool     // of every service
	service    string   // "storage"
	types      []string // "buckets", "objects"; nil is every type of service
}

// scopeOfResource returns the permissions that apply to n or below it. Everything
// lives below a project, folder or organization. A type the catalog has no
// permissions for falls back to every permission of its service.
func scopeOfResource(n resourceName, isType func(resource string) bool) permissionScope {
	service := permissionService(n.service)
	last := len(n.path) - minResourcePath
	kind := n.path[last]

	switch kind {
	case projectsSeg, foldersSeg, organizationsSeg:
		if service == resourceManagerService {
			return permissionScope{everything: true}
		}

		if last == 0 {
			return permissionScope{service: service}
		}
	}

	// The type of a nested collection can carry the name of its parent:
	// serviceAccounts/{a}/keys are serviceAccountKeys.
	if parent := last - minResourcePath; !isType(service+"."+kind) && parent >= 0 {
		kind = strings.TrimSuffix(n.path[parent], "s") + strings.ToUpper(kind[:1]) + kind[1:]
	}

	children := childTypes()[service+"."+kind]
	if children == allChildTypes || !isType(service+"."+kind) {
		return permissionScope{service: service}
	}

	return permissionScope{service: service, types: append(strings.Fields(children), kind)}
}

// includesAny reports whether one of perms is in the scope.
func (s *permissionScope) includesAny(perms []string) bool {
	return s.everything || slices.ContainsFunc(perms, s.includes)
}

func (s *permissionScope) includes(perm string) bool {
	if s.everything {
		return true
	}

	// Some permissions name the API: iam.googleapis.com/workforcePools.get.
	perm = strings.Replace(perm, serviceDomain+"/", ".", 1)
	service, rest, _ := strings.Cut(perm, ".")
	kind, _, _ := strings.Cut(rest, ".")

	return service == s.service && (s.types == nil || slices.Contains(s.types, kind))
}
