package clouddns

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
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

	// The provider refuses a zone that still holds user record sets (only the
	// auto-created apex SOA/NS may remain), checking and deleting in one step.
	if derr := h.dns.DeleteZone(r.Context(), id); derr != nil {
		if cerrors.IsFailedPrecondition(derr) {
			gcprest.WriteError(w, http.StatusBadRequest, "containerNotEmpty", cerrors.Message(derr))
			return
		}

		gcprest.WriteCErr(w, derr)

		return
	}

	h.iam.Delete(zoneResource(rt))

	// Cloud DNS Delete returns an empty 200 body.
	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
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

	id, info, ok := h.zoneOf(w, r, rt)
	if !ok || !h.checkChange(w, id, info, &req) {
		return
	}

	change, err := h.commitChange(r, id, &req)
	if err != nil {
		writeChangeErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, change)
}

// zoneOf resolves the route's zone. On failure it has written the error.
func (h *Handler) zoneOf(w http.ResponseWriter, r *http.Request, rt *route) (string, *dnsdriver.ZoneInfo, bool) {
	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return "", nil, false
	}

	info, err := h.dns.GetZone(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return "", nil, false
	}

	return id, info, true
}

// checkChange applies the checks that need only the change and the zone's DNS
// name: no record set named twice, valid additions within the zone, and the
// apex NS/SOA kept. On failure it has written the error. The provider checks
// the change against the zone's record sets when it applies it.
func (h *Handler) checkChange(w http.ResponseWriter, id string, info *dnsdriver.ZoneInfo, req *changeJSON) bool {
	dropEmptyTargets(req.Additions)
	dropEmptyTargets(req.Deletions)

	if name, rtype, dup := duplicateRRSet(req.Deletions); dup {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"the change's deletions list the resource record set "+name+" ("+rtype+") more than once")
		return false
	}

	if name, rtype, dup := duplicateRRSet(req.Additions); dup {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid",
			"the change's additions list the resource record set "+name+" ("+rtype+") more than once")
		return false
	}

	dnsName := apexDNSName(info)

	return h.checkRecordSets(w, id, req) && checkApexDeletions(w, dnsName, req) && checkAdditionShapes(w, dnsName, req)
}

// commitChange applies a checked change through the provider, which checks it
// against the zone's record sets and applies all of it or none, then records
// it in the zone's change log.
func (h *Handler) commitChange(r *http.Request, id string, req *changeJSON) (changeJSON, error) {
	batcher, ok := h.dns.(dnsdriver.RecordChangeBatcher)
	if !ok {
		return changeJSON{}, cerrors.New(cerrors.Unimplemented, "the DNS backend does not apply record changes")
	}

	changes := make([]dnsdriver.RecordChange, 0, len(req.Deletions)+len(req.Additions))
	for i := range req.Deletions {
		changes = append(changes, dnsdriver.RecordChange{Action: dnsdriver.RecordDelete, Record: recordConfigFrom(id, &req.Deletions[i])})
	}

	for i := range req.Additions {
		changes = append(changes, dnsdriver.RecordChange{Action: dnsdriver.RecordCreate, Record: recordConfigFrom(id, &req.Additions[i])})
	}

	if err := batcher.ApplyRecordChanges(r.Context(), id, changes); err != nil {
		return changeJSON{}, err
	}

	change := changeJSON{
		Kind:      kindChange,
		Additions: withKind(req.Additions),
		Deletions: withKind(req.Deletions),
		Status:    changeStatusDone,
		StartTime: time.Now().UTC().Format(time.RFC3339),
	}

	h.recordChange(r, id, &change)

	return change, nil
}

// writeChangeErr writes the Cloud DNS error for a change the provider refused:
// a deletion that no longer matches is 412 conditionNotMet, a CNAME beside
// another type is cnameResourceRecordSetConflict.
func writeChangeErr(w http.ResponseWriter, err error) {
	var cname *dnsdriver.CNAMEConflictError

	switch {
	case errors.As(err, &cname):
		gcprest.WriteError(w, http.StatusBadRequest, "cnameResourceRecordSetConflict", cerrors.Message(err))
	case cerrors.IsFailedPrecondition(err):
		gcprest.WriteError(w, http.StatusPreconditionFailed, "conditionNotMet", cerrors.Message(err))
	case cerrors.GetCode(err) == cerrors.Unimplemented:
		gcprest.WriteError(w, http.StatusNotImplemented, "notImplemented", cerrors.Message(err))
	default:
		gcprest.WriteCErr(w, err)
	}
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

// checkApexDeletions rejects a pure deletion of the apex NS/SOA (one not
// paired with a re-adding of the same rrset), as Cloud DNS forbids removing
// them.
func checkApexDeletions(w http.ResponseWriter, dnsName string, req *changeJSON) bool {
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

// checkAdditionShapes checks every addition has a name, type, ttl and data,
// and a name within the zone. The provider rejects one that collides with a
// record set the change keeps.
func checkAdditionShapes(w http.ResponseWriter, dnsName string, req *changeJSON) bool {
	for i := range req.Additions {
		a := &req.Additions[i]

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
