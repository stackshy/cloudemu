package monitoring

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

var _ driver.GCPMonitoring = (*Mock)(nil)

const (
	fieldName        = "name"
	fieldDisplayName = "displayName"
	fieldUserLabels  = "userLabels"
	fieldEnabled     = "enabled"
	fieldType        = "type"
	fieldLabels      = "labels"
	fieldFilter      = "filter"
	fieldChannels    = "notificationChannels"
	fieldMetricKind  = "metricKind"
	fieldValueType   = "valueType"
	fieldDescription = "description"

	fieldCreationRecord = "creationRecord"
	projectsPrefix      = "projects/"
	// kindChannelMeta holds the notification-channel fields the portable
	// channel model has no room for, keyed by channel resource name.
	kindChannelMeta = "channelMeta"

	maxUserLabels = 64
)

// resource is one stored GCP Cloud Monitoring document.
type resource struct {
	Kind   string         `json:"kind"`
	Parent string         `json:"parent"`
	Seq    uint64         `json:"seq"`
	Doc    map[string]any `json:"doc"`
}

// GCPCreate validates doc, assigns its name and stores it.
func (m *Mock) GCPCreate(ctx context.Context, kind, parent, id string, doc map[string]any) (map[string]any, error) {
	out, fires, err := m.createUnderLock(kind, parent, id, cloneDoc(doc))

	// A new policy may fire at once. Deliver after gcpMu is released.
	m.deliver(ctx, fires)

	return out, err
}

func (m *Mock) createUnderLock(kind, parent, id string, doc map[string]any) (map[string]any, []*incidentFire, error) {
	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	var (
		out   map[string]any
		fires []*incidentFire
		err   error
	)

	switch kind {
	case driver.GCPNotificationChannels:
		out, err = m.createChannelLocked(parent, doc)
	case driver.GCPMetricDescriptors:
		out, err = m.createDescriptorLocked(parent, doc)
	default:
		out, fires, err = m.createResourceLocked(kind, parent, id, doc)
	}

	return out, fires, err
}

func (m *Mock) createResourceLocked(kind, parent, id string, doc map[string]any) (map[string]any, []*incidentFire, error) {
	if kind == driver.GCPServiceObjectives && !m.resources.Has(parent) {
		return nil, nil, notFound("Service", parent)
	}

	if err := m.prepareLocked(kind, parent, doc); err != nil {
		return nil, nil, err
	}

	if kind == driver.GCPSnoozes {
		if err := m.checkSnoozeStart(doc); err != nil {
			return nil, nil, err
		}
	}

	newID, seq := nextID()
	if id == "" {
		id = assignedID(kind, newID, doc)
	}

	name := parent + "/" + kind + "/" + id
	if m.resources.Has(name) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "Resource %s already exists.", name)
	}

	doc[fieldName] = name
	m.stampLocked(kind, parent, doc)

	m.resources.Set(name, &resource{Kind: kind, Parent: parent, Seq: seq, Doc: doc})

	if kind != driver.GCPAlertPolicies {
		return cloneDoc(doc), nil, nil
	}

	fires, err := m.putAlarm(readPolicy(doc).alarmConfig(doc), name)

	return cloneDoc(doc), fires, err
}

// assignedID is the server-chosen id. Uptime check ids lead with the display
// name.
func assignedID(kind, newID string, doc map[string]any) string {
	if kind != driver.GCPUptimeCheckConfigs {
		return newID
	}

	return slug(str(doc, fieldDisplayName)) + "-" + newID[:min(len(newID), uptimeSuffixLen)]
}

// GCPGet returns the named resource.
func (m *Mock) GCPGet(_ context.Context, kind, name string) (map[string]any, error) {
	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	switch kind {
	case driver.GCPMonitoredResourceDescriptors, driver.GCPChannelDescriptors:
		return getCatalog(kind, name)
	case driver.GCPNotificationChannels:
		return m.getChannelLocked(name)
	case driver.GCPMetricDescriptors:
		return m.getDescriptorLocked(name)
	}

	r, ok := m.lookupLocked(kind, name)
	if !ok {
		return nil, notFound(kindTitle(kind), name)
	}

	return cloneDoc(r.Doc), nil
}

// GCPList returns the resources of kind under parent in creation order.
func (m *Mock) GCPList(_ context.Context, kind, parent, filter string) ([]map[string]any, error) {
	expr, err := parseFilter(filter)
	if err != nil {
		return nil, err
	}

	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	var docs []map[string]any

	switch kind {
	case driver.GCPMonitoredResourceDescriptors, driver.GCPChannelDescriptors:
		return catalog(kind, parent), nil
	case driver.GCPNotificationChannels:
		docs = m.listChannelsLocked(parent)
	case driver.GCPMetricDescriptors:
		return m.listDescriptorsLocked(parent, expr)
	case driver.GCPGroups:
		if docs, expr, err = m.listGroupsLocked(parent, expr); err != nil {
			return nil, err
		}
	default:
		docs = m.listLocked(kind, parent)
	}

	out := make([]map[string]any, 0, len(docs))

	for _, d := range docs {
		ok, err := matchDoc(d, expr)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, d)
		}
	}

	return out, nil
}

// GCPListOrder returns the order of creation of the resources under parent.
func (m *Mock) GCPListOrder(_ context.Context, kind, parent string) (map[string]uint64, error) {
	out := map[string]uint64{}

	switch kind {
	case driver.GCPMonitoredResourceDescriptors, driver.GCPChannelDescriptors,
		driver.GCPNotificationChannels, driver.GCPMetricDescriptors:
		return out, nil
	}

	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	for name, r := range m.resources.All() {
		if r.Kind == kind && r.Parent == parent {
			out[name] = r.Seq
		}
	}

	return out, nil
}

// GCPUpdate applies doc to the named resource under the update mask.
func (m *Mock) GCPUpdate(
	ctx context.Context, kind, name string, doc map[string]any, mask []string,
) (map[string]any, error) {
	doc = cloneDoc(doc)

	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	if kind == driver.GCPNotificationChannels {
		return m.updateChannelLocked(ctx, name, doc, mask)
	}

	r, ok := m.lookupLocked(kind, name)
	if !ok {
		return nil, notFound(kindTitle(kind), name)
	}

	next := applyMask(r.Doc, doc, mask)
	next[fieldName] = name

	for _, k := range []string{fieldCreationRecord, "mutationRecord"} {
		if v, ok := r.Doc[k]; ok {
			next[k] = v
		}
	}

	if err := m.prepareUpdateLocked(r, name, next, mask); err != nil {
		return nil, err
	}

	if kind == driver.GCPAlertPolicies {
		nameConditions(next)
		next["mutationRecord"] = m.record(r.Parent)
	}

	updated := &resource{Kind: kind, Parent: r.Parent, Seq: r.Seq, Doc: next}

	if kind == driver.GCPAlertPolicies {
		m.setPolicy(name, updated)
	} else {
		m.resources.Set(name, updated)
	}

	return cloneDoc(next), nil
}

// prepareUpdateLocked validates next as the replacement of r under mask.
func (m *Mock) prepareUpdateLocked(r *resource, name string, next map[string]any, mask []string) error {
	if r.Kind == driver.GCPSnoozes {
		if err := m.checkSnoozeUpdate(name, r.Doc, next, mask); err != nil {
			return err
		}
	}

	if r.Kind == driver.GCPAlertPolicies {
		if err := checkUserLabels(next); err != nil {
			return err
		}

		// cloneDoc gives the stored numbers the type those of next have.
		return m.prepareAlertPolicyLocked(r.Parent, next, cloneDoc(r.Doc))
	}

	return m.prepareLocked(r.Kind, r.Parent, next)
}

// GCPDelete removes the named resource.
func (m *Mock) GCPDelete(ctx context.Context, kind, name string, force bool) error {
	m.gcpMu.Lock()
	defer m.gcpMu.Unlock()

	switch kind {
	case driver.GCPNotificationChannels:
		return m.deleteChannelLocked(ctx, name, force)
	case driver.GCPMetricDescriptors:
		return m.deleteDescriptorLocked(name)
	}

	if _, ok := m.lookupLocked(kind, name); !ok {
		return notFound(kindTitle(kind), name)
	}

	if err := m.cascadeLocked(ctx, kind, name, force); err != nil {
		return err
	}

	m.resources.Delete(name)

	return nil
}

// cascadeLocked removes or checks what depends on a resource being deleted.
func (m *Mock) cascadeLocked(ctx context.Context, kind, name string, force bool) error {
	switch kind {
	case driver.GCPGroups:
		return m.deleteChildGroupsLocked(name, force)
	case driver.GCPServices:
		for n, r := range m.resources.All() {
			if r.Parent == name {
				m.resources.Delete(n)
			}
		}
	case driver.GCPAlertPolicies:
		if err := m.DeleteAlarm(ctx, lastSegment(name)); err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	return nil
}

// prepareLocked validates a resource document and fills server defaults.
func (m *Mock) prepareLocked(kind, parent string, doc map[string]any) error {
	if err := checkUserLabels(doc); err != nil {
		return err
	}

	switch kind {
	case driver.GCPAlertPolicies:
		return m.prepareAlertPolicyLocked(parent, doc, nil)
	case driver.GCPUptimeCheckConfigs:
		return prepareUptimeCheck(doc)
	case driver.GCPGroups:
		return m.prepareGroupLocked(parent, doc)
	case driver.GCPServices:
		return prepareService(doc)
	case driver.GCPServiceObjectives:
		return prepareObjective(doc)
	case driver.GCPSnoozes:
		return m.prepareSnoozeLocked(doc)
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "unknown resource collection %q", kind)
	}
}

// stampLocked adds the server-assigned fields a new resource carries.
func (m *Mock) stampLocked(kind, parent string, doc map[string]any) {
	if kind == driver.GCPAlertPolicies {
		rec := m.record(parent)
		doc[fieldCreationRecord] = rec
		doc["mutationRecord"] = rec

		nameConditions(doc)
	}
}

// record builds a MutationRecord for a change made in parent's project.
func (m *Mock) record(parent string) map[string]any {
	return map[string]any{
		"mutateTime": m.opts.Clock.Now().UTC().Format(timeLayout),
		"mutatedBy":  "cloudemu@" + projectOf(parent) + ".iam.gserviceaccount.com",
	}
}

func (m *Mock) lookupLocked(kind, name string) (*resource, bool) {
	r, ok := m.resources.Get(name)
	if !ok || r.Kind != kind {
		return nil, false
	}

	return r, true
}

func (m *Mock) listLocked(kind, parent string) []map[string]any {
	var found []*resource

	for _, r := range m.resources.All() {
		if r.Kind == kind && r.Parent == parent {
			found = append(found, r)
		}
	}

	sort.Slice(found, func(i, j int) bool { return found[i].Seq < found[j].Seq })

	out := make([]map[string]any, len(found))
	for i, r := range found {
		out[i] = cloneDoc(r.Doc)
	}

	return out
}

// nextID returns an opaque numeric resource id and its creation order. It draws
// on the process id counter, which snapshots restore.
func nextID() (id string, seq uint64) {
	hexSeq := idgen.GenerateID("")
	seq, _ = strconv.ParseUint(hexSeq, 16, 64)

	h := fnv.New64a()
	_, _ = h.Write([]byte("monitoring/" + hexSeq))

	return strconv.FormatUint(h.Sum64()&math.MaxInt64, 10), seq
}

func notFound(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %s does not exist.", kind, name)
}

func kindTitle(kind string) string {
	s := strings.TrimSuffix(kind, "s")
	if kind == driver.GCPAlertPolicies {
		s = "alertPolicy"
	}

	if s == "" {
		return kind
	}

	return strings.ToUpper(s[:1]) + s[1:]
}

func projectOf(name string) string {
	rest := strings.TrimPrefix(name, projectsPrefix)
	p, _, _ := strings.Cut(rest, "/")

	return p
}

func slug(s string) string {
	var b strings.Builder

	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}

	return strings.Trim(b.String(), "-")
}

// cloneDoc deep copies a JSON document.
func cloneDoc(d map[string]any) map[string]any {
	out := map[string]any{}

	b, err := json.Marshal(d)
	if err != nil {
		return out
	}

	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()

	if err := dec.Decode(&out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

// applyMask merges patch into cur for the masked field paths. Without a mask
// the patch replaces the document.
func applyMask(cur, patch map[string]any, mask []string) map[string]any {
	if len(mask) == 0 {
		return cloneDoc(patch)
	}

	out := cloneDoc(cur)

	for _, path := range mask {
		segs := strings.Split(path, ".")
		for i := range segs {
			segs[i] = camelCase(segs[i])
		}

		// Keys inside userLabels and labels are data, not field names.
		if len(segs) > 1 && (segs[0] == fieldUserLabels || segs[0] == fieldLabels) {
			_, key, _ := strings.Cut(path, ".")
			segs = []string{segs[0], key}
		}

		setPath(out, patch, segs)
	}

	return out
}

func setPath(dst, src map[string]any, segs []string) {
	key := segs[0]
	if len(segs) == 1 {
		if v, ok := src[key]; ok {
			dst[key] = v
		} else {
			delete(dst, key)
		}

		return
	}

	child, ok := dst[key].(map[string]any)
	if !ok {
		child = map[string]any{}
		dst[key] = child
	}

	setPath(child, obj(src, key), segs[1:])
}

func camelCase(s string) string {
	parts := strings.Split(s, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}

func str(d map[string]any, k string) string {
	s, _ := d[k].(string)

	return s
}

func obj(d map[string]any, k string) map[string]any {
	o, _ := d[k].(map[string]any)

	return o
}

func list(d map[string]any, k string) []any {
	a, _ := d[k].([]any)

	return a
}

func strList(d map[string]any, k string) []string {
	var out []string

	for _, v := range list(d, k) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}

	return out
}

func strMap(d map[string]any, k string) map[string]string {
	out := map[string]string{}

	for key, v := range obj(d, k) {
		if s, ok := v.(string); ok {
			out[key] = s
		}
	}

	return out
}

func num(d map[string]any, k string) (float64, bool) {
	switch v := d[k].(type) {
	case json.Number:
		f, err := v.Float64()

		return f, err == nil
	case float64:
		return v, true
	default:
		return 0, false
	}
}

func setDefault(d map[string]any, k string, v any) {
	if cur, ok := d[k]; !ok || cur == nil || cur == "" {
		d[k] = v
	}
}

// invalidField builds the INVALID_ARGUMENT message shape the API uses.
func invalidField(field, format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, "Field %s had an invalid value: "+format,
		append([]any{field}, args...)...)
}

func checkUserLabels(doc map[string]any) error {
	labels := obj(doc, fieldUserLabels)
	if len(labels) > maxUserLabels {
		return invalidField("user_labels", "at most %d labels are allowed.", maxUserLabels)
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if k == "" || k[0] < 'a' || k[0] > 'z' {
			return invalidField("user_labels", "key %q must start with a lowercase letter.", k)
		}
	}

	return nil
}
