package iam

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	rolecatalog "github.com/stackshy/cloudemu/v2/providers/gcp/iam/catalog"
)

const (
	globalRolesPath       = "/v1/roles"
	queryGrantablePath    = "/v1/roles:queryGrantableRoles"
	queryTestablePath     = "/v1/permissions:queryTestablePermissions"
	viewBasic             = "BASIC"
	viewFull              = "FULL"
	predefinedRoleEtag    = "AA=="
	defaultGrantablePage  = 300
	maxGrantablePage      = 2000
	defaultTestablePage   = 100
	maxTestablePage       = 1000
	defaultRolesListPage  = 300
	maxRolesListPage      = 1000
	fullResourceNameField = "fullResourceName"
	showDeletedParam      = "showDeleted"
)

// isGlobalPath reports whether path is one of the project-less IAM paths:
// /v1/roles, /v1/roles/{role}, the queryGrantableRoles call and the
// queryTestablePermissions call.
func isGlobalPath(path string) bool {
	return path == globalRolesPath || path == queryGrantablePath || path == queryTestablePath ||
		strings.HasPrefix(path, globalRolesPath+"/")
}

// serveGlobal handles the paths of isGlobalPath.
func (h *Handler) serveGlobal(w http.ResponseWriter, r *http.Request) {
	switch p := strings.TrimRight(r.URL.Path, "/"); {
	case p == queryGrantablePath:
		h.queryGrantableRoles(w, r)
	case p == queryTestablePath:
		h.queryTestablePermissions(w, r)
	case p == globalRolesPath && r.Method == http.MethodGet:
		h.listGlobalRoles(w, r)
	case strings.HasPrefix(p, globalRolesPath+"/") && r.Method == http.MethodGet:
		h.getPredefinedRole(w, strings.TrimPrefix(p, "/v1/"))
	default:
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "unsupported verb on "+p+": "+r.Method)
	}
}

// predefinedRoleJSON renders a catalog role; includedPermissions only under view FULL.
func predefinedRoleJSON(cr *rolecatalog.Role, full bool) role {
	out := role{Name: cr.Name, Title: cr.Title, Description: cr.Description, Stage: cr.Stage, Etag: predefinedRoleEtag}
	if full {
		out.IncludedPermissions = cr.Permissions
	}

	return out
}

// getPredefinedRole answers GET /v1/roles/{id}. A predefined role always
// carries its includedPermissions.
func (*Handler) getPredefinedRole(w http.ResponseWriter, name string) {
	name, _ = url.PathUnescape(name)

	cr, ok := rolecatalog.Lookup(name)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "The role named "+name+" was not found.")
		return
	}

	writeJSON(w, predefinedRoleJSON(&cr, true))
}

// listGlobalRoles answers GET /v1/roles. With no parent it lists the
// predefined roles; a projects/{p} or organizations/{o} parent lists that
// scope's custom roles. view=FULL adds includedPermissions.
func (h *Handler) listGlobalRoles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	if parent := q.Get("parent"); parent != "" {
		scope := roleScopeOf(parent + "/roles/x")
		if scope == "" {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid parent "+parent)
			return
		}

		h.listRoles(w, r, scope)

		return
	}

	full, ok := wantsFullView(w, q.Get("view"))
	if !ok {
		return
	}

	// Predefined roles are never deleted, so showDeleted changes no result.
	showDeleted, ok := queryBool(w, q, showDeletedParam)
	if !ok {
		return
	}

	key := listKey(globalRolesPath, strconv.FormatBool(full), strconv.FormatBool(showDeleted))

	window, ok := queryPage(w, r, key, defaultRolesListPage, maxRolesListPage)
	if !ok {
		return
	}

	all := rolecatalog.Roles()
	items := make([]role, 0, len(all))

	for i := range all {
		items = append(items, predefinedRoleJSON(&all[i], full))
	}

	page, next := paginate(items, window)
	writeJSON(w, listRolesResponse{Roles: page, NextPageToken: next})
}

type queryRolesRequest struct {
	FullResourceName string `json:"fullResourceName"`
	View             string `json:"view"`
	PageSize         int32  `json:"pageSize"`
	PageToken        string `json:"pageToken"`
}

// queryGrantableRoles answers roles:queryGrantableRoles: every predefined role
// plus the custom roles of the project or organization the resource lives in.
func (h *Handler) queryGrantableRoles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "queryGrantableRoles requires POST")
		return
	}

	var in queryRolesRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if in.FullResourceName == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid argument: "+fullResourceNameField+" is required.")
		return
	}

	full, ok := wantsFullView(w, in.View)
	if !ok {
		return
	}

	key := listKey(queryGrantablePath, in.FullResourceName, strconv.FormatBool(full))

	window, ok := newPageRequest(w, key, in.PageSize, in.PageToken, defaultGrantablePage, maxGrantablePage)
	if !ok {
		return
	}

	all := rolecatalog.Roles()
	items := make([]role, 0, len(all))

	for i := range all {
		items = append(items, predefinedRoleJSON(&all[i], full))
	}

	if scope := scopeOfResourceName(in.FullResourceName); scope != "" {
		items = append(items, h.customRolesOf(r, scope, full)...)
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	page, next := paginate(items, window)
	writeJSON(w, listRolesResponse{Roles: page, NextPageToken: next})
}

// scopeOfResourceName maps a full resource name such as
// //cloudresourcemanager.googleapis.com/projects/p to the role scope that
// holds its custom roles, or "" when the resource is neither a project nor an
// organization (or lives below one, which inherits the same roles).
func scopeOfResourceName(full string) string {
	path := strings.TrimPrefix(full, "//")
	if _, rest, ok := strings.Cut(path, "/"); ok {
		path = rest
	}

	parts := strings.Split(path, "/")
	if len(parts) < 2 || parts[1] == "" {
		return ""
	}

	switch parts[0] {
	case "projects":
		return parts[1]
	case "organizations":
		return orgScope(parts[1])
	}

	return ""
}

type permission struct {
	Name                    string `json:"name"`
	Title                   string `json:"title,omitempty"`
	Stage                   string `json:"stage,omitempty"`
	CustomRolesSupportLevel string `json:"customRolesSupportLevel,omitempty"`
}

type queryPermissionsRequest struct {
	FullResourceName string `json:"fullResourceName"`
	PageSize         int32  `json:"pageSize"`
	PageToken        string `json:"pageToken"`
}

type queryPermissionsResponse struct {
	Permissions   []permission `json:"permissions"`
	NextPageToken string       `json:"nextPageToken,omitempty"`
}

// queryTestablePermissions answers permissions:queryTestablePermissions with
// the permissions of the catalog.
func (*Handler) queryTestablePermissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "queryTestablePermissions requires POST")
		return
	}

	var in queryPermissionsRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	if in.FullResourceName == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid argument: "+fullResourceNameField+" is required.")
		return
	}

	key := listKey(queryTestablePath, in.FullResourceName)

	window, ok := newPageRequest(w, key, in.PageSize, in.PageToken, defaultTestablePage, maxTestablePage)
	if !ok {
		return
	}

	cat := rolecatalog.Permissions()
	items := make([]permission, 0, len(cat))

	for _, p := range cat {
		items = append(items, permission{Name: p.Name, Title: p.Title, Stage: p.Stage, CustomRolesSupportLevel: p.Support})
	}

	page, next := paginate(items, window)
	writeJSON(w, queryPermissionsResponse{Permissions: page, NextPageToken: next})
}
