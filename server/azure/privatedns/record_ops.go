package privatedns

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
	pddriver "github.com/stackshy/cloudemu/v2/services/privatedns/driver"
)

// createOrUpdateRecord handles PUT .../privateDnsZones/{zone}/{type}/{name}. The
// whole record set arrives in one body and fully REPLACES the stored state.
// RecordSets.CreateOrUpdate returns the provisioned body: 201 on create, 200 on
// update.
func (h *Handler) createOrUpdateRecord(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body recordJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	rs := buildRecord(&body)

	if r.Header.Get(headerIfNoneMatch) == "*" {
		stored, err := h.pdns.CreateRecordSetIfAbsent(
			r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName, rs)
		if err != nil {
			writeRecordErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusCreated, toRecordJSON(rp, stored))

		return
	}

	stored, created, err := h.pdns.CreateOrUpdateRecordSet(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName, rs)
	if err != nil {
		writeRecordErr(w, err)
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}

	azurearm.WriteJSON(w, status, toRecordJSON(rp, stored))
}

func (h *Handler) getRecord(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	stored, err := h.pdns.GetRecordSet(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toRecordJSON(rp, stored))
}

// updateRecord handles PATCH .../privateDnsZones/{zone}/{type}/{name}
// (RecordSets.Update), updating only the fields named in the request.
func (h *Handler) updateRecord(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	var body recordJSON
	if !azurearm.DecodeJSON(w, r, &body) {
		return
	}

	upd := pddriver.RecordSetUpdate{
		TTL:        extractTTL(body.Properties),
		RecordData: stripKeys(body.Properties, ttlKey, fqdnKey, isAutoRegisteredKey, provisioningKey),
	}

	updated, err := h.pdns.UpdateRecordSet(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName, upd)
	if err != nil {
		writeRecordErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toRecordJSON(rp, updated))
}

// deleteRecord removes the record set.
func (h *Handler) deleteRecord(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if derr := h.pdns.DeleteRecordSet(
		r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource, rp.SubResourceName); derr != nil {
		azurearm.WriteCErr(w, derr)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) listRecordsByType(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	stored, err := h.pdns.ListRecordSetsByType(r.Context(), rp.ResourceGroup, rp.ResourceName, rp.SubResource)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeRecordList(w, r, rp, stored)
}

func (h *Handler) listRecordsAll(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	stored, err := h.pdns.ListRecordSets(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	h.writeRecordList(w, r, rp, stored)
}

// writeRecordList renders a record-set list envelope, stamping each record's
// per-type URL segment and name.
func (*Handler) writeRecordList(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath,
	stored []pddriver.RecordSet,
) {
	all := make([]recordJSON, 0, len(stored))

	for i := range stored {
		scope := *rp
		scope.SubResource = stored[i].RecordType
		scope.SubResourceName = stored[i].Name
		all = append(all, toRecordJSON(&scope, &stored[i]))
	}

	page, next := azurearm.Paginate(r, all, azurearm.DefaultPageSize)
	azurearm.WriteJSON(w, http.StatusOK, recordListResult{Value: page, NextLink: next})
}

// buildRecord maps the ARM request body to the native model: ttl is extracted as
// an int64 so it serializes as an integer, and every other property except the
// computed read-only ones (fqdn, isAutoRegistered, provisioningState) rides
// through verbatim in RecordData.
func buildRecord(body *recordJSON) pddriver.RecordSet {
	return pddriver.RecordSet{
		TTL:        extractTTL(body.Properties),
		RecordData: stripKeys(body.Properties, ttlKey, fqdnKey, isAutoRegisteredKey, provisioningKey),
	}
}

// toRecordJSON reconstructs the ARM record-set body, stamping the id/etag and
// injecting the modeled ttl plus the computed fqdn (trailing dot) and
// isAutoRegistered=false. The record-type arrays ride through from RecordData.
func toRecordJSON(rp *azurearm.ResourcePath, rs *pddriver.RecordSet) recordJSON {
	recordType := strings.ToUpper(rp.SubResource)
	zoneID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typePrivateZones, rp.ResourceName)
	id := zoneID + "/" + recordType + "/" + rp.SubResourceName

	const injected = 3

	props := make(map[string]any, len(rs.RecordData)+injected)
	for k, v := range rs.RecordData {
		props[k] = v
	}

	if rs.TTL != nil {
		props[ttlKey] = *rs.TTL
	}

	props[fqdnKey] = recordFQDN(rp.SubResourceName, rp.ResourceName)
	props[isAutoRegisteredKey] = false

	return recordJSON{
		ID:         id,
		Name:       rp.SubResourceName,
		Type:       recordResourceType + recordType,
		Etag:       azurearm.ETag(id),
		Properties: props,
	}
}

// writeRecordErr writes a record set write error. A bad A or AAAA value is the
// 400 BadRequest real Azure returns. Anything else maps as usual.
func writeRecordErr(w http.ResponseWriter, err error) {
	if cerrors.ReasonOf(err) == dnsdriver.ReasonInvalidAddress {
		azurearm.WriteCErr(w, wire.WithReason(err, azurearm.ReasonBadRequest))
		return
	}

	azurearm.WriteCErr(w, err)
}
