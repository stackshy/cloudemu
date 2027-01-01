package vpc

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"reflect"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/networking/driver"
)

var _ driver.GCPNetResourceStore = (*Mock)(nil)

// Collection names of the GCP-only networking resources.
const (
	ColFirewallPolicies = driver.GCPColFirewallPolicies
	ColVPNGateways      = driver.GCPColVPNGateways
	ColVPNTunnels       = driver.GCPColVPNTunnels
	ColExternalGateways = driver.GCPColExternalGateways
	ColInterconnects    = driver.GCPColInterconnects
	ColAttachments      = driver.GCPColAttachments
	ColPacketMirrorings = driver.GCPColPacketMirrorings
	ColDelegated        = driver.GCPColDelegated
	ColAdvertised       = driver.GCPColAdvertised
	ColRouters          = driver.GCPColRouters
	ColRoutes           = driver.GCPColRoutes
)

const (
	// fieldDelegatedChildren lists an advertised prefix's delegated prefixes.
	fieldDelegatedChildren = "publicDelegatedPrefixs"
	fieldName              = "name"
	fieldID                = "id"
	fieldKind              = "kind"
	fieldNetwork           = "network"
	fieldRegion            = "region"
	fieldDescription       = "description"
	fieldFingerprint       = "fingerprint"
	fieldStatus            = "status"
	fieldState             = "state"
	fieldCreated           = "creationTimestamp"
)

// netSpec is what differs between collections.
type netSpec struct {
	kind string
	// regional collections reject the global scope and the other way round;
	// both may be true.
	global, regional bool
	labels           bool
	fingerprint      bool
	// patchable lists the fields a patch may change.
	patchable []string
	// prepare validates a new resource and fills its defaults and outputs.
	prepare func(m *Mock, key driver.GCPNetKey, obj map[string]any) error
}

func netSpecFor(collection string) (netSpec, bool) {
	switch collection {
	case ColFirewallPolicies:
		return firewallPolicySpec(), true
	case ColVPNGateways, ColVPNTunnels, ColExternalGateways:
		return vpnSpec(collection), true
	case ColInterconnects, ColAttachments:
		return interconnectSpec(collection), true
	case ColPacketMirrorings:
		return mirroringSpec(), true
	case ColDelegated, ColAdvertised:
		return prefixSpec(collection), true
	}

	return netSpec{}, false
}

func netStoreKey(k driver.GCPNetKey) string {
	return k.Collection + "|" + k.Project + "|" + k.Scope + "|" + k.Name
}

// netPath is the relative path other resources use to refer to k.
func netPath(k driver.GCPNetKey) string {
	switch k.Scope {
	case driver.GCPScopeOrganization:
		return "locations/global/" + k.Collection + "/" + k.Name
	case driver.GCPScopeGlobal:
		return "projects/" + k.Project + "/global/" + k.Collection + "/" + k.Name
	default:
		return "projects/" + k.Project + "/regions/" + k.Scope + "/" + k.Collection + "/" + k.Name
	}
}

func netNotFound(k driver.GCPNetKey) error {
	return cerrors.Newf(cerrors.NotFound, "The resource '%s' was not found", netPath(k))
}

func decodeObject(body json.RawMessage) (map[string]any, error) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "request body is not a JSON object")
	}

	return obj, nil
}

func encodeRecord(key driver.GCPNetKey, id string, obj map[string]any) (*driver.GCPNetResource, error) {
	body, err := json.Marshal(obj)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "encode %s: %v", netPath(key), err)
	}

	return &driver.GCPNetResource{GCPNetKey: key, ID: id, Body: body}, nil
}

func cloneRecord(r *driver.GCPNetResource) *driver.GCPNetResource {
	out := *r
	out.Body = append(json.RawMessage(nil), r.Body...)

	return &out
}

// numericResourceID derives a stable non-negative id from a generated one.
func numericResourceID() string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(idgen.GenerateID("gcp-net-")))

	return strconv.FormatUint(h.Sum64()>>1, 10)
}

// outputFields are assigned by the server and ignored on a request.
func outputFields() []string {
	return []string{
		fieldID, fieldKind, "selfLink", "selfLinkWithId", fieldCreated, fieldRegion,
		fieldStatus, fieldState, "operationalStatus", "detailedStatus", "labelFingerprint",
	}
}

// computedFields are filled by the provider or derived on read. A client that
// sends a resource back as it read it repeats them, so a patch ignores them.
func computedFields() []string {
	return []string{
		ColAttachments, fieldDelegatedChildren, "provisionedLinkCount", "googleReferenceId",
		"cloudRouterIpAddress", "customerRouterIpAddress", "privateInterconnectInfo", "sharedSecretHash",
		"pairingKey",
	}
}

// CreateGCPNetResource validates and stores a new resource.
//
//cloudemu:operation compute
func (m *Mock) CreateGCPNetResource(_ context.Context, key driver.GCPNetKey, body json.RawMessage,
) (*driver.GCPNetResource, error) {
	spec, ok := netSpecFor(key.Collection)
	if !ok {
		return nil, cerrors.Newf(cerrors.Unimplemented, "collection %q is not supported", key.Collection)
	}

	obj, err := decodeObject(body)
	if err != nil {
		return nil, err
	}

	for _, f := range outputFields() {
		delete(obj, f)
	}

	m.netMu.Lock()
	defer m.netMu.Unlock()

	id := numericResourceID()

	if scopeErr := checkScope(spec, key); scopeErr != nil {
		return nil, scopeErr
	}

	if key.Scope == driver.GCPScopeOrganization {
		key.Name = id
	} else if !validRFC1035(key.Name) {
		return nil, invalidField("resource.name", key.Name, "Must be a match of regex '"+nameRegex+"'")
	}

	if m.netResources.Has(netStoreKey(key)) {
		return nil, cerrors.Newf(cerrors.AlreadyExists, "The resource '%s' already exists", netPath(key))
	}

	stampNewResource(key, spec, id, m.nowStamp(), obj)

	if invalid := spec.prepare(m, key, obj); invalid != nil {
		return nil, invalid
	}

	rec, err := encodeRecord(key, id, obj)
	if err != nil {
		return nil, err
	}

	m.netResources.Set(netStoreKey(key), rec)

	return cloneRecord(rec), nil
}

func checkScope(spec netSpec, key driver.GCPNetKey) error {
	switch key.Scope {
	case driver.GCPScopeOrganization:
		if key.Collection == ColFirewallPolicies {
			return nil
		}
	case driver.GCPScopeGlobal:
		if spec.global {
			return nil
		}
	default:
		if spec.regional {
			return nil
		}
	}

	return cerrors.Newf(cerrors.InvalidArgument, "%s is not available in scope %q", key.Collection, key.Scope)
}

func stampNewResource(key driver.GCPNetKey, spec netSpec, id, created string, obj map[string]any) {
	obj[fieldKind] = spec.kind
	obj[fieldID] = id
	obj[fieldName] = key.Name
	obj[fieldCreated] = created

	if key.Scope != driver.GCPScopeGlobal && key.Scope != driver.GCPScopeOrganization {
		obj[fieldRegion] = "projects/" + key.Project + "/regions/" + key.Scope
	}

	if spec.labels {
		obj["labelFingerprint"] = addressLabelFingerprint(labelsOf(obj))
	}
}

// PutGCPNetResource stores body under key. The body keeps the
// creationTimestamp of the resource it replaces; a new resource gets the
// provider clock's time, whatever the caller sent.
//
//cloudemu:operation compute
func (m *Mock) PutGCPNetResource(_ context.Context, key driver.GCPNetKey, body json.RawMessage) error {
	obj, err := decodeObject(body)
	if err != nil {
		return err
	}

	m.netMu.Lock()
	defer m.netMu.Unlock()

	var prior map[string]any

	if r, ok := m.netResources.Get(netStoreKey(key)); ok {
		prior, _ = decodeObject(r.Body)
	}

	switch key.Collection {
	case driver.GCPColRouters:
		if refused := checkRouterPut(key, prior, obj); refused != nil {
			return refused
		}

		if missing := m.checkStoredRouterNetwork(key, prior, obj); missing != nil {
			return missing
		}

		fillNATTimeouts(obj)
	case driver.GCPColRoutes:
		if refused := prepareRoute(key, obj); refused != nil {
			return refused
		}
	}

	obj[fieldCreated] = m.nowStamp()

	if p := prior; p != nil {
		if ts, isStr := p[fieldCreated].(string); isStr && ts != "" {
			obj[fieldCreated] = ts
		}
	}

	rec, err := encodeRecord(key, "", obj)
	if err != nil {
		return err
	}

	m.netResources.Set(netStoreKey(key), rec)

	return nil
}

// GetGCPNetResource returns one resource with its derived fields.
func (m *Mock) GetGCPNetResource(_ context.Context, key driver.GCPNetKey) (*driver.GCPNetResource, error) {
	rec, ok := m.netResources.Get(netStoreKey(key))
	if !ok {
		return nil, netNotFound(key)
	}

	return m.decorate(rec), nil
}

// ListGCPNetResources returns a collection ordered by scope then name.
func (m *Mock) ListGCPNetResources(_ context.Context, collection, project, scope string,
) ([]driver.GCPNetResource, error) {
	matched := m.netResources.Filter(func(_ string, r *driver.GCPNetResource) bool {
		return r.Collection == collection && (project == "" || r.Project == project) &&
			(scope == "" || r.Scope == scope)
	})

	out := make([]driver.GCPNetResource, 0, len(matched))
	for _, r := range matched {
		out = append(out, *m.decorate(r))
	}

	sort.Slice(out, func(i, j int) bool {
		return netStoreKey(out[i].GCPNetKey) < netStoreKey(out[j].GCPNetKey)
	})

	return out, nil
}

// decorate returns a copy of rec with the fields computed from other
// resources.
func (m *Mock) decorate(rec *driver.GCPNetResource) *driver.GCPNetResource {
	var field, from, ref string

	switch rec.Collection {
	case ColInterconnects:
		field, from, ref = ColAttachments, ColAttachments, "interconnect"
	case ColAdvertised:
		field, from, ref = fieldDelegatedChildren, ColDelegated, "parentPrefix"
	default:
		return cloneRecord(rec)
	}

	obj, err := decodeObject(rec.Body)
	if err != nil {
		return cloneRecord(rec)
	}

	delete(obj, field)

	if list := m.childrenOf(from, ref, netPath(rec.GCPNetKey)); len(list) > 0 {
		obj[field] = childList(rec.Collection, list)
	}

	out, err := encodeRecord(rec.GCPNetKey, rec.ID, obj)
	if err != nil {
		return cloneRecord(rec)
	}

	return out
}

// childrenOf returns the resources of collection whose ref field is path.
func (m *Mock) childrenOf(collection, ref, path string) []*driver.GCPNetResource {
	var out []*driver.GCPNetResource

	for _, r := range m.netResources.All() {
		if r.Collection != collection {
			continue
		}

		if obj, err := decodeObject(r.Body); err == nil && str(obj, ref) == path {
			out = append(out, r)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

func childList(parent string, children []*driver.GCPNetResource) []any {
	out := make([]any, 0, len(children))

	for _, c := range children {
		if parent == ColInterconnects {
			out = append(out, netPath(c.GCPNetKey))
			continue
		}

		obj, err := decodeObject(c.Body)
		if err != nil {
			continue
		}

		out = append(out, map[string]any{
			fieldName: c.Name, "ipRange": obj["ipCidrRange"], fieldStatus: obj[fieldStatus],
			"project": c.Project, fieldRegion: c.Scope,
		})
	}

	return out
}

// PatchGCPNetResource merges patch into a resource.
//
//cloudemu:operation compute
func (m *Mock) PatchGCPNetResource(_ context.Context, key driver.GCPNetKey, patch json.RawMessage,
) (*driver.GCPNetResource, error) {
	spec, ok := netSpecFor(key.Collection)
	if !ok {
		return nil, cerrors.Newf(cerrors.Unimplemented, "collection %q is not supported", key.Collection)
	}

	in, err := decodeObject(patch)
	if err != nil {
		return nil, err
	}

	// A client may send back the whole resource it read, with self links.
	relativizeRefs(in)

	return m.mutate(key, func(obj map[string]any) error {
		if err := checkFingerprint(spec, obj, in); err != nil {
			return err
		}

		if err := mergePatch(spec, obj, in); err != nil {
			return err
		}

		return m.checkPatched(key, obj, in)
	})
}

// mutate applies fn to a copy of the resource and stores the result, bumping
// its fingerprint when it has one.
func (m *Mock) mutate(key driver.GCPNetKey, fn func(obj map[string]any) error) (*driver.GCPNetResource, error) {
	m.netMu.Lock()
	defer m.netMu.Unlock()

	rec, ok := m.netResources.Get(netStoreKey(key))
	if !ok {
		return nil, netNotFound(key)
	}

	obj, err := decodeObject(rec.Body)
	if err != nil {
		return nil, err
	}

	if rejected := fn(obj); rejected != nil {
		return nil, rejected
	}

	if spec, ok := netSpecFor(key.Collection); ok && spec.fingerprint {
		obj[fieldFingerprint] = contentFingerprint(obj)
	}

	next, err := encodeRecord(key, rec.ID, obj)
	if err != nil {
		return nil, err
	}

	m.netResources.Set(netStoreKey(key), next)

	return m.decorate(next), nil
}

func checkFingerprint(spec netSpec, obj, patch map[string]any) error {
	got := str(patch, fieldFingerprint)
	if !spec.fingerprint || got == "" || driver.GCPSameFingerprint(got, str(obj, fieldFingerprint)) {
		return nil
	}

	return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet,
		"Supplied fingerprint does not match current fingerprint.")
}

// relativizeRefs rewrites every compute self link below v to its relative
// "projects/..." path, the form references are stored in.
func relativizeRefs(v any) any {
	const marker = "/compute/v1/projects/"

	switch t := v.(type) {
	case string:
		if i := strings.Index(t, marker); i >= 0 && strings.HasPrefix(t, "http") {
			return t[i+len("/compute/v1/"):]
		}
	case map[string]any:
		for k, c := range t {
			t[k] = relativizeRefs(c)
		}
	case []any:
		for i, c := range t {
			t[i] = relativizeRefs(c)
		}
	}

	return v
}

// mergePatch copies the patchable fields of patch onto obj. A field that may
// not change is accepted only when the patch repeats its value.
func mergePatch(spec netSpec, obj, patch map[string]any) error {
	allowed := make(map[string]bool, len(spec.patchable))
	for _, f := range spec.patchable {
		allowed[f] = true
	}

	ignored := map[string]bool{fieldFingerprint: true, fieldName: true}
	for _, f := range append(outputFields(), computedFields()...) {
		ignored[f] = true
	}

	for field, val := range patch {
		switch {
		case allowed[field] && val == nil:
			delete(obj, field)
		case allowed[field]:
			obj[field] = val
		case !ignored[field] && !reflect.DeepEqual(obj[field], val):
			return invalidField("resource."+field, "", "This field cannot be changed.")
		}
	}

	return nil
}

// contentFingerprint is a pure function of the resource's content.
func contentFingerprint(obj map[string]any) string {
	cp := make(map[string]any, len(obj))
	for k, v := range obj {
		cp[k] = v
	}

	delete(cp, fieldFingerprint)

	b, err := json.Marshal(cp)
	if err != nil {
		return ""
	}

	return addressLabelFingerprint(map[string]string{"content": string(b)})
}

// DeleteGCPNetResource removes a resource nothing else refers to.
//
//cloudemu:operation compute
func (m *Mock) DeleteGCPNetResource(_ context.Context, key driver.GCPNetKey) error {
	m.netMu.Lock()
	defer m.netMu.Unlock()

	rec, ok := m.netResources.Get(netStoreKey(key))
	if !ok {
		return netNotFound(key)
	}

	if user := m.netUser(netPath(key), netStoreKey(key)); user != "" {
		return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
			"The resource '%s' is already being used by '%s'", netPath(key), user)
	}

	if key.Collection == ColFirewallPolicies {
		if obj, err := decodeObject(rec.Body); err == nil && len(list(obj, fieldAssociations)) > 0 {
			return cerrors.NewReasonf(cerrors.FailedPrecondition, driver.GCPReasonResourceInUse,
				"The resource '%s' is already being used: remove its associations first", netPath(key))
		}
	}

	m.netResources.Delete(netStoreKey(key))

	return nil
}

// netUser returns the path of a resource referring to path, or "". Routers and
// routes are skipped: a router interface or a route left pointing at a deleted
// tunnel does not block the delete.
func (m *Mock) netUser(path, self string) string {
	var users []string

	for key, r := range m.netResources.All() {
		if key == self || r.Collection == ColRouters || r.Collection == ColRoutes {
			continue
		}

		if obj, err := decodeObject(r.Body); err == nil && refers(obj, path) {
			users = append(users, netPath(r.GCPNetKey))
		}
	}

	if len(users) == 0 {
		return ""
	}

	sort.Strings(users)

	return users[0]
}

// GCPNetworkUser returns a resource that refers to the network at networkPath.
func (m *Mock) GCPNetworkUser(_ context.Context, networkPath string) string {
	project := segmentAfter(networkPath, "projects")
	name := lastSegment(networkPath)

	if name == "" {
		return "" // the GCP API did not name the network
	}

	if v, ok := m.findNetwork(project, name); ok {
		if user := m.peeringUser(v.ID); user != "" {
			return user
		}
	}

	if user := m.routeUser(project, name); user != "" {
		return user
	}

	m.netMu.Lock()
	user := m.netUser(networkPath, "")
	m.netMu.Unlock()

	if user != "" {
		return user
	}

	return m.peeringRangeUser(project, name)
}

// refers reports whether any string below v is path.
func refers(v any, path string) bool {
	switch t := v.(type) {
	case string:
		return t == path
	case map[string]any:
		for _, c := range t {
			if refers(c, path) {
				return true
			}
		}
	case []any:
		for _, c := range t {
			if refers(c, path) {
				return true
			}
		}
	}

	return false
}

// SetGCPNetResourceLabels replaces a resource's labels.
//
//cloudemu:operation compute
func (m *Mock) SetGCPNetResourceLabels(_ context.Context, key driver.GCPNetKey,
	labels map[string]string, fingerprint string,
) error {
	if spec, ok := netSpecFor(key.Collection); !ok || !spec.labels {
		return cerrors.Newf(cerrors.NotFound, "%s does not support labels", key.Collection)
	}

	_, err := m.mutate(key, func(obj map[string]any) error {
		if fingerprint == "" || !driver.GCPSameFingerprint(fingerprint, addressLabelFingerprint(labelsOf(obj))) {
			return cerrors.NewReason(cerrors.FailedPrecondition, driver.GCPReasonConditionNotMet,
				"Labels fingerprint either invalid or resource labels have changed")
		}

		if len(labels) == 0 {
			delete(obj, fieldLabels)
		} else {
			obj[fieldLabels] = labels
		}

		obj[fieldLabelFingerprint] = addressLabelFingerprint(labels)

		return nil
	})

	return err
}
