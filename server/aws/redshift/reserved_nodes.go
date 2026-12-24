package redshift

import (
	"context"
	"encoding/xml"
	"net/http"

	redshiftprovider "github.com/stackshy/cloudemu/v2/providers/aws/redshift"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

const (
	currencyUSD         = "USD"
	reservedTypeRegular = "Regular"
	chargeHourly        = "Hourly"
)

// reservedNodeManager is the AWS-only reserved node surface.
type reservedNodeManager interface {
	DescribeReservedNodeOfferings(ctx context.Context, id string) ([]redshiftprovider.ReservedNodeOffering, error)
	DescribeReservedNodes(ctx context.Context, id string) ([]redshiftprovider.ReservedNode, error)
	PurchaseReservedNodeOffering(ctx context.Context, offeringID string, count int) (*redshiftprovider.ReservedNode, error)
}

type recurringChargeXML struct {
	Amount    float64 `xml:"RecurringChargeAmount"`
	Frequency string  `xml:"RecurringChargeFrequency"`
}

type reservedOfferingXML struct {
	ReservedNodeOfferingID   string               `xml:"ReservedNodeOfferingId"`
	ReservedNodeOfferingType string               `xml:"ReservedNodeOfferingType"`
	NodeType                 string               `xml:"NodeType"`
	OfferingType             string               `xml:"OfferingType"`
	Duration                 int                  `xml:"Duration"`
	FixedPrice               float64              `xml:"FixedPrice"`
	UsagePrice               float64              `xml:"UsagePrice"`
	CurrencyCode             string               `xml:"CurrencyCode"`
	RecurringCharges         []recurringChargeXML `xml:"RecurringCharges>RecurringCharge"`
}

// reservedNodeXML has the offering's elements next to its own, as AWS does.
type reservedNodeXML struct {
	ReservedNodeID string `xml:"ReservedNodeId"`
	NodeCount      int    `xml:"NodeCount"`
	StartTime      string `xml:"StartTime"`
	State          string `xml:"State"`
	reservedOfferingXML
}

type describeReservedOfferingsResponse struct {
	XMLName   xml.Name              `xml:"DescribeReservedNodeOfferingsResponse"`
	Xmlns     string                `xml:"xmlns,attr"`
	Offerings []reservedOfferingXML `xml:"DescribeReservedNodeOfferingsResult>ReservedNodeOfferings>ReservedNodeOffering"`
	Marker    string                `xml:"DescribeReservedNodeOfferingsResult>Marker,omitempty"`
	Metadata  responseMetadata      `xml:"ResponseMetadata"`
}

type describeReservedNodesResponse struct {
	XMLName  xml.Name          `xml:"DescribeReservedNodesResponse"`
	Xmlns    string            `xml:"xmlns,attr"`
	Nodes    []reservedNodeXML `xml:"DescribeReservedNodesResult>ReservedNodes>ReservedNode"`
	Marker   string            `xml:"DescribeReservedNodesResult>Marker,omitempty"`
	Metadata responseMetadata  `xml:"ResponseMetadata"`
}

type purchaseReservedNodeResponse struct {
	XMLName  xml.Name         `xml:"PurchaseReservedNodeOfferingResponse"`
	Xmlns    string           `xml:"xmlns,attr"`
	Node     reservedNodeXML  `xml:"PurchaseReservedNodeOfferingResult>ReservedNode"`
	Metadata responseMetadata `xml:"ResponseMetadata"`
}

func toReservedOfferingXML(o *redshiftprovider.ReservedNodeOffering) reservedOfferingXML {
	out := reservedOfferingXML{
		ReservedNodeOfferingID:   o.ID,
		ReservedNodeOfferingType: reservedTypeRegular,
		NodeType:                 o.NodeType,
		OfferingType:             o.OfferingType,
		Duration:                 o.Duration,
		FixedPrice:               o.FixedPrice,
		CurrencyCode:             currencyUSD,
	}

	if o.HourlyPrice > 0 {
		out.RecurringCharges = []recurringChargeXML{{Amount: o.HourlyPrice, Frequency: chargeHourly}}
	}

	return out
}

func toReservedNodeXML(n *redshiftprovider.ReservedNode) reservedNodeXML {
	return reservedNodeXML{
		ReservedNodeID:      n.ID,
		NodeCount:           n.NodeCount,
		StartTime:           n.StartTime.UTC().Format(timeLayout),
		State:               n.State,
		reservedOfferingXML: toReservedOfferingXML(&n.Offering),
	}
}

// listReserved fetches the rows named by the idParam parameter, or all of them,
// and renders one page. It writes any error itself and then returns false.
func listReserved[T, X any](
	h *Handler, w http.ResponseWriter, r *http.Request, idParam string,
	fetch func(reservedNodeManager, context.Context, string) ([]T, error), key func(T) string, render func(*T) X,
) (out []X, marker string, ok bool) {
	mgr, ok := h.db.(reservedNodeManager)
	if !ok {
		writeUnsupported(w, r)
		return nil, "", false
	}

	items, err := fetch(mgr, r.Context(), r.Form.Get(idParam))
	if err != nil {
		writeErr(w, err)
		return nil, "", false
	}

	return renderPage(w, r, items, key, render)
}

func (h *Handler) describeReservedNodeOfferings(w http.ResponseWriter, r *http.Request) {
	out, marker, ok := listReserved(h, w, r, "ReservedNodeOfferingId", reservedNodeManager.DescribeReservedNodeOfferings,
		func(o redshiftprovider.ReservedNodeOffering) string { return o.ID }, toReservedOfferingXML)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, describeReservedOfferingsResponse{
		Xmlns: Namespace, Offerings: out, Marker: marker, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) describeReservedNodes(w http.ResponseWriter, r *http.Request) {
	out, marker, ok := listReserved(h, w, r, "ReservedNodeId", reservedNodeManager.DescribeReservedNodes,
		func(n redshiftprovider.ReservedNode) string { return n.ID }, toReservedNodeXML)
	if !ok {
		return
	}

	awsquery.WriteXMLResponse(w, describeReservedNodesResponse{
		Xmlns: Namespace, Nodes: out, Marker: marker, Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}

func (h *Handler) purchaseReservedNodeOffering(w http.ResponseWriter, r *http.Request) {
	mgr, ok := h.db.(reservedNodeManager)
	if !ok {
		writeUnsupported(w, r)
		return
	}

	// NodeCount defaults to one node.
	count := 1
	if n := optionalFormInt(r.Form, "NodeCount"); n != nil {
		count = *n
	}

	node, err := mgr.PurchaseReservedNodeOffering(r.Context(), r.Form.Get("ReservedNodeOfferingId"), count)
	if err != nil {
		writeErr(w, err)
		return
	}

	awsquery.WriteXMLResponse(w, purchaseReservedNodeResponse{
		Xmlns: Namespace, Node: toReservedNodeXML(node), Metadata: responseMetadata{RequestID: awsquery.RequestID},
	})
}
