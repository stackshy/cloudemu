package cloudfront

import (
	"encoding/xml"
	"net/http"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire"
	cfdriver "github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// oacPrefix roots every CloudFront origin access control REST URL.
const oacPrefix = "/2020-05-31/origin-access-control"

// oacConfigXML is the <OriginAccessControlConfig> shape, shared by request
// decode and response encode.
type oacConfigXML struct {
	Name                          string `xml:"Name"`
	Description                   string `xml:"Description"`
	SigningProtocol               string `xml:"SigningProtocol"`
	SigningBehavior               string `xml:"SigningBehavior"`
	OriginAccessControlOriginType string `xml:"OriginAccessControlOriginType"`
}

// oacConfigRequest decodes an inbound <OriginAccessControlConfig>.
type oacConfigRequest struct {
	XMLName xml.Name `xml:"OriginAccessControlConfig"`
	oacConfigXML
}

// oacConfigResponse is the <OriginAccessControlConfig> response
// (GetOriginAccessControlConfig).
type oacConfigResponse struct {
	XMLName xml.Name `xml:"OriginAccessControlConfig"`
	Xmlns   string   `xml:"xmlns,attr"`
	oacConfigXML
}

// oacXML is the <OriginAccessControl> response.
type oacXML struct {
	XMLName xml.Name     `xml:"OriginAccessControl"`
	Xmlns   string       `xml:"xmlns,attr"`
	ID      string       `xml:"Id"`
	Config  oacConfigXML `xml:"OriginAccessControlConfig"`
}

// oacSummaryXML is an <OriginAccessControlSummary> list entry.
type oacSummaryXML struct {
	ID                            string `xml:"Id"`
	Description                   string `xml:"Description"`
	Name                          string `xml:"Name"`
	SigningProtocol               string `xml:"SigningProtocol"`
	SigningBehavior               string `xml:"SigningBehavior"`
	OriginAccessControlOriginType string `xml:"OriginAccessControlOriginType"`
}

// oacListResponse is the <OriginAccessControlList> response.
type oacListResponse struct {
	XMLName     xml.Name        `xml:"OriginAccessControlList"`
	Xmlns       string          `xml:"xmlns,attr"`
	Marker      string          `xml:"Marker"`
	NextMarker  string          `xml:"NextMarker,omitempty"`
	MaxItems    int             `xml:"MaxItems"`
	IsTruncated bool            `xml:"IsTruncated"`
	Quantity    int             `xml:"Quantity"`
	Items       []oacSummaryXML `xml:"Items>OriginAccessControlSummary"`
}

func (c *oacConfigXML) toDriver() *cfdriver.OriginAccessControlConfig {
	return &cfdriver.OriginAccessControlConfig{
		Name:            c.Name,
		Description:     c.Description,
		SigningProtocol: c.SigningProtocol,
		SigningBehavior: c.SigningBehavior,
		OriginType:      c.OriginAccessControlOriginType,
	}
}

func toOACConfigXML(c *cfdriver.OriginAccessControlConfig) oacConfigXML {
	return oacConfigXML{
		Name:                          c.Name,
		Description:                   c.Description,
		SigningProtocol:               c.SigningProtocol,
		SigningBehavior:               c.SigningBehavior,
		OriginAccessControlOriginType: c.OriginType,
	}
}

func toOACXML(o *cfdriver.OriginAccessControl) oacXML {
	return oacXML{Xmlns: xmlns, ID: o.ID, Config: toOACConfigXML(&o.Config)}
}

func (h *Handler) createOriginAccessControl(w http.ResponseWriter, r *http.Request) {
	var req oacConfigRequest
	if !decodeXML(w, r, &req) {
		return
	}

	oac, err := h.cf.CreateOriginAccessControl(r.Context(), req.toDriver())
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", oac.ETag)
	w.Header().Set("Location", oacPrefix+"/"+oac.ID)
	wire.WriteXML(w, http.StatusCreated, toOACXML(oac))
}

func (h *Handler) getOriginAccessControl(w http.ResponseWriter, r *http.Request, id string) {
	oac, err := h.cf.GetOriginAccessControl(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", oac.ETag)
	wire.WriteXML(w, http.StatusOK, toOACXML(oac))
}

func (h *Handler) getOriginAccessControlConfig(w http.ResponseWriter, r *http.Request, id string) {
	oac, err := h.cf.GetOriginAccessControl(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", oac.ETag)
	wire.WriteXML(w, http.StatusOK, oacConfigResponse{Xmlns: xmlns, oacConfigXML: toOACConfigXML(&oac.Config)})
}

func (h *Handler) updateOriginAccessControl(w http.ResponseWriter, r *http.Request, id string) {
	var req oacConfigRequest
	if !decodeXML(w, r, &req) {
		return
	}

	oac, err := h.cf.UpdateOriginAccessControl(r.Context(), id, ifMatch(r), req.toDriver())
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("ETag", oac.ETag)
	wire.WriteXML(w, http.StatusOK, toOACXML(oac))
}

func (h *Handler) deleteOriginAccessControl(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.cf.DeleteOriginAccessControl(r.Context(), id, ifMatch(r)); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listOriginAccessControls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	maxItems := listMaxItems

	if v := q.Get("MaxItems"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, cerrors.New(cerrors.InvalidArgument, "MaxItems must be an integer"))
			return
		}

		maxItems = min(n, listMaxItems)
	}

	marker := q.Get("Marker")

	items, next, err := h.cf.ListOriginAccessControls(r.Context(), marker, maxItems)
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := oacListResponse{
		Xmlns:       xmlns,
		Marker:      marker,
		NextMarker:  next,
		MaxItems:    maxItems,
		IsTruncated: next != "",
		Quantity:    len(items),
		Items:       make([]oacSummaryXML, 0, len(items)),
	}

	for i := range items {
		c := &items[i].Config
		resp.Items = append(resp.Items, oacSummaryXML{
			ID:                            items[i].ID,
			Description:                   c.Description,
			Name:                          c.Name,
			SigningProtocol:               c.SigningProtocol,
			SigningBehavior:               c.SigningBehavior,
			OriginAccessControlOriginType: c.OriginType,
		})
	}

	wire.WriteXML(w, http.StatusOK, resp)
}
