package iam

import (
	"net/http"
	"slices"
	"strings"
)

const (
	resourceManagerService = "resourcemanager"
	allChildTypes          = "*"
)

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

// childTypes maps a resource type to the types that live below it, for the types
// whose allow policy also covers other types. allChildTypes stands for every type
// of the service. A type that is not listed has no children.
// https://cloud.google.com/iam/docs/resource-types-with-policies
func childTypes() map[string]string {
	return map[string]string{
		"artifactregistry.repositories": "aptartifacts attachments dockerimages files kfpartifacts mavenartifacts " +
			"npmpackages packages pythonpackages rules tags versions yumartifacts",
		"bigquery.datasets": "models routines rowAccessPolicies tables",
		"bigquery.tables":   "rowAccessPolicies",
		"bigtable.instances": "appProfiles authorizedViews backups clusters hotTablets keyvisualizer logicalViews " +
			"materializedViews memoryLayers schemaBundles tables",
		"bigtable.tables":             "authorizedViews schemaBundles",
		"cloudkms.cryptoKeys":         "cryptoKeyVersions",
		"cloudkms.keyRings":           "cryptoKeyVersions cryptoKeys importJobs",
		"cloudsql.instances":          "backupRuns databases schemas sslCerts users",
		"cloudtasks.queues":           "tasks",
		"container.clusters":          allChildTypes,
		"datastore.databases":         allChildTypes,
		"dns.managedZones":            "changes dnsKeys managedZoneOperations resourceRecordSets",
		"healthcare.datasets":         allChildTypes,
		"iam.serviceAccounts":         "serviceAccountApiKeyBindings serviceAccountKeys",
		"privateca.caPools":           "certificateAuthorities certificateRevocationLists certificates",
		"run.jobs":                    "executions tasks",
		"run.services":                "configurations revisions routes",
		"secretmanager.secrets":       "versions",
		"servicedirectory.namespaces": "endpoints services",
		"servicedirectory.services":   "endpoints",
		"spanner.databases":           "backupSchedules databaseOperations databaseRoles sessions",
		"spanner.instances": "backupOperations backupSchedules backups databaseOperations databaseRoles databases " +
			"instanceOperations instancePartitionOperations instancePartitions sessions",
		"storage.buckets":        "anywhereCaches bucketOperations folders managedFolders multipartUploads objects",
		"storage.managedFolders": "folders multipartUploads objects",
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
	// Some permissions name the API: iam.googleapis.com/workforcePools.get.
	perm = strings.Replace(perm, serviceDomain+"/", ".", 1)
	service, rest, _ := strings.Cut(perm, ".")
	kind, _, _ := strings.Cut(rest, ".")

	return service == s.service && (s.types == nil || slices.Contains(s.types, kind))
}

// grantableCustomRoles lists the custom roles of the project or organization of
// resource that have a permission in scope.
func (h *Handler) grantableCustomRoles(r *http.Request, resource resourceName, scope *permissionScope, full bool) []role {
	owner := resource.customRoleScope()
	if owner == "" {
		return nil
	}

	roles := slices.DeleteFunc(h.customRolesOf(r, owner, true), func(cr role) bool {
		return !scope.includesAny(cr.IncludedPermissions)
	})

	if !full {
		for i := range roles {
			roles[i].IncludedPermissions = nil
		}
	}

	return roles
}
