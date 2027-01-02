package gcproles

import (
	_ "embed"
	"slices"
	"strings"
)

// permissionData lists every permission Google documents, one line per
// resource, support level and set of basic roles; its header names the columns.
//
//go:embed permissions.txt
var permissionData string

// roleData lists every predefined role Google documents with its permissions,
// one line per role; its header names the columns.
//
//go:embed roles.txt
var roleData string

const (
	fieldSep   = "\t"
	listSep    = ","
	grantSep   = ":"
	commentTag = "#"
	allVerbs   = "*"
	noRoles    = "-"

	permissionFields = 4 // resource, support, basic roles, verbs
	roleFields       = 5 // name, stage, title, description, grants

	descFullAccess = "Full access to most Google Cloud resources."
	descEditAccess = "Edit access to most Google Cloud resources."
	descReadAccess = "Read access to most Google Cloud resources."
)

// permissionTable is the parsed permissions.txt.
type permissionTable struct {
	// byName holds every permission.
	byName map[string]Permission
	// byResource lists the permission names of a resource ("storage.objects").
	byResource map[string][]string
	// byBasicRole lists the permission names of a basic role ("viewer").
	byBasicRole map[string][]string
}

// basicRoles are the basic roles. Google documents their permissions per
// permission rather than per role, so permissions.txt holds them.
func basicRoles() []Role {
	return []Role{
		{Name: "roles/admin", Title: "Admin", Description: descFullAccess},
		{Name: "roles/writer", Title: "Writer", Description: descEditAccess},
		{Name: "roles/reader", Title: "Reader", Description: descReadAccess},
		{Name: "roles/owner", Title: "Owner", Description: descFullAccess},
		{Name: "roles/editor", Title: "Editor", Description: descEditAccess},
		{Name: "roles/viewer", Title: "Viewer", Description: descReadAccess},
	}
}

// records splits embedded data into its lines of n fields, without comments.
func records(data string, n int) [][]string {
	var out [][]string

	for line := range strings.Lines(data) {
		if !strings.HasPrefix(line, commentTag) {
			out = append(out, strings.SplitN(strings.TrimSuffix(line, "\n"), fieldSep, n))
		}
	}

	return out
}

func buildPermissions() permissionTable {
	t := permissionTable{
		byName:      map[string]Permission{},
		byResource:  map[string][]string{},
		byBasicRole: map[string][]string{},
	}

	for _, rec := range records(permissionData, permissionFields) {
		resource, support, basic, verbs := rec[0], rec[1], rec[2], rec[3]

		for _, verb := range strings.Fields(verbs) {
			name := resource + "." + verb
			t.byName[name] = Permission{Name: name, Title: name, Stage: StageGA, Support: support}
			t.byResource[resource] = append(t.byResource[resource], name)

			if basic == noRoles {
				continue
			}

			for _, r := range strings.Split(basic, listSep) {
				t.byBasicRole[r] = append(t.byBasicRole[r], name)
			}
		}
	}

	return t
}

func buildRoles() map[string]Role {
	perms := permissions()
	out := map[string]Role{}

	for _, r := range basicRoles() {
		r.Stage = StageGA
		r.Permissions = slices.Sorted(slices.Values(perms.byBasicRole[strings.TrimPrefix(r.Name, Prefix)]))
		out[r.Name] = r
	}

	for _, rec := range records(roleData, roleFields) {
		name, stage, title, description, grants := rec[0], rec[1], rec[2], rec[3], rec[4]
		out[name] = Role{Name: name, Title: title, Description: description, Stage: stage, Permissions: expand(grants, &perms)}
	}

	return out
}

// expand turns the grants column of roles.txt ("storage.objects:get,list
// storage.folders:*") into sorted permission names.
func expand(grants string, perms *permissionTable) []string {
	out := []string{}

	for _, g := range strings.Fields(grants) {
		resource, verbs, _ := strings.Cut(g, grantSep)
		if verbs == allVerbs {
			out = append(out, perms.byResource[resource]...)
			continue
		}

		for _, verb := range strings.Split(verbs, listSep) {
			// The table's copy of the name is shared by every role.
			out = append(out, perms.byName[resource+"."+verb].Name)
		}
	}

	slices.Sort(out)

	return out
}
