package clouddns

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	clouddnsprovider "github.com/stackshy/cloudemu/v2/providers/gcp/clouddns"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

func (h *Handler) createZone(w http.ResponseWriter, r *http.Request, rt *route) {
	var req managedZoneJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	if !validateZoneCreate(w, &req) {
		return
	}

	if !validatePrivateConfig(w, privateFor(req.Visibility), forwardingFromJSON(req.ForwardingConfig), peeringFromJSON(req.PeeringConfig)) {
		return
	}

	// The dns driver's ZoneInfo models neither dnsName, description, nor
	// creationTime, so they round-trip through reserved tags alongside the user
	// labels. creationTime mirrors Cloud DNS's server-assigned timestamp.
	tags := make(map[string]string, len(req.Labels)+reservedTagCount)
	for k, v := range req.Labels {
		tags[k] = v
	}

	if req.DNSName != "" {
		tags[dnsNameTag] = req.DNSName
	}

	if req.Description != "" {
		tags[descriptionTag] = req.Description
	}

	tags[creationTimeTag] = time.Now().UTC().Format(time.RFC3339)

	info, err := h.dns.CreateZone(r.Context(), dnsdriver.ZoneConfig{
		Name:               req.Name,
		DNSName:            req.DNSName,
		Private:            privateFor(req.Visibility),
		Tags:               tags,
		Scope:              scope.Scope{Project: rt.project},
		DNSSECConfig:       dnssecFromJSON(req.DnssecConfig),
		VisibilityNetworks: visibilityFromJSON(req.PrivateVisibilityConfig),
		ForwardingConfig:   forwardingFromJSON(req.ForwardingConfig),
		PeeringConfig:      peeringFromJSON(req.PeeringConfig),
		CloudLoggingConfig: loggingFromJSON(req.CloudLoggingConfig),
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.seedApexRecords(r, info)
	h.recordZoneOp(r, info.ID, opTypeInsert, nil, info)

	gcprest.WriteJSON(w, http.StatusOK, toManagedZoneJSON(info))
}

// validateZoneCreate enforces Cloud DNS's managed-zone create constraints: the
// zone name must match [a-z]([-a-z0-9]*[a-z0-9])?, and dnsName must be present
// and a fully qualified name ending in a trailing dot. On a violation it writes
// a 400 and returns false so the caller stops.
func validateZoneCreate(w http.ResponseWriter, req *managedZoneJSON) bool {
	if !isValidZoneName(req.Name) {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"the managed zone name must match [a-z]([-a-z0-9]*[a-z0-9])?")
		return false
	}

	if req.DNSName == "" || !strings.HasSuffix(req.DNSName, ".") {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"dnsName is required and must be a fully qualified name ending with a dot")
		return false
	}

	switch req.Visibility {
	case "", visibilityPublic, visibilityPrivate:
		return true
	default:
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"Invalid value for 'entity.managedZone.visibility': '"+req.Visibility+"'")

		return false
	}
}

// validatePrivateConfig enforces the private-zone-only settings and writes a
// 400 on a violation.
func validatePrivateConfig(w http.ResponseWriter, private bool, fwd *dnsdriver.ForwardingConfig, peer *dnsdriver.PeeringConfig) bool {
	if msg := privateConfigError(private, fwd, peer); msg != "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", msg)
		return false
	}

	return true
}

// privateConfigError returns why a zone's forwarding/peering settings are
// invalid, or "" when they are fine. Forwarding and peering are valid only on
// private zones and are mutually exclusive; forwarding targets need a valid IPv4
// address and a known forwardingPath; peering needs a target network.
func privateConfigError(private bool, fwd *dnsdriver.ForwardingConfig, peer *dnsdriver.PeeringConfig) string {
	switch {
	case (fwd != nil || peer != nil) && !private:
		return "forwardingConfig and peeringConfig are only supported on private zones"
	case fwd != nil && peer != nil:
		return "forwardingConfig and peeringConfig cannot both be set on a zone"
	case fwd != nil:
		return forwardingError(fwd)
	case peer != nil && peer.TargetNetworkURL == "":
		return "peeringConfig.targetNetwork.networkUrl is required"
	}

	return ""
}

// forwardingPrivate is the forwardingPath that routes via the VPC network.
const forwardingPrivate = "private"

func forwardingError(fwd *dnsdriver.ForwardingConfig) string {
	if len(fwd.TargetNameServers) == 0 {
		return "forwardingConfig requires at least one targetNameServers entry"
	}

	for _, t := range fwd.TargetNameServers {
		ip := net.ParseIP(t.IPv4Address)
		if ip == nil || ip.To4() == nil || strings.Contains(t.IPv4Address, ":") {
			return "invalid forwarding target ipv4Address " + strconv.Quote(t.IPv4Address)
		}

		if t.ForwardingPath != "" && t.ForwardingPath != "default" && t.ForwardingPath != forwardingPrivate {
			return "forwardingPath must be one of default, private"
		}
	}

	return ""
}

const (
	dnssecStateOff = "off"
	dnssecNSEC3    = "nsec3"
)

// maxZoneNameLength is Cloud DNS's managed-zone name length cap.
const maxZoneNameLength = 63

// isValidZoneName reports whether name matches Cloud DNS's managed-zone name
// grammar [a-z]([-a-z0-9]*[a-z0-9])?: a lowercase-letter start, lowercase
// alphanumeric or hyphen body, no trailing hyphen, and at most 63 characters.
func isValidZoneName(name string) bool {
	if name == "" || len(name) > maxZoneNameLength || !isLowerLetter(name[0]) || name[len(name)-1] == '-' {
		return false
	}

	for i := 1; i < len(name); i++ {
		c := name[i]
		if !isLowerLetter(c) && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}

	return true
}

func isLowerLetter(c byte) bool { return c >= 'a' && c <= 'z' }

// seedApexRecords creates the SOA and NS record sets Cloud DNS auto-provisions
// at a new zone's apex, so rrsets.list on a fresh zone returns them (2 records)
// as real Cloud DNS does, and logs the initial change (id "0") that Cloud DNS
// records for that provisioning so changes.list on a fresh zone returns it. A
// best-effort create: a record that somehow already exists is left as-is rather
// than failing zone creation.
func (h *Handler) seedApexRecords(r *http.Request, info *dnsdriver.ZoneInfo) {
	cfgs := apexRecordConfigs(info.ID, apexDNSName(info))
	additions := make([]resourceRecordSetJSON, 0, len(cfgs))

	for i := range cfgs {
		_, _ = h.dns.CreateRecord(r.Context(), cfgs[i])
		additions = append(additions, recordConfigToJSON(&cfgs[i]))
	}

	change := changeJSON{
		Kind:      kindChange,
		Additions: additions,
		Status:    changeStatusDone,
		StartTime: time.Now().UTC().Format(time.RFC3339),
	}
	h.recordChange(r, info.ID, &change)
}

// apexDNSName returns the zone's DNS suffix (the reserved dnsName tag), falling
// back to the zone name when the tag is absent.
func apexDNSName(info *dnsdriver.ZoneInfo) string {
	if v, ok := info.Tags[dnsNameTag]; ok && v != "" {
		return v
	}

	return info.Name
}

// recordConfigToJSON renders a driver RecordConfig as the wire rrset shape, used
// to describe the apex records in the seeded initial change.
func recordConfigToJSON(c *dnsdriver.RecordConfig) resourceRecordSetJSON {
	return resourceRecordSetJSON{
		Kind:    kindResourceRecordSet,
		Name:    c.Name,
		Type:    c.Type,
		TTL:     int64(c.TTL),
		Rrdatas: c.Values,
	}
}

func (h *Handler) getZone(w http.ResponseWriter, r *http.Request, rt *route) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toManagedZoneJSON(info))
}

func (h *Handler) listZones(w http.ResponseWriter, r *http.Request, rt *route) {
	infos, err := h.dns.ListZones(r.Context(), scope.Scope{Project: rt.project})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Cloud DNS's managedZones.list accepts a ?dnsName= filter restricting the
	// result to zones with exactly that DNS name.
	dnsNameFilter := r.URL.Query().Get("dnsName")

	out := make([]managedZoneJSON, 0, len(infos))

	for i := range infos {
		j := toManagedZoneJSON(&infos[i])
		if dnsNameFilter != "" && j.DNSName != dnsNameFilter {
			continue
		}

		out = append(out, j)
	}

	page, next, ok := paginate(w, r, len(out))
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, managedZonesListResponse{
		Kind:          kindManagedZonesList,
		ManagedZones:  out[page.start:page.end],
		NextPageToken: next,
	})
}

// patchZone serves managedZones.patch and update. Cloud DNS returns an
// Operation (not the zone) from both. patch keeps every field the body omits,
// update replaces the zone's mutable fields with the body.
func (h *Handler) patchZone(w http.ResponseWriter, r *http.Request, rt *route) {
	var req managedZoneJSON

	raw, ok := decodeWithPresence(w, r, &req)
	if !ok {
		return
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	cfg := zoneUpdateConfig(info, &req, raw, r.Method == http.MethodPut)

	// Validate the zone as it will be after the update: a field the request
	// does not touch keeps its stored value.
	if !validatePrivateConfig(w, info.Private, effectiveForwarding(info, &cfg), effectivePeering(info, &cfg)) {
		return
	}

	updated, uerr := h.dns.UpdateZone(r.Context(), cfg)
	if uerr != nil {
		gcprest.WriteCErr(w, uerr)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, h.recordZoneOp(r, id, opTypeUpdate, info, updated))
}

// zoneUpdateConfig turns a patch or update body into the driver's update. A
// field the body names (or any field of an update) is sent non-nil, so an empty
// or null value clears it; an unnamed field stays nil and is preserved.
func zoneUpdateConfig(info *dnsdriver.ZoneInfo, req *managedZoneJSON, raw map[string]any, replace bool) dnsdriver.ZoneConfig {
	named := func(key string) bool {
		_, ok := raw[key]
		return ok || replace
	}

	cfg := dnsdriver.ZoneConfig{
		Name:               info.Name,
		Private:            info.Private,
		Scope:              info.Scope,
		Tags:               mergeZoneTags(info.Tags, req, named),
		DNSSECConfig:       dnssecFromJSON(req.DnssecConfig),
		VisibilityNetworks: visibilityFromJSON(req.PrivateVisibilityConfig),
		ForwardingConfig:   forwardingFromJSON(req.ForwardingConfig),
		PeeringConfig:      peeringFromJSON(req.PeeringConfig),
		CloudLoggingConfig: loggingFromJSON(req.CloudLoggingConfig),
	}

	clearNamed(&cfg, named)

	if replace {
		completeDNSSEC(cfg.DNSSECConfig, req.DnssecConfig != nil)
	}

	return cfg
}

// completeDNSSEC fills the defaults into the sub-fields an update body left out,
// so update replaces the stored config instead of merging into it.
func completeDNSSEC(c *dnsdriver.DNSSECConfig, provided bool) {
	if !provided {
		return
	}

	if c.State == "" {
		c.State = dnssecStateOff
	}

	if c.NonExistence == "" {
		c.NonExistence = dnssecNSEC3
	}

	if c.DefaultKeySpecs == nil {
		c.DefaultKeySpecs = []dnsdriver.DNSKeySpec{}
	}
}

// clearNamed marks every named config the body left empty as cleared, which
// the driver reads from a non-nil empty value.
func clearNamed(cfg *dnsdriver.ZoneConfig, named func(string) bool) {
	setEmpty(&cfg.DNSSECConfig, named("dnssecConfig"))
	setEmpty(&cfg.ForwardingConfig, named("forwardingConfig"))
	setEmpty(&cfg.PeeringConfig, named("peeringConfig"))
	setEmpty(&cfg.CloudLoggingConfig, named("cloudLoggingConfig"))

	if cfg.VisibilityNetworks == nil && named("privateVisibilityConfig") {
		cfg.VisibilityNetworks = []dnsdriver.VisibilityNetwork{}
	}
}

// setEmpty points a named, absent config at its zero value.
func setEmpty[T any](p **T, named bool) {
	if *p == nil && named {
		*p = new(T)
	}
}

// effectiveForwarding is the forwarding config the zone will have after cfg.
func effectiveForwarding(info *dnsdriver.ZoneInfo, cfg *dnsdriver.ZoneConfig) *dnsdriver.ForwardingConfig {
	switch {
	case cfg.ForwardingConfig == nil:
		return info.ForwardingConfig
	case len(cfg.ForwardingConfig.TargetNameServers) == 0:
		return nil
	default:
		return cfg.ForwardingConfig
	}
}

// effectivePeering is the peering config the zone will have after cfg.
func effectivePeering(info *dnsdriver.ZoneInfo, cfg *dnsdriver.ZoneConfig) *dnsdriver.PeeringConfig {
	switch {
	case cfg.PeeringConfig == nil:
		return info.PeeringConfig
	case cfg.PeeringConfig.TargetNetworkURL == "":
		return nil
	default:
		return cfg.PeeringConfig
	}
}

// isReservedTag reports whether k is a cloudemu-internal zone tag (dnsName,
// creationTime, description) rather than a user label.
func isReservedTag(k string) bool {
	return k == dnsNameTag || k == creationTimeTag || k == descriptionTag
}

// mergeZoneTags applies a patch/update request's mutable fields onto the zone's
// existing tags: a named labels map replaces the user label set, a named
// description replaces its reserved tag, and the dnsName/creationTime reserved
// tags are always preserved.
func mergeZoneTags(existing map[string]string, req *managedZoneJSON, named func(string) bool) map[string]string {
	tags := make(map[string]string, len(existing)+len(req.Labels))
	newLabels := named("labels")

	for k, v := range existing {
		if isReservedTag(k) || !newLabels {
			tags[k] = v
		}
	}

	for k, v := range req.Labels {
		tags[k] = v
	}

	if named("description") {
		delete(tags, descriptionTag)

		if req.Description != "" {
			tags[descriptionTag] = req.Description
		}
	}

	return tags
}

func (h *Handler) deleteZone(w http.ResponseWriter, r *http.Request, rt *route) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Hold applyMu across the empty-check and the delete so a concurrent
	// changes.create cannot slip a record into the zone between the two.
	h.applyMu.Lock()
	defer h.applyMu.Unlock()

	// Cloud DNS refuses to delete a zone that still holds user record sets; only
	// the auto-created apex SOA/NS may remain. Anything else → 400 containerNotEmpty.
	if ok := h.rejectIfNotEmpty(w, r, id); !ok {
		return
	}

	if derr := h.dns.DeleteZone(r.Context(), id); derr != nil {
		gcprest.WriteCErr(w, derr)
		return
	}

	h.iam.Delete(zoneResource(rt))

	// Cloud DNS Delete returns an empty 200 body.
	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

// rejectIfNotEmpty writes a 400 containerNotEmpty and returns false when the
// zone holds any record set beyond the apex SOA/NS Cloud DNS auto-creates.
func (h *Handler) rejectIfNotEmpty(w http.ResponseWriter, r *http.Request, id string) bool {
	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	records, err := h.dns.ListRecords(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	dnsName := apexDNSName(info)
	for i := range records {
		if !isApexRRSet(records[i].Name, records[i].Type, dnsName) {
			gcprest.WriteError(w, http.StatusBadRequest, "containerNotEmpty",
				"the managed zone still has user-created record sets and cannot be deleted")
			return false
		}
	}

	return true
}

// isApexRRSet reports whether name/rtype is the zone's apex NS or SOA record set,
// which Cloud DNS auto-creates and protects from direct deletion.
func isApexRRSet(name, rtype, dnsName string) bool {
	return name == dnsName && (rtype == typeNS || rtype == typeSOA)
}

// createChange applies a batch of record additions and deletions atomically,
// mirroring Cloud DNS's Changes.create. Deletions are applied first so a
// replace (delete old + add new) resolves cleanly.
func (h *Handler) createChange(w http.ResponseWriter, r *http.Request, rt *route) {
	var req changeJSON
	if !gcprest.DecodeJSON(w, r, &req) {
		return
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Hold applyMu across validation and apply so a concurrent changes.create
	// (or managedZones.delete) on the same zone cannot invalidate a decision
	// this call already made. The dns driver has no multi-key transaction
	// primitive, so this lock is what makes the batch's all-or-nothing
	// semantics hold under concurrency, not just single-threaded.
	h.applyMu.Lock()
	defer h.applyMu.Unlock()

	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.submitChange(w, r, id, info, &req)
}

// submitChange validates a whole batch against the zone's current records,
// applies it, records it in the change log and writes the Change. The caller
// holds applyMu.
func (h *Handler) submitChange(w http.ResponseWriter, r *http.Request, id string, info *dnsdriver.ZoneInfo, req *changeJSON) {
	if change, ok := h.commitChange(w, r, id, info, req); ok {
		gcprest.WriteJSON(w, http.StatusOK, change)
	}
}

// commitChange is submitChange without the response: it returns the recorded
// change. On failure it has already written the error.
func (h *Handler) commitChange(
	w http.ResponseWriter, r *http.Request, id string, info *dnsdriver.ZoneInfo, req *changeJSON,
) (changeJSON, bool) {
	dropEmptyTargets(req.Additions)
	dropEmptyTargets(req.Deletions)

	// A batch that names the same (name,type) twice within its own additions or
	// deletions can never apply cleanly: the driver has no multi-key primitive,
	// so the first occurrence would land (mutating the zone) before the second
	// fails, a half-applied "atomic" change. Reject such a batch outright,
	// before any check that reads store state, so nothing is ever mutated.
	if name, rtype, dup := duplicateRRSet(req.Deletions); dup {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"the change's deletions list the resource record set "+name+" ("+rtype+") more than once")
		return changeJSON{}, false
	}

	if name, rtype, dup := duplicateRRSet(req.Additions); dup {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"the change's additions list the resource record set "+name+" ("+rtype+") more than once")
		return changeJSON{}, false
	}

	dnsName := apexDNSName(info)

	// Cloud DNS applies a change atomically: validate the whole batch up front
	// (deletions resolve and don't strip the apex, additions don't collide, and no
	// name is left with a CNAME beside another type) before any mutation, so a
	// bad batch fails cleanly without half-applying.
	if !h.checkRecordSets(w, id, req) ||
		!h.checkDeletions(w, r, id, dnsName, req) ||
		!h.checkAdditions(w, r, id, dnsName, req) ||
		!h.checkCNAME(w, r, id, req) {
		return changeJSON{}, false
	}

	if !h.applyChange(w, r, id, req) {
		return changeJSON{}, false
	}

	change := changeJSON{
		Kind:      kindChange,
		Additions: withKind(req.Additions),
		Deletions: withKind(req.Deletions),
		Status:    changeStatusDone,
		StartTime: time.Now().UTC().Format(time.RFC3339),
	}

	h.recordChange(r, id, &change)

	return change, true
}

func dropEmptyTargets(sets []resourceRecordSetJSON) {
	for i := range sets {
		sets[i].RoutingPolicy.DropEmptyTargets()
	}
}

// checkRecordSets applies the provider's record set rules to every addition
// before anything is mutated, so a bad batch leaves the zone untouched. A driver
// without the GCP extras is held to the same rules.
func (h *Handler) checkRecordSets(w http.ResponseWriter, id string, req *changeJSON) bool {
	validate := clouddnsprovider.ValidateRecordSet
	if x, ok := h.dns.(dnsdriver.GCPExtras); ok {
		validate = x.ValidateRecordSet
	}

	for i := range req.Additions {
		cfg := recordConfigFrom(id, &req.Additions[i])

		err := validate(&cfg)
		if err == nil {
			continue
		}

		var ae *dnsdriver.InvalidAddressError
		if errors.As(err, &ae) {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid",
				"Invalid value for 'entity.change.additions["+strconv.Itoa(i)+"].rrdata["+strconv.Itoa(ae.Index)+"]': '"+
					ae.Value+"'")

			return false
		}

		gcprest.WriteCErr(w, err)

		return false
	}

	return true
}

func recordConfigFrom(zoneID string, rr *resourceRecordSetJSON) dnsdriver.RecordConfig {
	return dnsdriver.RecordConfig{
		ZoneID: zoneID, Name: rr.Name, Type: rr.Type, TTL: int(rr.TTL), Values: rr.Rrdatas, RoutingPolicy: rr.RoutingPolicy,
	}
}

// checkDeletions validates a change's deletions: each must resolve, and a pure
// deletion of the apex NS/SOA (one not paired with a re-adding of the same
// rrset) is rejected as Cloud DNS forbids removing them.
func (h *Handler) checkDeletions(w http.ResponseWriter, r *http.Request, id, dnsName string, req *changeJSON) bool {
	adding := make(map[string]bool, len(req.Additions))
	for i := range req.Additions {
		adding[rrsetKey(req.Additions[i].Name, req.Additions[i].Type)] = true
	}

	for i := range req.Deletions {
		d := &req.Deletions[i]
		if isApexRRSet(d.Name, d.Type, dnsName) && !adding[rrsetKey(d.Name, d.Type)] {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid",
				"the resource record set at the zone apex ("+d.Type+") cannot be deleted")
			return false
		}

		rec, gerr := h.dns.GetRecord(r.Context(), id, d.Name, d.Type)
		if gerr != nil {
			gcprest.WriteCErr(w, gerr)
			return false
		}

		// Cloud DNS requires a deletion to name the record set exactly as it
		// currently stands: same TTL and same rrdatas (order-independent). A
		// mismatch is rejected 412 conditionNotMet and nothing is deleted.
		if !rrsetDeletionMatches(rec, d) {
			gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet",
				"the deletion for "+d.Name+" ("+d.Type+") does not match the existing record set")
			return false
		}
	}

	return true
}

// rrsetDeletionMatches reports whether a deletion's TTL and rrdatas match the
// existing record set exactly, comparing rrdatas order-independently.
func rrsetDeletionMatches(rec *dnsdriver.RecordInfo, d *resourceRecordSetJSON) bool {
	if int64(rec.TTL) != d.TTL {
		return false
	}

	if !sameRouting(rec.RoutingPolicy, d.RoutingPolicy) {
		return false
	}

	if len(rec.Values) != len(d.Rrdatas) {
		return false
	}

	got := append([]string(nil), rec.Values...)
	want := append([]string(nil), d.Rrdatas...)

	sort.Strings(got)
	sort.Strings(want)

	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}

	return true
}

// sameRouting compares two routing policies by their wire form, so a nil and an
// empty list are equal.
func sameRouting(a, b *dnsdriver.RoutingPolicy) bool {
	x, xerr := json.Marshal(a)
	y, yerr := json.Marshal(b)

	return xerr == nil && yerr == nil && bytes.Equal(x, y)
}

// completeAddition reports whether an addition has a name, type, ttl and data.
func completeAddition(a *resourceRecordSetJSON) bool {
	return a.Name != "" && a.Type != "" && (len(a.Rrdatas) > 0 || a.RoutingPolicy != nil) && a.TTL >= 0
}

// checkAdditions validates that no addition collides with an existing record
// set. The canonical "update a record set" change deletes the old rrset and adds
// a new one with the SAME name+type in one batch; such an addition is not a real
// conflict (it replaces a record this same change removes), so exempt additions
// whose (name,type) also appears in the deletions.
func (h *Handler) checkAdditions(w http.ResponseWriter, r *http.Request, id, dnsName string, req *changeJSON) bool {
	deleting := make(map[string]bool, len(req.Deletions))
	for i := range req.Deletions {
		deleting[rrsetKey(req.Deletions[i].Name, req.Deletions[i].Type)] = true
	}

	for i := range req.Additions {
		a := &req.Additions[i]

		// Validate every addition's shape before any mutation applies. The driver
		// has no batch primitive, so a malformed addition caught only at apply
		// time would land after the deletions. Reject it up front so the batch
		// fails cleanly and the zone is left untouched.
		if !completeAddition(a) {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid",
				"an addition must have a name, type, a non-negative ttl, and at least one rrdata")
			return false
		}

		// Cloud DNS requires every record set's name to be the zone's own DNS
		// name or a subdomain of it; a name from an unrelated domain is rejected.
		if !isWithinZone(a.Name, dnsName) {
			gcprest.WriteError(w, http.StatusBadRequest, "invalid",
				"the resource record set name "+a.Name+" is not within the managed zone's DNS name "+dnsName)
			return false
		}

		if deleting[rrsetKey(a.Name, a.Type)] {
			continue
		}

		if _, gerr := h.dns.GetRecord(r.Context(), id, a.Name, a.Type); gerr == nil {
			gcprest.WriteCErr(w, cerrors.Newf(cerrors.AlreadyExists,
				"record set %q %s already exists", a.Name, a.Type))
			return false
		}
	}

	return true
}

// isWithinZone reports whether name is the zone's own DNS name or a subdomain
// of it, matched on label boundaries (not a raw string suffix) so an unrelated
// domain that merely ends with the same letters (e.g. "evilexample.com."
// against zone dnsName "example.com.") is correctly rejected.
func isWithinZone(name, dnsName string) bool {
	return name == dnsName || strings.HasSuffix(name, "."+dnsName)
}

// duplicateRRSet returns the name and type of the first (name,type) pair that
// appears more than once in sets, so a caller can reject a batch whose
// additions or deletions name the same record set twice: applying such a
// batch would half-succeed, since the driver has no way to apply two writes to
// the same key as a single operation.
func duplicateRRSet(sets []resourceRecordSetJSON) (name, rtype string, dup bool) {
	seen := make(map[string]bool, len(sets))

	for i := range sets {
		k := rrsetKey(sets[i].Name, sets[i].Type)
		if seen[k] {
			return sets[i].Name, sets[i].Type, true
		}

		seen[k] = true
	}

	return "", "", false
}

// checkCNAME rejects a change that would leave any name with a CNAME record set
// beside a record set of another type, which Cloud DNS forbids.
func (h *Handler) checkCNAME(w http.ResponseWriter, r *http.Request, id string, req *changeJSON) bool {
	current, err := h.dns.ListRecords(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	if name, bad := cnameConflict(postApplyTypes(current, req)); bad {
		gcprest.WriteError(w, http.StatusBadRequest, "cnameResourceRecordSetConflict",
			"the resource record set at "+name+" would have a CNAME alongside another type")
		return false
	}

	return true
}

// applyChange performs the change's deletions then additions. A driver with the
// GCP extras applies them as one unit; otherwise a failure is rolled back.
func (h *Handler) applyChange(w http.ResponseWriter, r *http.Request, id string, req *changeJSON) bool {
	additions := make([]dnsdriver.RecordConfig, len(req.Additions))
	for i := range req.Additions {
		additions[i] = recordConfigFrom(id, &req.Additions[i])
	}

	var err error
	if x, ok := h.dns.(dnsdriver.GCPExtras); ok {
		err = x.ApplyChange(r.Context(), id, recordsFromJSON(id, req.Deletions), additions)
	} else {
		err = h.applyWithRollback(r.Context(), id, req.Deletions, additions)
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return false
	}

	return true
}

// applyWithRollback applies a change record by record and, on a failure, undoes
// the steps already taken.
func (h *Handler) applyWithRollback(
	ctx context.Context, id string, deletions []resourceRecordSetJSON, additions []dnsdriver.RecordConfig,
) error {
	var undo []func()

	rollback := func(err error) error {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}

		return err
	}

	for i := range deletions {
		d := &deletions[i]
		if err := h.dns.DeleteRecord(ctx, id, d.Name, d.Type); err != nil {
			return rollback(err)
		}

		old := recordConfigFrom(id, d)

		undo = append(undo, func() { _, _ = h.dns.CreateRecord(ctx, old) })
	}

	for i := range additions {
		a := additions[i]
		if _, err := h.dns.CreateRecord(ctx, a); err != nil {
			return rollback(err)
		}

		undo = append(undo, func() { _ = h.dns.DeleteRecord(ctx, id, a.Name, a.Type) })
	}

	return nil
}

// postApplyTypes computes, per record-set name, the set of record types present
// after req's deletions and additions apply to the zone's current records.
func postApplyTypes(current []dnsdriver.RecordInfo, req *changeJSON) map[string]map[string]bool {
	deleting := make(map[string]bool, len(req.Deletions))
	for i := range req.Deletions {
		deleting[rrsetKey(req.Deletions[i].Name, req.Deletions[i].Type)] = true
	}

	byName := make(map[string]map[string]bool)
	add := func(name, rtype string) {
		if byName[name] == nil {
			byName[name] = make(map[string]bool)
		}

		byName[name][rtype] = true
	}

	for i := range current {
		if deleting[rrsetKey(current[i].Name, current[i].Type)] {
			continue
		}

		add(current[i].Name, current[i].Type)
	}

	for i := range req.Additions {
		add(req.Additions[i].Name, req.Additions[i].Type)
	}

	return byName
}

// cnameConflict reports the first name that would carry a CNAME record set
// alongside a record set of another type.
func cnameConflict(byName map[string]map[string]bool) (string, bool) {
	for name, types := range byName {
		if types["CNAME"] && len(types) > 1 {
			return name, true
		}
	}

	return "", false
}

// recordChange appends the change to the provider's per-zone log, which assigns
// its id. A driver without the GCP extras keeps no log.
func (h *Handler) recordChange(r *http.Request, zoneID string, change *changeJSON) {
	x, ok := h.dns.(dnsdriver.GCPExtras)
	if !ok {
		return
	}

	rec, err := x.AppendChange(r.Context(), zoneID, &dnsdriver.GCPChange{
		StartTime: change.StartTime,
		Additions: recordsFromJSON(zoneID, change.Additions),
		Deletions: recordsFromJSON(zoneID, change.Deletions),
	})
	if err == nil {
		change.ID = rec.ID
	}
}

func recordsFromJSON(zoneID string, in []resourceRecordSetJSON) []dnsdriver.RecordInfo {
	out := make([]dnsdriver.RecordInfo, 0, len(in))
	for i := range in {
		out = append(out, dnsdriver.RecordInfo{
			ZoneID: zoneID, Name: in[i].Name, Type: in[i].Type, TTL: int(in[i].TTL),
			Values: in[i].Rrdatas, RoutingPolicy: in[i].RoutingPolicy,
		})
	}

	return out
}

func changeToJSON(c *dnsdriver.GCPChange) changeJSON {
	out := changeJSON{Kind: kindChange, ID: c.ID, Status: changeStatusDone, StartTime: c.StartTime}

	for i := range c.Additions {
		out.Additions = append(out.Additions, toRecordSetJSON(&c.Additions[i]))
	}

	for i := range c.Deletions {
		out.Deletions = append(out.Deletions, toRecordSetJSON(&c.Deletions[i]))
	}

	return out
}

// zoneChanges resolves the route's zone and returns its change log, writing the
// error itself.
func (h *Handler) zoneChanges(w http.ResponseWriter, r *http.Request, rt *route) ([]dnsdriver.GCPChange, bool) {
	x, ok := h.extras(w)
	if !ok {
		return nil, false
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	all, err := x.ListChanges(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return nil, false
	}

	return all, true
}

// listChanges serves changes.list: the zone's applied change log, oldest first,
// with maxResults/pageToken paging.
func (h *Handler) listChanges(w http.ResponseWriter, r *http.Request, rt *route) {
	all, ok := h.zoneChanges(w, r, rt)
	if !ok || !sortChanges(w, r, all) {
		return
	}

	writePage(w, r, all, changeToJSON, func(out []changeJSON, next string) {
		gcprest.WriteJSON(w, http.StatusOK, changesListResponse{Kind: kindChangesList, Changes: out, NextPageToken: next})
	})
}

// sortChanges orders the oldest-first change log by the request's sortBy (only
// changeSequence) and sortOrder, writing a 400 on any other value.
func sortChanges(w http.ResponseWriter, r *http.Request, all []dnsdriver.GCPChange) bool {
	q := r.URL.Query()
	if by := q.Get("sortBy"); by != "" && !strings.EqualFold(by, "changeSequence") {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "Invalid value for 'parameters.sortBy': '"+by+"'")
		return false
	}

	switch order := q.Get("sortOrder"); order {
	case "", "ascending":
	case "descending":
		slices.Reverse(all)
	default:
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "Invalid value for 'parameters.sortOrder': '"+order+"'")
		return false
	}

	return true
}

// getChange serves changes.get: a single applied change by its id.
func (h *Handler) getChange(w http.ResponseWriter, r *http.Request, rt *route) {
	all, ok := h.zoneChanges(w, r, rt)
	if !ok {
		return
	}

	for i := range all {
		if all[i].ID == rt.changeID {
			gcprest.WriteJSON(w, http.StatusOK, changeToJSON(&all[i]))
			return
		}
	}

	gcprest.WriteError(w, http.StatusNotFound, "notFound",
		"change "+rt.changeID+" not found")
}

// rrsetKey identifies a record set by name+type within a zone.
func rrsetKey(name, rtype string) string {
	return name + "|" + rtype
}

func (h *Handler) listRRSets(w http.ResponseWriter, r *http.Request, rt *route) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	records, err := h.dns.ListRecords(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	// Cloud DNS filters rrsets.list by ?name= (exact) and ?type= before paging.
	nameFilter := r.URL.Query().Get("name")
	typeFilter := r.URL.Query().Get("type")

	out := make([]resourceRecordSetJSON, 0, len(records))

	for i := range records {
		if nameFilter != "" && records[i].Name != nameFilter {
			continue
		}

		if typeFilter != "" && records[i].Type != typeFilter {
			continue
		}

		out = append(out, toRecordSetJSON(&records[i]))
	}

	page, next, ok := paginate(w, r, len(out))
	if !ok {
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, resourceRecordSetsListResponse{
		Kind:          kindResourceRecordSetsList,
		Rrsets:        out[page.start:page.end],
		NextPageToken: next,
	})
}

// pageRange is the [start,end) slice bounds paginate resolves for a page.
type pageRange struct {
	start int
	end   int
}

// paginate parses Cloud DNS's maxResults/pageToken query params against a result
// of size total and returns the slice bounds for the requested page plus the
// nextPageToken (empty when the page is the last). On a malformed pageToken it
// writes a 400 and returns ok=false; callers must then stop.
func paginate(w http.ResponseWriter, r *http.Request, total int) (pageRange, string, bool) {
	start, err := wire.DecodeOffset(r.URL.Query().Get("pageToken"))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return pageRange{}, "", false
	}

	if start > total {
		start = total
	}

	end := total

	if mr := r.URL.Query().Get("maxResults"); mr != "" {
		n, cerr := strconv.Atoi(mr)
		if cerr == nil && n > 0 && start+n < end {
			end = start + n
		}
	}

	next := ""
	if end < total {
		next = wire.EncodeOffset(end)
	}

	return pageRange{start: start, end: end}, next, true
}

// withKind stamps the resourceRecordSet kind on user-supplied record sets, which
// arrive without one, so a Change reads back like real Cloud DNS.
func withKind(in []resourceRecordSetJSON) []resourceRecordSetJSON {
	out := make([]resourceRecordSetJSON, len(in))
	for i := range in {
		out[i] = in[i]
		out[i].Kind = kindResourceRecordSet
	}

	if len(out) == 0 {
		return nil
	}

	return out
}
