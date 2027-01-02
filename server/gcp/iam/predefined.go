package iam

import (
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
	"github.com/stackshy/cloudemu/v2/services/iam/driver/gcproles"
)

const (
	globalRolesPath       = "/v1/roles"
	queryGrantablePath    = "/v1/roles:queryGrantableRoles"
	queryTestablePath     = "/v1/permissions:queryTestablePermissions"
	predefinedRoleEtag    = "AA=="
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
func predefinedRoleJSON(cr *gcproles.Role, full bool) role {
	out := role{Name: cr.Name, Title: cr.Title, Description: cr.Description, Stage: roleStage(cr.Stage), Etag: predefinedRoleEtag}
	if full {
		out.IncludedPermissions = cr.Permissions
	}

	return out
}

// getPredefinedRole answers GET /v1/roles/{id}. A predefined role always
// carries its includedPermissions.
func (*Handler) getPredefinedRole(w http.ResponseWriter, name string) {
	name, _ = url.PathUnescape(name)

	cr, err := gcproles.Find(name)
	if err != nil {
		writeCErr(w, err)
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

	full, ok := h.wantsFullView(w, r, q.Get("view"))
	if !ok {
		return
	}

	// Predefined roles are never deleted, so showDeleted changes no result.
	showDeleted, ok := queryBool(w, q, showDeletedParam)
	if !ok {
		return
	}

	key := listKey(globalRolesPath, strconv.FormatBool(full), strconv.FormatBool(showDeleted))

	window, ok := h.queryPage(w, r, iamdriver.GCPListRoles, key)
	if !ok {
		return
	}

	all := gcproles.Roles()
	items := make([]role, 0, len(all))

	for i := range all {
		items = append(items, predefinedRoleJSON(&all[i], full))
	}

	page, next := paginate(items, window)
	writeJSON(w, listRolesResponse{Roles: page, NextPageToken: next})
}

type queryRolesRequest struct {
	FullResourceName string   `json:"fullResourceName"`
	View             roleView `json:"view"`
	PageSize         int32    `json:"pageSize"`
	PageToken        string   `json:"pageToken"`
}

// queryGrantableRoles answers roles:queryGrantableRoles. The provider decides
// which roles can be granted on the resource.
func (h *Handler) queryGrantableRoles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "queryGrantableRoles requires POST")
		return
	}

	var in queryRolesRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	provider, ok := h.store(w)
	if !ok {
		return
	}

	grantable, err := provider.QueryGrantableRoles(r.Context(), in.FullResourceName)
	if err != nil {
		writeCErr(w, err)
		return
	}

	full, ok := h.wantsFullView(w, r, string(in.View))
	if !ok {
		return
	}

	key := listKey(queryGrantablePath, in.FullResourceName, strconv.FormatBool(full))

	window, ok := h.newPageRequest(w, r, iamdriver.GCPQueryGrantableRoles, key, in.PageSize, in.PageToken)
	if !ok {
		return
	}

	items := grantableRoles(grantable, full)
	page, next := paginate(items, window)
	writeJSON(w, listRolesResponse{Roles: page, NextPageToken: next})
}

// grantableRoles renders the roles of grantable, sorted by name.
func grantableRoles(grantable *iamdriver.GCPGrantableRoles, full bool) []role {
	items := make([]role, 0, len(grantable.Predefined)+len(grantable.Custom))

	for _, name := range grantable.Predefined {
		if cr, found := gcproles.Lookup(name); found {
			items = append(items, predefinedRoleJSON(&cr, full))
		}
	}

	for i := range grantable.Custom {
		props, _ := decodeRoleProps(grantable.Custom[i].AssumeRolePolicyDoc)
		item := toRoleJSON(grantable.Scope, grantable.Custom[i].Name, &props)

		if !full {
			item.IncludedPermissions = nil
		}

		items = append(items, item)
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })

	return items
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
// the permissions that can be tested on the resource.
func (h *Handler) queryTestablePermissions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "queryTestablePermissions requires POST")
		return
	}

	var in queryPermissionsRequest
	if !decodeJSONBody(w, r, &in) {
		return
	}

	provider, ok := h.store(w)
	if !ok {
		return
	}

	cat, err := provider.QueryTestablePermissions(r.Context(), in.FullResourceName)
	if err != nil {
		writeCErr(w, err)
		return
	}

	key := listKey(queryTestablePath, in.FullResourceName)

	window, ok := h.newPageRequest(w, r, iamdriver.GCPQueryTestablePermissions, key, in.PageSize, in.PageToken)
	if !ok {
		return
	}

	items := make([]permission, 0, len(cat))

	for _, p := range cat {
		items = append(items, permission{Name: p.Name, Title: p.Title, Stage: p.Stage, CustomRolesSupportLevel: p.Support})
	}

	page, next := paginate(items, window)
	writeJSON(w, queryPermissionsResponse{Permissions: page, NextPageToken: next})
}
