package clouddns

import (
	"net/http"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	dnsdriver "github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	kindOperationsList = "dns#managedZoneOperationsListResponse"
	kindDNSKey         = "dns#dnsKey"
	kindDNSKeysList    = "dns#dnsKeysListResponse"
	kindDNSKeyDigest   = "dns#dnsKeyDigest"

	opTypeInsert = "insert"
	opTypeUpdate = "update"
	opUser       = "cloudemu"
)

type zoneContextJSON struct {
	OldValue *managedZoneJSON `json:"oldValue,omitempty"`
	NewValue *managedZoneJSON `json:"newValue,omitempty"`
}

type operationsListResponse struct {
	Kind          string          `json:"kind"`
	Operations    []operationJSON `json:"operations"`
	NextPageToken string          `json:"nextPageToken,omitempty"`
}

func zonePtr(z *dnsdriver.ZoneInfo) *managedZoneJSON {
	if z == nil {
		return nil
	}

	j := toManagedZoneJSON(z)

	return &j
}

func operationToJSON(op *dnsdriver.ZoneOperation) operationJSON {
	return operationJSON{
		Kind: kindOperation, ID: op.ID, StartTime: op.StartTime, Status: operationStatusDone, Type: op.Type, User: op.User,
		ZoneContext: &zoneContextJSON{OldValue: zonePtr(op.OldZone), NewValue: zonePtr(op.NewZone)},
	}
}

// recordZoneOp logs a zone mutation and returns its Operation. Drivers without
// the GCP extras fall back to an unrecorded operation numbered by the handler.
func (h *Handler) recordZoneOp(r *http.Request, zone, opType string, oldZ, newZ *dnsdriver.ZoneInfo) operationJSON {
	op := dnsdriver.ZoneOperation{
		Type: opType, User: opUser, StartTime: time.Now().UTC().Format(time.RFC3339), OldZone: oldZ, NewZone: newZ,
	}

	if x, ok := h.dns.(dnsdriver.GCPExtras); ok {
		if rec, err := x.RecordZoneOperation(r.Context(), zone, &op); err == nil {
			return operationToJSON(rec)
		}
	}

	op.ID = formatSeq(h.opSeq.Add(1))

	return operationToJSON(&op)
}

func (h *Handler) serveZoneOperations(w http.ResponseWriter, r *http.Request, rt *route) {
	x, ok := h.extras(w)
	if !ok {
		return
	}

	if r.Method != http.MethodGet {
		writeUnsupported(w)
		return
	}

	id, err := h.resolveZoneID(r.Context(), rt.project, rt.zone)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if rt.changeID != "" {
		op, gerr := x.GetZoneOperation(r.Context(), id, rt.changeID)
		if gerr != nil {
			gcprest.WriteCErr(w, gerr)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, operationToJSON(op))

		return
	}

	all, err := x.ListZoneOperations(r.Context(), id)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writePage(w, r, all, operationToJSON, func(out []operationJSON, next string) {
		gcprest.WriteJSON(w, http.StatusOK, operationsListResponse{Kind: kindOperationsList, Operations: out, NextPageToken: next})
	})
}

func formatSeq(n uint64) string { return strconv.FormatUint(n, 10) }
