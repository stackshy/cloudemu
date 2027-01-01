package iam

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

const (
	classicAdministratorsSuffix = "classicadministrators"
	permissionsSuffix           = "permissions"
)

// serveClassicAdministrators answers the subscription classicAdministrators
// list (api-version 2015-07-01). Classic Service Administrator and
// Co-Administrator roles were fully retired in May 2026, so the list is empty.
func serveClassicAdministrators(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet || id != "" {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed,
			"classicAdministrators only supports GET on the collection"))
		return
	}

	writeARMJSON(w, http.StatusOK, classicAdministratorList{Value: []struct{}{}})
}

// classicAdministratorList is the classicAdministrators list envelope.
type classicAdministratorList struct {
	Value []struct{} `json:"value"`
}

// callerPermissionList is the Microsoft.Authorization/permissions envelope.
type callerPermissionList struct {
	Value []callerPermission `json:"value"`
}

// callerPermission is one entry returned by Microsoft.Authorization/permissions.
type callerPermission struct {
	Actions        []string `json:"actions"`
	NotActions     []string `json:"notActions"`
	DataActions    []string `json:"dataActions"`
	NotDataActions []string `json:"notDataActions"`
}

// servePermissions answers GET {scope}/providers/Microsoft.Authorization/permissions
// (api-version 2022-04-01): the caller's effective permissions at the scope.
// CloudEmu does not enforce RBAC on incoming requests, so every caller may do
// everything, and the answer says so rather than inventing a narrower set.
func servePermissions(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet || id != "" {
		writeCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "permissions only supports GET on the collection"))
		return
	}

	all := callerPermission{
		Actions:        []string{"*"},
		NotActions:     []string{},
		DataActions:    []string{"*"},
		NotDataActions: []string{},
	}

	writeARMJSON(w, http.StatusOK, callerPermissionList{Value: []callerPermission{all}})
}
