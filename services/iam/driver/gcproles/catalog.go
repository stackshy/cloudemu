// Package gcproles is the static catalog of GCP predefined IAM roles and the
// permissions they include. It backs roles.get / roles.list on predefined
// roles, roles.queryGrantableRoles, permissions.queryTestablePermissions and
// the permission validation of custom role create and patch.
//
// The catalog holds the commonly used roles with a representative permission
// list per role, not Google's full set of several thousand permissions.
package gcproles

import (
	"regexp"
	"sort"
	"strings"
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

// permissionShape is the {service}.{resource}.{verb} form of a permission.
var permissionShape = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*(\.[a-zA-Z][a-zA-Z0-9]*){2,}$`)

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

// Permissions returns the union of every predefined role's permissions,
// sorted, as testable permissions.
func Permissions() []Permission {
	names := permissionSet()
	out := make([]Permission, 0, len(names))

	for n := range names {
		out = append(out, Permission{Name: n, Title: n, Stage: StageGA})
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// Valid reports whether p is a permission a custom role may include. A
// permission is accepted when a predefined role carries it, or when it has the
// {service}.{resource}.{verb} shape of a known Google Cloud service.
func Valid(p string) bool {
	if permissionSet()[p] {
		return true
	}

	if !permissionShape.MatchString(p) {
		return false
	}

	service, _, _ := strings.Cut(p, ".")

	return knownServices()[service]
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
	roleTable     = sync.OnceValue(buildRoles)    //nolint:gochecknoglobals // immutable catalog, built once
	permissionSet = sync.OnceValue(buildPerms)    //nolint:gochecknoglobals // immutable catalog, built once
	knownServices = sync.OnceValue(buildServices) //nolint:gochecknoglobals // immutable catalog, built once
)

func buildPerms() map[string]bool {
	out := map[string]bool{}

	for _, r := range roleTable() {
		for _, p := range r.Permissions {
			out[p] = true
		}
	}

	return out
}

func buildServices() map[string]bool {
	out := map[string]bool{}

	for _, s := range strings.Fields(serviceNames) {
		out[s] = true
	}

	return out
}
