package rds

import (
	"encoding/xml"
	"net/http"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const maintenanceTimeFormat = "2006-01-02T15:04:05Z"

type pendingMaintenanceActionXML struct {
	Action               string `xml:"Action,omitempty"`
	AutoAppliedAfterDate string `xml:"AutoAppliedAfterDate,omitempty"`
	CurrentApplyDate     string `xml:"CurrentApplyDate,omitempty"`
	Description          string `xml:"Description,omitempty"`
	ForcedApplyDate      string `xml:"ForcedApplyDate,omitempty"`
	OptInStatus          string `xml:"OptInStatus,omitempty"`
}

type pendingMaintResourceXML struct {
	ResourceIdentifier              string                        `xml:"ResourceIdentifier,omitempty"`
	PendingMaintenanceActionDetails []pendingMaintenanceActionXML `xml:"PendingMaintenanceActionDetails>PendingMaintenanceAction,omitempty"`
}

type describePendingMaintenanceActionsResult struct {
	Marker                    string                    `xml:"Marker,omitempty"`
	PendingMaintenanceActions []pendingMaintResourceXML `xml:"PendingMaintenanceActions>ResourcePendingMaintenanceActions,omitempty"`
}

type describePendingMaintenanceActionsResponse struct {
	XMLName  xml.Name                                `xml:"DescribePendingMaintenanceActionsResponse"`
	Xmlns    string                                  `xml:"xmlns,attr"`
	Result   describePendingMaintenanceActionsResult `xml:"DescribePendingMaintenanceActionsResult"`
	Metadata responseMetadata                        `xml:"ResponseMetadata"`
}

type applyPendingMaintenanceActionResult struct {
	ResourcePendingMaintenanceActions *pendingMaintResourceXML `xml:"ResourcePendingMaintenanceActions,omitempty"`
}

type applyPendingMaintenanceActionResponse struct {
	XMLName  xml.Name                            `xml:"ApplyPendingMaintenanceActionResponse"`
	Xmlns    string                              `xml:"xmlns,attr"`
	Result   applyPendingMaintenanceActionResult `xml:"ApplyPendingMaintenanceActionResult"`
	Metadata responseMetadata                    `xml:"ResponseMetadata"`
}

func (h *Handler) pendingMaintenanceCap() (rdsdriver.PendingMaintenanceActions, bool) {
	c, ok := h.db.(rdsdriver.PendingMaintenanceActions)

	return c, ok
}

func formatOptionalTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}

	return t.UTC().Format(maintenanceTimeFormat)
}

func toResourcePendingMaintenanceXML(
	item *rdsdriver.ResourcePendingMaintenanceActions,
) pendingMaintResourceXML {
	details := make([]pendingMaintenanceActionXML, 0, len(item.PendingMaintenanceActionDetails))

	for i := range item.PendingMaintenanceActionDetails {
		d := &item.PendingMaintenanceActionDetails[i]
		details = append(details, pendingMaintenanceActionXML{
			Action:               d.Action,
			AutoAppliedAfterDate: formatOptionalTime(d.AutoAppliedAfterDate),
			CurrentApplyDate:     formatOptionalTime(d.CurrentApplyDate),
			Description:          d.Description,
			ForcedApplyDate:      formatOptionalTime(d.ForcedApplyDate),
			OptInStatus:          d.OptInStatus,
		})
	}

	return pendingMaintResourceXML{
		ResourceIdentifier:              item.ResourceIdentifier,
		PendingMaintenanceActionDetails: details,
	}
}

func (h *Handler) describePendingMaintenanceActions(w http.ResponseWriter, r *http.Request) {
	store, ok := h.pendingMaintenanceCap()
	if !ok {
		writeUnsupported(w, "pending maintenance actions")
		return
	}

	items, err := store.DescribePendingMaintenanceActions(r.Context(), rdsdriver.DescribePendingMaintenanceActionsInput{
		ResourceIdentifier: r.Form.Get("ResourceIdentifier"),
		Filters:            parseInstanceFilters(r.Form),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	page, paged := paginateRDS(w, r, items,
		func(item *rdsdriver.ResourcePendingMaintenanceActions) string { return item.ResourceIdentifier })
	if !paged {
		return
	}

	out := make([]pendingMaintResourceXML, 0, len(page.Items))

	for i := range page.Items {
		out = append(out, toResourcePendingMaintenanceXML(&page.Items[i]))
	}

	awsquery.WriteXMLResponse(w, describePendingMaintenanceActionsResponse{
		Xmlns: Namespace,
		Result: describePendingMaintenanceActionsResult{
			Marker:                    page.NextPageToken,
			PendingMaintenanceActions: out,
		},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) applyPendingMaintenanceAction(w http.ResponseWriter, r *http.Request) {
	store, ok := h.pendingMaintenanceCap()
	if !ok {
		writeUnsupported(w, "pending maintenance actions")
		return
	}

	res, err := store.ApplyPendingMaintenanceAction(r.Context(), rdsdriver.ApplyPendingMaintenanceActionInput{
		ResourceIdentifier: r.Form.Get("ResourceIdentifier"),
		ApplyAction:        r.Form.Get("ApplyAction"),
		OptInType:          r.Form.Get("OptInType"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	mapped := toResourcePendingMaintenanceXML(res)

	awsquery.WriteXMLResponse(w, applyPendingMaintenanceActionResponse{
		Xmlns:    Namespace,
		Result:   applyPendingMaintenanceActionResult{ResourcePendingMaintenanceActions: &mapped},
		Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
