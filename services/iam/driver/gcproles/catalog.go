// Package gcproles is the static catalog of GCP predefined IAM roles and the
// permissions they include. It backs roles.get / roles.list on predefined
// roles, roles.queryGrantableRoles, permissions.queryTestablePermissions and
// the permission validation of custom role create and patch.
//
// The data comes from Google's published IAM reference: permissions.txt from the
// custom role support levels, roles.txt from the predefined role tables.
// `go run ./internal/gcpiamgen -pages <dir> -date <YYYY-MM-DD>` rebuilds both files.
package gcproles

import (
	"sort"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Prefix is the resource-name prefix of every predefined role.
const Prefix = "roles/"

// Stage values of a role or permission.
const (
	StageGA   = "GA"
	StageBeta = "BETA"
)

// supportNone is the custom role support level of a permission that no custom
// role may include. The other levels, SUPPORTED and TESTING, may be included.
const supportNone = "NOT_SUPPORTED"

// Role is one predefined role.
type Role struct {
	Name        string
	Title       string
	Description string
	Stage       string
	Permissions []string
}

// Permission is one testable permission.
type Permission struct {
	Name  string
	Title string
	Stage string
	// Support is the customRolesSupportLevel: SUPPORTED, TESTING or
	// NOT_SUPPORTED.
	Support string
}

// Lookup returns the predefined role named name ("roles/viewer").
func Lookup(name string) (Role, bool) {
	r, ok := roleTable()[name]
	return r, ok
}

// Find is Lookup with the error roles.get answers.
func Find(name string) (Role, error) {
	r, ok := Lookup(name)
	if !ok {
		return r, cerrors.New(cerrors.NotFound, "The role named "+name+" was not found.")
	}

	return r, nil
}

// Roles returns every predefined role sorted by name.
func Roles() []Role {
	t := roleTable()
	out := make([]Role, 0, len(t))

	for _, r := range t {
		out = append(out, r)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Permissions returns every documented permission sorted by name.
func Permissions() []Permission {
	t := permissions().byName
	out := make([]Permission, 0, len(t))

	for _, p := range t {
		out = append(out, p)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Valid reports whether p is a permission a custom role may include.
func Valid(p string) bool {
	perm, ok := permissions().byName[p]
	return ok && perm.Support != supportNone
}

// HasResource reports whether any permission is for the resource type named
// resource ("storage.objects").
func HasResource(resource string) bool {
	_, ok := permissions().byResource[resource]
	return ok
}

// Held returns the permissions the predefined role name grants, or nil when
// name is not a predefined role.
func Held(name string) []string {
	r, ok := Lookup(name)
	if !ok {
		return nil
	}

	return r.Permissions
}

var (
	roleTable   = sync.OnceValue(buildRoles)       //nolint:gochecknoglobals // immutable catalog, built once
	permissions = sync.OnceValue(buildPermissions) //nolint:gochecknoglobals // immutable catalog, built once
)
