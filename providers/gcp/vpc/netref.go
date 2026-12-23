package vpc

import (
	"fmt"
	"net"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

// NetworkNameTag is the internal tag holding a network's compute name.
const NetworkNameTag = driver.GCPNetworkNameTag

const nameRegex = "(?:[a-z](?:[-a-z0-9]{0,61}[a-z0-9])?)"

const (
	maxNameLen   = 63
	pathProjects = "projects"
)

// validRFC1035 reports whether name is a valid compute resource name.
func validRFC1035(name string) bool {
	if name == "" || len(name) > maxNameLen || name[len(name)-1] == '-' {
		return false
	}

	for i := 0; i < len(name); i++ {
		c := name[i]
		if !nameByte(c, i == 0) {
			return false
		}
	}

	return true
}

// nameByte reports whether c may appear in a compute name: a lowercase letter
// anywhere, a digit or dash after the first character.
func nameByte(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' {
		return true
	}

	return !first && (c == '-' || (c >= '0' && c <= '9'))
}

func (m *Mock) nowStamp() string { return m.opts.Clock.Now().UTC().Format(time.RFC3339) }

func invalidField(field, value, detail string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Invalid value for field '%s': '%s'. %s", field, value, detail)
}

func requiredField(field string) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Required field '%s' not specified", field)
}

func str(obj map[string]any, field string) string {
	s, _ := obj[field].(string)
	return s
}

func list(obj map[string]any, field string) []any {
	l, _ := obj[field].([]any)
	return l
}

func object(obj map[string]any, field string) map[string]any {
	o, _ := obj[field].(map[string]any)
	return o
}

// num reads a JSON number.
func num(obj map[string]any, field string) (float64, bool) {
	n, ok := obj[field].(float64)
	return n, ok
}

func setDefault(obj map[string]any, field string, val any) {
	if v, ok := obj[field]; !ok || v == nil || v == "" {
		obj[field] = val
	}
}

// checkEnum rejects a set field outside allowed.
func checkEnum(obj map[string]any, field string, allowed ...string) error {
	v := str(obj, field)
	if v == "" {
		return nil
	}

	for _, a := range allowed {
		if v == a {
			return nil
		}
	}

	return invalidField("resource."+field, v, "Not a valid value for this field.")
}

// checkBool rejects a set field that is not a JSON boolean.
func checkBool(obj map[string]any, field string) error {
	if v, set := obj[field]; set && v != nil {
		if _, ok := v.(bool); !ok {
			return invalidField("resource."+field, fmt.Sprint(v), "Must be a boolean.")
		}
	}

	return nil
}

// checkNumber rejects a set field that is not a JSON number.
func checkNumber(obj map[string]any, field string) error {
	if v, set := obj[field]; set && v != nil {
		if _, ok := v.(float64); !ok {
			return invalidField("resource."+field, fmt.Sprint(v), "Must be a number.")
		}
	}

	return nil
}

// relativeRef turns a self link or partial reference into the relative
// "projects/{p}/..." path. A bare name is placed under scopePath and
// collection of project.
func relativeRef(ref, project, scopePath, collection string) string {
	if i := strings.Index(ref, "projects/"); i >= 0 {
		return ref[i:]
	}

	switch {
	case ref == "":
		return ""
	case strings.HasPrefix(ref, "global/"), strings.HasPrefix(ref, "regions/"), strings.HasPrefix(ref, "zones/"):
		return "projects/" + project + "/" + ref
	default:
		return "projects/" + project + "/" + scopePath + "/" + collection + "/" + ref
	}
}

// parseRef splits a relative resource path into the key it names.
func parseRef(path string) (driver.GCPNetKey, bool) {
	p := strings.Split(path, "/")

	const globalLen, regionalLen = 5, 6

	switch {
	case len(p) == globalLen && p[0] == pathProjects && p[2] == "global":
		return driver.GCPNetKey{Project: p[1], Scope: driver.GCPScopeGlobal, Collection: p[3], Name: p[4]}, true
	case len(p) == regionalLen && p[0] == pathProjects && p[2] == "regions":
		return driver.GCPNetKey{Project: p[1], Scope: p[3], Collection: p[4], Name: p[5]}, true
	}

	return driver.GCPNetKey{}, false
}

// networkRef resolves a network reference of a resource in project, returning
// the network's relative path, or NotFound.
func (m *Mock) networkRef(ref, project string) (string, error) {
	if ref == "" {
		return "", requiredField("resource.network")
	}

	path := relativeRef(ref, project, driver.GCPScopeGlobal, "networks")

	key, ok := parseRef(path)
	if ok && key.Collection == "networks" && m.hasNetwork(key.Project, key.Name) {
		return path, nil
	}

	return "", cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

func (m *Mock) hasNetwork(project, name string) bool {
	for _, v := range m.vpcs.All() {
		owner := v.Tags[ProjectTag]
		if owner == "" {
			owner = m.opts.ProjectID
		}

		if owner == project && v.Tags[NetworkNameTag] == name {
			return true
		}
	}

	return false
}

// subnetRef resolves a subnetwork reference in region, which must belong to
// the network at networkPath.
func (m *Mock) subnetRef(ref, project, region, networkPath string) (string, error) {
	path := relativeRef(ref, project, "regions/"+region, "subnetworks")
	key, ok := parseRef(path)

	if ok && key.Collection == "subnetworks" && key.Scope == region {
		for _, s := range m.subnets.All() {
			if s.AvailabilityZone == region && s.Tags[subnetNameTag] == key.Name &&
				s.Tags[ProjectTag] == key.Project && m.networkPathOf(s.VPCID) == networkPath {
				return path, nil
			}
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

// subnetNameTag mirrors the tag the wire layer stamps on a subnetwork.
const subnetNameTag = "cloudemu:gcpSubnetName"

// networkPathOf returns the relative path of the network with driver id.
func (m *Mock) networkPathOf(id string) string {
	v, ok := m.vpcs.Get(id)
	if !ok {
		return ""
	}

	owner := v.Tags[ProjectTag]
	if owner == "" {
		owner = m.opts.ProjectID
	}

	return "projects/" + owner + "/global/networks/" + v.Tags[NetworkNameTag]
}

// existing resolves a reference to a stored resource of collection, returning
// its relative path and decoded body, or NotFound.
func (m *Mock) existing(ref string, want driver.GCPNetKey) (path string, obj map[string]any, err error) {
	scopePath := want.Scope
	if want.Scope != driver.GCPScopeGlobal {
		scopePath = "regions/" + want.Scope
	}

	path = relativeRef(ref, want.Project, scopePath, want.Collection)

	key, ok := parseRef(path)
	if ok && key.Collection == want.Collection {
		if rec, found := m.netResources.Get(netStoreKey(key)); found {
			obj, err = decodeObject(rec.Body)
			return path, obj, err
		}
	}

	return "", nil, cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", path)
}

// hashedIP derives a stable public-looking address from a resource identity.
func hashedIP(seed string) string {
	h := hash32(seed)

	const firstOctet, mod = 34, 254

	return net.IPv4(byte(firstOctet+h&1), byte(h%mod+1), byte((h>>8)%mod+1), byte((h>>16)%mod+1)).String()
}
