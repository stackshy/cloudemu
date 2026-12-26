package iam

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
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

// resourceName is a full resource name, such as
// //compute.googleapis.com/projects/p/zones/z/instances/i.
// https://cloud.google.com/iam/docs/full-resource-names
type resourceName struct {
	service string   // "compute"
	path    []string // "projects", "p", "zones", "z", "instances", "i"
}

// requireResourceName parses the fullResourceName of a request. It writes a 400
// and returns false when it is missing or malformed.
func requireResourceName(w http.ResponseWriter, full string) (resourceName, bool) {
	if full == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid argument: "+fullResourceNameField+" is required.")
		return resourceName{}, false
	}

	name, ok := parseResourceName(full)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid value for full_resource_name: "+strconv.Quote(full)+
			". It must be a full resource name, for example //cloudresourcemanager.googleapis.com/projects/my-project.")
	}

	return name, ok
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

// customRoleScope is the role scope that holds the custom roles of the project
// or organization the resource is or lives in, or "" when it is in neither.
func (n resourceName) customRoleScope() string {
	switch n.path[0] {
	case projectsSeg:
		return n.path[1]
	case organizationsSeg:
		return orgScope(n.path[1])
	}

	return ""
}
