package route53

import (
	"context"
	"encoding/xml"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// listMaxItems is the default/maximum page size for record-set and zone
// listings when the caller does not request a smaller one.
const listMaxItems = 100

// TTLs for the SOA and NS records a hosted zone is seeded with on create.
const (
	soaTTL = 900
	nsTTL  = 172800
)

func (h *Handler) createHostedZone(w http.ResponseWriter, r *http.Request) {
	var req createHostedZoneRequest
	if !decodeXML(w, r, &req) {
		return
	}

	cfg := dnsdriver.ZoneConfig{
		Name:            ensureTrailingDot(req.Name),
		CallerReference: req.CallerReference,
	}
	if req.HostedZoneConfig != nil {
		cfg.Private = req.HostedZoneConfig.PrivateZone
		cfg.Comment = req.HostedZoneConfig.Comment
	}

	// A VPC in the request associates the new zone with that VPC and makes it a
	// private hosted zone. The presence of a VPC implies PrivateZone whether or
	// not HostedZoneConfig said so.
	if req.VPC != nil {
		cfg.Private = true
		cfg.VPCs = []dnsdriver.VPCAssociation{{VPCID: req.VPC.VPCId, VPCRegion: req.VPC.VPCRegion}}
	}

	info, err := h.dns.CreateZone(r.Context(), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}

	// A new hosted zone starts with its authoritative SOA and NS records, just
	// like real Route 53, so RRSetCount is 2 and downstream record management
	// (and the NS delegation the registrar needs) works.
	nameServers := nameServersFor(info.ID)
	h.seedZoneRecords(r, info.ID, info.Name, nameServers)

	// Re-read so RecordCount reflects the seeded SOA+NS records.
	if refreshed, gerr := h.dns.GetZone(r.Context(), info.ID); gerr == nil {
		info = refreshed
	}

	hz := toHostedZoneXML(info)

	// Real Route 53 returns a Location header pointing at the new zone.
	w.Header().Set("Location", pathPrefix+"/"+info.ID)

	resp := createHostedZoneResponse{
		Xmlns:         xmlns,
		HostedZone:    hz,
		ChangeInfo:    newChangeInfo(),
		DelegationSet: delegationSetXML{NameServers: delegationSetNameServers(nameServers, info.Private)},
	}

	// A private zone created with a VPC echoes that VPC back at the top level.
	if req.VPC != nil {
		resp.VPC = &vpcXML{VPCRegion: req.VPC.VPCRegion, VPCId: req.VPC.VPCId}
	}

	wire.WriteXML(w, http.StatusCreated, resp)
}

// seedZoneRecords creates the SOA and NS records a new hosted zone is born with.
// Failures are ignored: seeding is best-effort convenience and must not fail the
// CreateHostedZone call itself.
func (h *Handler) seedZoneRecords(r *http.Request, zoneID, zoneName string, nameServers []string) {
	soaValue := nameServers[0] + ". awsdns-hostmaster.amazon.com. 1 7200 900 1209600 86400"

	_, _ = h.dns.CreateRecord(r.Context(), dnsdriver.RecordConfig{
		ZoneID: zoneID, Name: zoneName, Type: "SOA", TTL: soaTTL, Values: []string{soaValue},
	})
	_, _ = h.dns.CreateRecord(r.Context(), dnsdriver.RecordConfig{
		ZoneID: zoneID, Name: zoneName, Type: "NS", TTL: nsTTL, Values: dottedNameServers(nameServers),
	})
}

// dottedNameServers returns nameServers as FQDNs (trailing dot), the form real
// Route 53 stores an NS record set's ResourceRecord VALUES in. This is distinct
// from DelegationSet.NameServers (and the CreateHostedZone/GetHostedZone
// response), which real Route 53 returns without a trailing dot for a public
// zone, so the two lists must not share a slice.
func dottedNameServers(nameServers []string) []string {
	out := make([]string, len(nameServers))
	for i, ns := range nameServers {
		out[i] = ensureTrailingDot(ns)
	}

	return out
}

// delegationSetNameServers returns the DelegationSet.NameServers real Route 53
// exposes for a hosted zone: bare hostnames for a public zone, FQDNs (trailing
// dot) for a private one. This asymmetry is a real, if inconsistent, Route 53
// quirk (hashicorp/terraform-provider-aws#14863) that practitioners specifically
// work around, not a normalization cloudemu should smooth over.
func delegationSetNameServers(nameServers []string, private bool) []string {
	if !private {
		return nameServers
	}

	return dottedNameServers(nameServers)
}

func (h *Handler) getHostedZone(w http.ResponseWriter, r *http.Request, id string) {
	info, err := h.dns.GetZone(r.Context(), trimZonePrefix(id))
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, getHostedZoneResponse{
		Xmlns:         xmlns,
		HostedZone:    toHostedZoneXML(info),
		DelegationSet: delegationSetXML{NameServers: delegationSetNameServers(nameServersFor(info.ID), info.Private)},
		VPCs:          toVPCsXML(info.VPCs),
	})
}

// zoneCommentUpdater is the AWS-only extension a Route 53 backend implements to
// update a hosted zone's Comment by id (UpdateHostedZoneComment). Backends
// without it report the operation as unsupported, the same fallback pattern
// deleteRecordSet uses for the SetIdentifier-addressed DeleteRecordSet.
type zoneCommentUpdater interface {
	UpdateZoneComment(ctx context.Context, id, comment string) (*dnsdriver.ZoneInfo, error)
}

// updateHostedZoneComment answers UpdateHostedZoneComment, real Route 53's
// POST /hostedzone/{id} operation that edits only the zone's Comment.
func (h *Handler) updateHostedZoneComment(w http.ResponseWriter, r *http.Request, id string) {
	var req updateHostedZoneCommentRequest
	if !decodeXML(w, r, &req) {
		return
	}

	updater, ok := h.dns.(zoneCommentUpdater)
	if !ok {
		writeError(w, http.StatusInternalServerError, "InternalError", "UpdateHostedZoneComment is not supported by this backend")
		return
	}

	info, err := updater.UpdateZoneComment(r.Context(), trimZonePrefix(id), req.Comment)
	if err != nil {
		writeErr(w, err)
		return
	}

	wire.WriteXML(w, http.StatusOK, updateHostedZoneCommentResponse{Xmlns: xmlns, HostedZone: toHostedZoneXML(info)})
}

// listHostedZones answers ListHostedZones. Hosted zones are account-global, so
// they list unscoped; they are returned in a stable id order and paginated
// Route 53 Marker-style: maxitems bounds the page and NextMarker (echoed back as
// the next marker) resumes listing at the following zone id.
func (h *Handler) listHostedZones(w http.ResponseWriter, r *http.Request) {
	infos, err := h.dns.ListZones(r.Context(), scope.Scope{})
	if err != nil {
		writeErr(w, err)
		return
	}

	zones := make([]hostedZoneXML, 0, len(infos))
	for i := range infos {
		zones = append(zones, toHostedZoneXML(&infos[i]))
	}

	marker := r.URL.Query().Get("marker")
	maxItems := parseMaxItems(r.URL.Query().Get("maxitems"))
	// Paginate on the bare zone id: HostedZone.Id now carries the "/hostedzone/"
	// prefix, but ListHostedZones' Marker/NextMarker are bare zone ids (matching
	// real Route 53 and the marker a client echoes back), so the paginator must
	// key on the trimmed id.
	page, next := markerPage(zones, marker, maxItems, func(z hostedZoneXML) string { return trimZonePrefix(z.Id) })

	wire.WriteXML(w, http.StatusOK, listHostedZonesResponse{
		Xmlns:       xmlns,
		HostedZones: page,
		Marker:      marker,
		IsTruncated: next != "",
		NextMarker:  next,
		//nolint:gosec // maxItems is clamped to [1,listMaxItems] by parseMaxItems
		MaxItems: int32(maxItems),
	})
}

// markerPage sorts items by id (stable), resumes at the marker id (inclusive),
// and returns the page of up to maxItems items plus the next marker: the id the
// following page resumes from, or "" when this page is the last. It implements
// Route 53's Marker-style pagination shared by ListHostedZones and
// ListHealthChecks.
func markerPage[T any](items []T, marker string, maxItems int, id func(T) string) (page []T, next string) {
	sort.SliceStable(items, func(i, j int) bool { return id(items[i]) < id(items[j]) })

	if marker != "" {
		for len(items) > 0 && id(items[0]) < marker {
			items = items[1:]
		}
	}

	if len(items) > maxItems {
		return items[:maxItems], id(items[maxItems])
	}

	return items, ""
}

func (h *Handler) deleteHostedZone(w http.ResponseWriter, r *http.Request, id string) {
	// The provider refuses a zone that still holds record sets besides the
	// apex SOA and NS ones, checking and deleting in one step.
	if err := h.dns.DeleteZone(r.Context(), trimZonePrefix(id)); err != nil {
		if cerrors.IsFailedPrecondition(err) {
			writeError(w, http.StatusBadRequest, "HostedZoneNotEmpty", cerrors.Message(err))
			return
		}

		writeErr(w, err)

		return
	}

	wire.WriteXML(w, http.StatusOK, changeResourceRecordSetsResponse{
		Xmlns:      xmlns,
		ChangeInfo: newChangeInfo(),
	})
}

// changeResourceRecordSets applies a CREATE/UPSERT/DELETE batch against the
// zone. Each change's own fields are checked here; the provider checks the
// batch against the zone's record sets and applies all of it or none, so an
// invalid batch is InvalidChangeBatch with nothing applied, however many
// regions' endpoints send batches at once. The batch shares one INSYNC
// ChangeInfo for the SDK's change poller.
func (h *Handler) changeResourceRecordSets(w http.ResponseWriter, r *http.Request, id string) {
	var req changeResourceRecordSetsRequest
	if !decodeXML(w, r, &req) {
		return
	}

	zoneID := trimZonePrefix(id)

	// The hosted zone must exist before the change batch is validated: a change
	// against a missing zone is NoSuchHostedZone (404), not the batch-level
	// InvalidChangeBatch (400).
	zone, err := h.dns.GetZone(r.Context(), zoneID)
	if err != nil {
		writeErr(w, err)
		return
	}

	changes, err := recordChanges(zoneID, zone.Name, req.ChangeBatch.Changes)
	if err != nil {
		writeChangeErr(w, err)
		return
	}

	batcher, ok := h.dns.(dnsdriver.RecordChangeBatcher)
	if !ok {
		writeError(w, http.StatusNotImplemented, "NotImplemented", "the DNS backend does not apply change batches")
		return
	}

	if err := batcher.ApplyRecordChanges(r.Context(), zoneID, changes); err != nil {
		// A zone deleted after the check above is still NoSuchHostedZone.
		if _, zerr := h.dns.GetZone(r.Context(), zoneID); zerr != nil {
			writeErr(w, zerr)
			return
		}

		writeChangeErr(w, err)

		return
	}

	wire.WriteXML(w, http.StatusOK, changeResourceRecordSetsResponse{
		Xmlns:      xmlns,
		ChangeInfo: newChangeInfo(),
	})
}

// recordChanges checks each change's own fields and turns the batch into the
// provider's changes. Route 53 stores and returns record names as FQDNs, so
// every name gets its trailing dot first.
func recordChanges(zoneID, apex string, items []changeItem) ([]dnsdriver.RecordChange, error) {
	actions := map[string]dnsdriver.RecordChangeAction{
		actionCreate: dnsdriver.RecordCreate, actionUpsert: dnsdriver.RecordUpsert, actionDelete: dnsdriver.RecordDelete,
	}

	out := make([]dnsdriver.RecordChange, 0, len(items))

	for i := range items {
		rr := &items[i].ResourceRecordSet
		rr.Name = ensureTrailingDot(rr.Name)

		if err := validateRecordSet(rr, apex); err != nil {
			return nil, err
		}

		action, ok := actions[items[i].Action]
		if !ok {
			return nil, cerrors.Newf(cerrors.InvalidArgument, "unsupported change action %q", items[i].Action)
		}

		out = append(out, dnsdriver.RecordChange{Action: action, Record: recordConfig(zoneID, rr)})
	}

	return out, nil
}

// validateRecordSet checks a single record set's fields are self-consistent,
// independent of the zone's current state. Real Route 53 rejects these as part
// of change-batch validation before any change is applied. apex is the zone's
// FQDN, used to reject a CNAME at the zone apex.
func validateRecordSet(rr *resourceRecordSetXML, apex string) error {
	if rr.Name == "" || rr.Type == "" {
		return cerrors.New(cerrors.InvalidArgument, "record set name and type are required")
	}

	if err := validateRecordType(rr.Type); err != nil {
		return err
	}

	if err := validateRecordShape(rr); err != nil {
		return err
	}

	// A CNAME is not permitted at the zone apex. The apex must carry the SOA and
	// NS records, so it can only use an A/AAAA or an ALIAS. Real Route 53 rejects
	// an apex CNAME as an InvalidChangeBatch (FailedPrecondition maps to that).
	if strings.EqualFold(rr.Type, "CNAME") && sameDNSName(rr.Name, apex) {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"RRSet of type CNAME with DNS name %s is not permitted at apex in zone %s",
			ensureTrailingDot(rr.Name), ensureTrailingDot(apex))
	}

	// Weighted routing record sets require a non-empty SetIdentifier that
	// distinguishes them from their siblings at the same name+type. Real Route 53
	// rejects a weighted record set with a missing SetIdentifier as an
	// InvalidChangeBatch (FailedPrecondition maps to that code).
	if rr.Weight != nil && rr.SetIdentifier == "" {
		return cerrors.Newf(cerrors.FailedPrecondition,
			"record set %q %s: SetIdentifier is required for weighted routing", rr.Name, rr.Type)
	}

	return validateRecordValues(rr)
}

// sameDNSName reports whether two DNS names are equal, case- and
// trailing-dot-insensitively.
func sameDNSName(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func (h *Handler) listResourceRecordSets(w http.ResponseWriter, r *http.Request, id string) {
	records, err := h.dns.ListRecords(r.Context(), trimZonePrefix(id))
	if err != nil {
		writeErr(w, err)
		return
	}

	// Real Route 53 returns record sets in DNS name order: sorted first by DNS
	// name with the labels reversed (so the zone apex sorts before its
	// subdomains: com.order. < com.order.a.), then by record type, then by
	// SetIdentifier so weighted/latency/failover/geo siblings at the same name+type
	// have a stable total order. This ordering is what the
	// StartRecordName/Type/Identifier continuation walks.
	sort.Slice(records, func(i, j int) bool {
		if c := compareDNSName(records[i].Name, records[j].Name); c != 0 {
			return c < 0
		}

		if records[i].Type != records[j].Type {
			return records[i].Type < records[j].Type
		}

		return records[i].SetID < records[j].SetID
	})

	// StartRecordName (with optional StartRecordType, then StartRecordIdentifier)
	// skips forward to the first record at or after the requested position in that
	// same order. The identifier is what keeps a multi-value group that straddles a
	// page boundary from being re-emitted on the next page.
	start := r.URL.Query().Get("name")
	startType := r.URL.Query().Get("type")
	startID := r.URL.Query().Get("identifier")
	records = recordsFrom(records, start, startType, startID)

	maxItems := parseMaxItems(r.URL.Query().Get("maxitems"))

	resp := listResourceRecordSetsResponse{
		Xmlns:    xmlns,
		MaxItems: int32(maxItems),
	}

	if len(records) > maxItems {
		next := records[maxItems]
		resp.IsTruncated = true
		resp.NextRecordName = next.Name
		resp.NextRecordType = next.Type
		resp.NextRecordIdentifier = next.SetID
		records = records[:maxItems]
	}

	resp.ResourceRecordSets = make([]resourceRecordSetXML, 0, len(records))
	for i := range records {
		resp.ResourceRecordSets = append(resp.ResourceRecordSets, toRecordSetXML(&records[i]))
	}

	wire.WriteXML(w, http.StatusOK, resp)
}

// recordsFrom returns the slice starting at the first record whose
// (name, type, SetIdentifier) triple is at or after (start, startType, startID)
// in reversed-label DNS order. An empty start returns all records. Honoring
// startID is what resumes a same-name+type multi-value group at the exact
// sibling the previous page stopped before, so none is duplicated or skipped.
func recordsFrom(records []dnsdriver.RecordInfo, start, startType, startID string) []dnsdriver.RecordInfo {
	if start == "" {
		return records
	}

	for i := range records {
		if recordAtOrAfter(&records[i], start, startType, startID) {
			return records[i:]
		}
	}

	return nil
}

// recordAtOrAfter reports whether rec is at or after the (start, startType,
// startID) position in ListResourceRecordSets order. An empty startType matches
// from the whole name; an empty startID matches from the first sibling of the
// name+type.
func recordAtOrAfter(rec *dnsdriver.RecordInfo, start, startType, startID string) bool {
	if c := compareDNSName(rec.Name, start); c != 0 {
		return c > 0
	}

	if startType == "" || rec.Type != startType {
		return rec.Type >= startType
	}

	return startID == "" || rec.SetID >= startID
}

// compareDNSName orders two DNS names the way Route 53's ListResourceRecordSets
// does: by the name with its labels reversed (TLD first), compared as a flat
// ASCII string with the dots (including the trailing dot) kept in place. The
// trailing dot matters: a character whose ASCII value is below '.' (0x2e), such
// as '-' (0x2d) or the wildcard '*' (0x2a), sorts a longer label before the
// terminator, so "com.order.api-v2." < "com.order.api." (api-v2 sorts first).
// A per-label compare would wrongly treat "api" as the prefix that wins.
// Comparison is case-insensitive (DNS names are); it returns -1, 0, or 1.
func compareDNSName(a, b string) int {
	return strings.Compare(reversedDotted(a), reversedDotted(b))
}

// reversedDotted lower-cases a DNS name, drops the trailing dot, reverses the
// LABEL order, and rejoins with dots plus a trailing dot, the flat key Route 53
// sorts on: "api-v2.Order.com." → "com.order.api-v2.". Comparing these keys as
// plain strings (dots included) reproduces Route 53's ordering exactly.
func reversedDotted(name string) string {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	if name == "" {
		return "."
	}

	labels := strings.Split(name, ".")
	for i, j := 0, len(labels)-1; i < j; i, j = i+1, j-1 {
		labels[i], labels[j] = labels[j], labels[i]
	}

	return strings.Join(labels, ".") + "."
}

// parseMaxItems reads the maxitems query param, clamping to the fixed page size
// when absent or invalid.
func parseMaxItems(v string) int {
	if v == "" {
		return listMaxItems
	}

	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 || n > listMaxItems {
		return listMaxItems
	}

	return n
}

// ensureTrailingDot returns name as an FQDN (with a trailing dot), the form
// Route 53 stores and returns zone and record names in. An empty name is left
// as-is, and a name that already ends in a dot is unchanged.
func ensureTrailingDot(name string) string {
	if name == "" || strings.HasSuffix(name, ".") {
		return name
	}

	return name + "."
}

// recordConfig builds a driver RecordConfig from a parsed record set element.
func recordConfig(zoneID string, rr *resourceRecordSetXML) dnsdriver.RecordConfig {
	values := make([]string, 0, len(rr.ResourceRecords))
	for _, v := range rr.ResourceRecords {
		values = append(values, v.Value)
	}

	cfg := dnsdriver.RecordConfig{
		ZoneID:           zoneID,
		Name:             rr.Name,
		Type:             rr.Type,
		Values:           values,
		SetID:            rr.SetIdentifier,
		Region:           rr.Region,
		Failover:         rr.Failover,
		HealthCheckID:    rr.HealthCheckId,
		MultiValueAnswer: rr.MultiValueAnswer,
	}

	if rr.TTL != nil {
		cfg.TTL = int(*rr.TTL)
	}

	if rr.Weight != nil {
		w := int(*rr.Weight)
		cfg.Weight = &w
	}

	if rr.GeoLocation != nil {
		cfg.GeoLocation = &dnsdriver.GeoLocation{
			ContinentCode:   rr.GeoLocation.ContinentCode,
			CountryCode:     rr.GeoLocation.CountryCode,
			SubdivisionCode: rr.GeoLocation.SubdivisionCode,
		}
	}

	if rr.AliasTarget != nil {
		cfg.AliasTarget = &dnsdriver.AliasTarget{
			DNSName:              rr.AliasTarget.DNSName,
			HostedZoneID:         rr.AliasTarget.HostedZoneId,
			EvaluateTargetHealth: rr.AliasTarget.EvaluateTargetHealth,
		}
	}

	return cfg
}

// newChangeInfo returns a synthetic INSYNC ChangeInfo for a mutating op. Each
// call gets a distinct change id so two changes are distinguishable (real
// Route 53 assigns a fresh id per change); GetChange reports INSYNC for any id.
func newChangeInfo() changeInfoXML {
	return changeInfoXML{
		Id:          newChangeID(),
		Status:      changeStatusInsync,
		SubmittedAt: time.Now().UTC().Format(time.RFC3339),
	}
}

// cleanMsg returns a cloudemu error's message without the leading canonical
// "Code: " prefix its Error() string carries, so the wire message doesn't leak
// an internal code (e.g. "NotFound:") alongside the AWS error code element.
func cleanMsg(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 {
		return msg[i+2:]
	}

	return msg
}

// decodeXML reads an XML request body into v, writing an InvalidInput error and
// returning false on a decode failure.
func decodeXML(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := xml.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "InvalidInput", "invalid XML: "+err.Error())
		return false
	}

	return true
}

// writeError writes a Route 53 XML error response with the given status.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	wire.WriteXML(w, status, errorResponse{
		Xmlns: xmlns,
		Error: errorXML{Code: code, Message: msg},
	})
}

// invalidDomainNamePrefix marks a zone name the provider rejected. It must
// match the prefix the Route 53 provider puts on that error.
const invalidDomainNamePrefix = "InvalidDomainName: "

// writeInvalidArgument writes a 400 InvalidInput, or InvalidDomainName when the
// provider rejected a zone name.
func writeInvalidArgument(w http.ResponseWriter, err error) {
	msg := cerrors.Message(err)
	if rest, ok := strings.CutPrefix(msg, invalidDomainNamePrefix); ok {
		writeError(w, http.StatusBadRequest, "InvalidDomainName", rest)
		return
	}

	writeError(w, http.StatusBadRequest, "InvalidInput", msg)
}

// writeInvalidChangeBatch writes a 400 InvalidChangeBatch in the shape real
// Route 53 uses, with the reason in Messages.
func writeInvalidChangeBatch(w http.ResponseWriter, msg string) {
	wire.WriteXML(w, http.StatusBadRequest, invalidChangeBatchResponse{
		Xmlns:    xmlns,
		Messages: []string{msg},
	})
}

// writeErr maps a canonical cloudemu error to a Route 53 XML error response.
// It is for zone-level operations (Get/Delete/CreateHostedZone), where a
// missing or duplicate resource is the zone itself.
func writeErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err):
		writeError(w, http.StatusNotFound, "NoSuchHostedZone", cleanMsg(err))
	case cerrors.IsAlreadyExists(err):
		writeError(w, http.StatusConflict, "HostedZoneAlreadyExists", cleanMsg(err))
	case cerrors.IsInvalidArgument(err):
		writeInvalidArgument(w, err)
	case cerrors.IsFailedPrecondition(err):
		writeInvalidChangeBatch(w, cleanMsg(err))
	default:
		writeError(w, http.StatusInternalServerError, "InternalError", cleanMsg(err))
	}
}

// writeChangeErr maps a driver error from a ChangeResourceRecordSets batch. The
// zone is known to exist here, so a missing/duplicate *record* is a bad change
// batch. Real Route 53 returns InvalidChangeBatch (400), not the zone-level
// NoSuchHostedZone/HostedZoneAlreadyExists codes.
func writeChangeErr(w http.ResponseWriter, err error) {
	switch {
	case cerrors.IsNotFound(err), cerrors.IsAlreadyExists(err), cerrors.IsFailedPrecondition(err):
		writeInvalidChangeBatch(w, cleanMsg(err))
	case cerrors.IsInvalidArgument(err):
		writeError(w, http.StatusBadRequest, "InvalidInput", cleanMsg(err))
	default:
		writeError(w, http.StatusInternalServerError, "InternalError", cleanMsg(err))
	}
}
