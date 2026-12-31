package ec2

import (
	"encoding/xml"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/ec2filter"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// timeLayout is the RFC3339 layout EC2 uses for reservation timestamps.
const timeLayout = time.RFC3339

// recurringFrequencyHourly is the RecurringCharge frequency for a per-hour charge.
const recurringFrequencyHourly = "Hourly"

// Reserved Instance describe filter names. filterAvailabilityZone (volume.go)
// and filterState (networking_common.go) are shared with the other EC2 handlers.
const (
	riFilterProductDescription = "product-description"
	riFilterInstanceType       = "instance-type"
	riFilterScope              = "scope"
	riFilterInstanceTenancy    = "instance-tenancy"
	riFilterDuration           = "duration"
	riFilterOfferingClass      = "offering-class"
	riFilterOfferingType       = "offering-type"
	riFilterMarketplace        = "marketplace"
	riFilterClientToken        = "client-token"
)

// routeReservedInstances dispatches the Reserved Instance billing actions. It is
// additive: it claims only RI actions and returns false for everything else, so
// the rest of the EC2 handler is unaffected. A compute driver without the
// capability claims none of them.
func (h *Handler) routeReservedInstances(w http.ResponseWriter, r *http.Request, action string) bool {
	ri, ok := h.compute.(computedriver.ReservedInstances)
	if !ok {
		return false
	}

	switch action {
	case "DescribeReservedInstancesOfferings":
		h.describeReservedInstancesOfferings(w, r, ri)
	case "PurchaseReservedInstancesOffering":
		h.purchaseReservedInstancesOffering(w, r, ri)
	case "DescribeReservedInstances":
		h.describeReservedInstances(w, r, ri)
	case "ModifyReservedInstances":
		h.modifyReservedInstances(w, r, ri)
	case "DescribeReservedInstancesModifications":
		h.describeReservedInstancesModifications(w, r, ri)
	default:
		return false
	}

	return true
}

// riFilter is the parsed DescribeReservedInstances predicate: an explicit id set
// plus attribute filters. A reservation matches when it satisfies every
// populated dimension (AND across dimensions, OR within a value list).
type riFilter struct {
	ids   []string
	attrs []awsquery.Filter
}

// matches reports whether ri satisfies the filter.
func (f riFilter) matches(ri *computedriver.ReservedInstance) bool {
	if len(f.ids) > 0 && !slices.Contains(f.ids, ri.ID) {
		return false
	}

	for _, attr := range f.attrs {
		if !riAttrMatches(ri, attr) {
			return false
		}
	}

	return true
}

// riAttrMatches reports whether ri satisfies one attribute filter. An unknown
// filter name is tolerated (matches), mirroring the permissive real API.
func riAttrMatches(ri *computedriver.ReservedInstance, attr awsquery.Filter) bool {
	var got string

	switch attr.Name {
	case filterAvailabilityZone:
		got = ri.AvailabilityZone
	case riFilterDuration:
		got = strconv.FormatInt(ri.Duration, 10)
	case riFilterProductDescription:
		got = ri.ProductDescription
	case filterState:
		got = ri.State
	case riFilterInstanceType:
		got = ri.InstanceType
	case riFilterScope:
		got = ri.Scope
	case riFilterInstanceTenancy:
		got = ri.InstanceTenancy
	case riFilterOfferingClass:
		got = ri.OfferingClass
	case riFilterOfferingType:
		got = ri.OfferingType
	default:
		return true
	}

	return ec2filter.Match(attr.Values, got)
}

// --- DescribeReservedInstancesOfferings -----------------------------------

func (*Handler) describeReservedInstancesOfferings(w http.ResponseWriter, r *http.Request, ri computedriver.ReservedInstances) {
	offeringIDs := awsquery.ListStrings(r.Form, "ReservedInstancesOfferingId")
	instanceType := r.Form.Get("InstanceType")
	offeringClass := r.Form.Get("OfferingClass")
	offeringType := r.Form.Get("OfferingType")
	filters := awsquery.Filters(r.Form)

	offerings, err := ri.DescribeReservedInstancesOfferings(r.Context())
	if err != nil {
		writeRIErr(w, err)

		return
	}

	out := make([]riOfferingXML, 0, len(offerings))

	for i := range offerings {
		o := &offerings[i]

		if len(offeringIDs) > 0 && !ec2filter.Match(offeringIDs, o.ID) {
			continue
		}

		if !offeringMatches(o, instanceType, offeringClass, offeringType, filters) {
			continue
		}

		out = append(out, toRIOfferingXML(o))
	}

	awsquery.WriteXMLResponse(w, describeRIOfferingsResponse{
		Xmlns:     awsquery.Namespace,
		RequestID: awsquery.RequestID,
		Offerings: out,
	})
}

// offeringMatches applies the DescribeReservedInstancesOfferings scalar
// parameters and Filter.N predicates to one offering.
func offeringMatches(
	o *computedriver.ReservedInstancesOffering, instanceType, offeringClass, offeringType string, filters []awsquery.Filter,
) bool {
	if instanceType != "" && o.InstanceType != instanceType {
		return false
	}

	if offeringClass != "" && o.OfferingClass != offeringClass {
		return false
	}

	if offeringType != "" && o.OfferingType != offeringType {
		return false
	}

	for _, filter := range filters {
		if !offeringAttrMatches(o, filter) {
			return false
		}
	}

	return true
}

func offeringAttrMatches(o *computedriver.ReservedInstancesOffering, filter awsquery.Filter) bool {
	var got string

	switch filter.Name {
	case riFilterInstanceType:
		got = o.InstanceType
	case riFilterProductDescription:
		got = o.ProductDescription
	case filterAvailabilityZone:
		got = o.AvailabilityZone
	case riFilterScope:
		got = o.Scope
	case riFilterMarketplace:
		got = strconv.FormatBool(o.Marketplace)
	default:
		return true
	}

	return ec2filter.Match(filter.Values, got)
}

// --- PurchaseReservedInstancesOffering ------------------------------------

func (*Handler) purchaseReservedInstancesOffering(w http.ResponseWriter, r *http.Request, ri computedriver.ReservedInstances) {
	in := computedriver.PurchaseReservedInstancesOfferingInput{
		OfferingID:    r.Form.Get("ReservedInstancesOfferingId"),
		InstanceCount: parseInt32(r.Form.Get("InstanceCount")),
	}

	if raw := r.Form.Get("LimitPrice.Amount"); raw != "" {
		if amt, err := strconv.ParseFloat(raw, 64); err == nil {
			in.LimitPrice = &amt
		}
	}

	if raw := r.Form.Get("PurchaseTime"); raw != "" {
		if t, err := time.Parse(timeLayout, raw); err == nil {
			in.PurchaseTime = t
		}
	}

	id, err := ri.PurchaseReservedInstancesOffering(r.Context(), in)
	if err != nil {
		writeRIErr(w, err)

		return
	}

	awsquery.WriteXMLResponse(w, purchaseRIResponse{
		Xmlns:               awsquery.Namespace,
		RequestID:           awsquery.RequestID,
		ReservedInstancesID: id,
	})
}

// --- DescribeReservedInstances --------------------------------------------

func (*Handler) describeReservedInstances(w http.ResponseWriter, r *http.Request, ri computedriver.ReservedInstances) {
	f := riFilter{
		ids:   awsquery.ListStrings(r.Form, "ReservedInstancesId"),
		attrs: withScalarFilters(awsquery.Filters(r.Form), r.Form.Get("OfferingClass"), r.Form.Get("OfferingType")),
	}

	reservations, err := ri.DescribeReservedInstances(r.Context())
	if err != nil {
		writeRIErr(w, err)

		return
	}

	out := make([]reservedInstanceXML, 0, len(reservations))

	for i := range reservations {
		if f.matches(&reservations[i]) {
			out = append(out, toReservedInstanceXML(&reservations[i]))
		}
	}

	awsquery.WriteXMLResponse(w, describeRIResponse{
		Xmlns:             awsquery.Namespace,
		RequestID:         awsquery.RequestID,
		ReservedInstances: out,
	})
}

// withScalarFilters folds the OfferingClass/OfferingType scalar parameters into
// the Filter.N set as offering-class/offering-type predicates when supplied, so
// they filter through the one attribute-matching path.
func withScalarFilters(filters []awsquery.Filter, offeringClass, offeringType string) []awsquery.Filter {
	if offeringClass != "" {
		filters = append(filters, awsquery.Filter{Name: riFilterOfferingClass, Values: []string{offeringClass}})
	}

	if offeringType != "" {
		filters = append(filters, awsquery.Filter{Name: riFilterOfferingType, Values: []string{offeringType}})
	}

	return filters
}

// --- ModifyReservedInstances ----------------------------------------------

func (*Handler) modifyReservedInstances(w http.ResponseWriter, r *http.Request, ri computedriver.ReservedInstances) {
	in := computedriver.ModifyReservedInstancesInput{
		ClientToken:          r.Form.Get("ClientToken"),
		ReservedInstancesIDs: awsquery.ListStrings(r.Form, "ReservedInstancesId"),
	}

	for _, idx := range awsquery.CollectIndices(r.Form, "ReservedInstancesConfigurationSetItemType") {
		in.Targets = append(in.Targets, parseTargetConfig(r, idx))
	}

	id, err := ri.ModifyReservedInstances(r.Context(), in)
	if err != nil {
		writeRIErr(w, err)

		return
	}

	awsquery.WriteXMLResponse(w, modifyRIResponse{
		Xmlns:                           awsquery.Namespace,
		RequestID:                       awsquery.RequestID,
		ReservedInstancesModificationID: id,
	})
}

// parseTargetConfig reads one ReservedInstancesConfigurationSetItemType.N group.
func parseTargetConfig(r *http.Request, idx int) computedriver.ReservedInstancesConfiguration {
	base := "ReservedInstancesConfigurationSetItemType." + strconv.Itoa(idx)

	return computedriver.ReservedInstancesConfiguration{
		AvailabilityZone: r.Form.Get(base + ".AvailabilityZone"),
		InstanceType:     r.Form.Get(base + ".InstanceType"),
		Platform:         r.Form.Get(base + ".Platform"),
		Scope:            r.Form.Get(base + ".Scope"),
		InstanceCount:    parseInt32(r.Form.Get(base + ".InstanceCount")),
	}
}

// parseInt32 parses a decimal string to int32, returning 0 on any parse error
// or out-of-range value (the caller treats 0 as "unset").
func parseInt32(s string) int32 {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0
	}

	return int32(n)
}

// --- DescribeReservedInstancesModifications --------------------------------

func (*Handler) describeReservedInstancesModifications(w http.ResponseWriter, r *http.Request, ri computedriver.ReservedInstances) {
	ids := awsquery.ListStrings(r.Form, "ReservedInstancesModificationId")
	clientTokens := filterValues(awsquery.Filters(r.Form), riFilterClientToken)

	mods, err := ri.DescribeReservedInstancesModifications(r.Context(), ids, clientTokens)
	if err != nil {
		writeRIErr(w, err)

		return
	}

	out := make([]riModificationXML, 0, len(mods))
	for i := range mods {
		out = append(out, toRIModificationXML(&mods[i]))
	}

	awsquery.WriteXMLResponse(w, describeRIModificationsResponse{
		Xmlns:         awsquery.Namespace,
		RequestID:     awsquery.RequestID,
		Modifications: out,
	})
}

// filterValues returns the values of the named filter across the filter set.
func filterValues(filters []awsquery.Filter, name string) []string {
	var out []string

	for _, f := range filters {
		if f.Name == name {
			out = append(out, f.Values...)
		}
	}

	return out
}

// writeRIErr maps a store/validation error to the closest EC2 RI error code.
func writeRIErr(w http.ResponseWriter, err error) {
	writeErrWithNotFound(w, err, "InvalidReservedInstancesId.NotFound", "IncorrectReservedInstancesState")
}

// --- XML shapes ------------------------------------------------------------

type recurringChargeXML struct {
	Amount    float64 `xml:"amount"`
	Frequency string  `xml:"frequency"`
}

type pricingDetailXML struct {
	Count int32   `xml:"count"`
	Price float64 `xml:"price"`
}

type riOfferingXML struct {
	ReservedInstancesOfferingID string               `xml:"reservedInstancesOfferingId"`
	InstanceType                string               `xml:"instanceType"`
	AvailabilityZone            string               `xml:"availabilityZone,omitempty"`
	Duration                    int64                `xml:"duration"`
	FixedPrice                  float64              `xml:"fixedPrice"`
	UsagePrice                  float64              `xml:"usagePrice"`
	ProductDescription          string               `xml:"productDescription"`
	InstanceTenancy             string               `xml:"instanceTenancy"`
	CurrencyCode                string               `xml:"currencyCode"`
	OfferingType                string               `xml:"offeringType"`
	OfferingClass               string               `xml:"offeringClass"`
	Scope                       string               `xml:"scope"`
	Marketplace                 bool                 `xml:"marketplace"`
	RecurringCharges            []recurringChargeXML `xml:"recurringCharges>item,omitempty"`
	PricingDetails              []pricingDetailXML   `xml:"pricingDetailsSet>item,omitempty"`
}

type describeRIOfferingsResponse struct {
	XMLName   xml.Name        `xml:"DescribeReservedInstancesOfferingsResponse"`
	Xmlns     string          `xml:"xmlns,attr"`
	RequestID string          `xml:"requestId"`
	Offerings []riOfferingXML `xml:"reservedInstancesOfferingsSet>item"`
}

type purchaseRIResponse struct {
	XMLName             xml.Name `xml:"PurchaseReservedInstancesOfferingResponse"`
	Xmlns               string   `xml:"xmlns,attr"`
	RequestID           string   `xml:"requestId"`
	ReservedInstancesID string   `xml:"reservedInstancesId"`
}

type reservedInstanceXML struct {
	ReservedInstancesID string               `xml:"reservedInstancesId"`
	InstanceType        string               `xml:"instanceType"`
	AvailabilityZone    string               `xml:"availabilityZone,omitempty"`
	Start               string               `xml:"start"`
	End                 string               `xml:"end"`
	Duration            int64                `xml:"duration"`
	UsagePrice          float64              `xml:"usagePrice"`
	FixedPrice          float64              `xml:"fixedPrice"`
	InstanceCount       int32                `xml:"instanceCount"`
	ProductDescription  string               `xml:"productDescription"`
	State               string               `xml:"state"`
	InstanceTenancy     string               `xml:"instanceTenancy"`
	CurrencyCode        string               `xml:"currencyCode"`
	OfferingType        string               `xml:"offeringType"`
	OfferingClass       string               `xml:"offeringClass"`
	Scope               string               `xml:"scope"`
	RecurringCharges    []recurringChargeXML `xml:"recurringCharges>item,omitempty"`
	Tags                []tagItem            `xml:"tagSet>item,omitempty"`
}

type describeRIResponse struct {
	XMLName           xml.Name              `xml:"DescribeReservedInstancesResponse"`
	Xmlns             string                `xml:"xmlns,attr"`
	RequestID         string                `xml:"requestId"`
	ReservedInstances []reservedInstanceXML `xml:"reservedInstancesSet>item"`
}

type modifyRIResponse struct {
	XMLName                         xml.Name `xml:"ModifyReservedInstancesResponse"`
	Xmlns                           string   `xml:"xmlns,attr"`
	RequestID                       string   `xml:"requestId"`
	ReservedInstancesModificationID string   `xml:"reservedInstancesModificationId"`
}

type modificationResultXML struct {
	ReservedInstancesID string `xml:"reservedInstancesId,omitempty"`
	AvailabilityZone    string `xml:"targetConfiguration>availabilityZone,omitempty"`
	InstanceCount       int32  `xml:"targetConfiguration>instanceCount"`
	InstanceType        string `xml:"targetConfiguration>instanceType,omitempty"`
	Platform            string `xml:"targetConfiguration>platform,omitempty"`
	Scope               string `xml:"targetConfiguration>scope,omitempty"`
}

type riModificationXML struct {
	ReservedInstancesModificationID string                  `xml:"reservedInstancesModificationId"`
	ClientToken                     string                  `xml:"clientToken,omitempty"`
	Status                          string                  `xml:"status"`
	CreateDate                      string                  `xml:"createDate"`
	UpdateDate                      string                  `xml:"updateDate"`
	EffectiveDate                   string                  `xml:"effectiveDate"`
	ReservedInstancesIDs            []string                `xml:"reservedInstancesSet>item>reservedInstancesId"`
	ModificationResults             []modificationResultXML `xml:"modificationResultSet>item"`
}

type describeRIModificationsResponse struct {
	XMLName       xml.Name            `xml:"DescribeReservedInstancesModificationsResponse"`
	Xmlns         string              `xml:"xmlns,attr"`
	RequestID     string              `xml:"requestId"`
	Modifications []riModificationXML `xml:"reservedInstancesModificationsSet>item"`
}

// --- converters ------------------------------------------------------------

func toRIOfferingXML(o *computedriver.ReservedInstancesOffering) riOfferingXML {
	out := riOfferingXML{
		ReservedInstancesOfferingID: o.ID,
		InstanceType:                o.InstanceType,
		AvailabilityZone:            o.AvailabilityZone,
		Duration:                    o.Duration,
		FixedPrice:                  o.FixedPrice,
		UsagePrice:                  o.UsagePrice,
		ProductDescription:          o.ProductDescription,
		InstanceTenancy:             o.InstanceTenancy,
		CurrencyCode:                o.CurrencyCode,
		OfferingType:                o.OfferingType,
		OfferingClass:               o.OfferingClass,
		Scope:                       o.Scope,
		Marketplace:                 o.Marketplace,
	}

	if o.RecurringHourly > 0 {
		out.RecurringCharges = []recurringChargeXML{{Amount: o.RecurringHourly, Frequency: recurringFrequencyHourly}}
	}

	for _, t := range o.PricingTiers {
		out.PricingDetails = append(out.PricingDetails, pricingDetailXML{Count: t.Count, Price: t.Price})
	}

	return out
}

func toReservedInstanceXML(ri *computedriver.ReservedInstance) reservedInstanceXML {
	out := reservedInstanceXML{
		ReservedInstancesID: ri.ID,
		InstanceType:        ri.InstanceType,
		AvailabilityZone:    ri.AvailabilityZone,
		Start:               ri.Start.Format(timeLayout),
		End:                 ri.End.Format(timeLayout),
		Duration:            ri.Duration,
		UsagePrice:          ri.UsagePrice,
		FixedPrice:          ri.FixedPrice,
		InstanceCount:       ri.InstanceCount,
		ProductDescription:  ri.ProductDescription,
		State:               ri.State,
		InstanceTenancy:     ri.InstanceTenancy,
		CurrencyCode:        ri.CurrencyCode,
		OfferingType:        ri.OfferingType,
		OfferingClass:       ri.OfferingClass,
		Scope:               ri.Scope,
	}

	if ri.RecurringHourly > 0 {
		out.RecurringCharges = []recurringChargeXML{{Amount: ri.RecurringHourly, Frequency: recurringFrequencyHourly}}
	}

	for k, v := range ri.Tags {
		out.Tags = append(out.Tags, tagItem{Key: k, Value: v})
	}

	return out
}

func toRIModificationXML(m *computedriver.ReservedInstancesModification) riModificationXML {
	out := riModificationXML{
		ReservedInstancesModificationID: m.ID,
		ClientToken:                     m.ClientToken,
		Status:                          m.Status,
		CreateDate:                      m.CreateDate.Format(timeLayout),
		UpdateDate:                      m.UpdateDate.Format(timeLayout),
		EffectiveDate:                   m.EffectiveDate.Format(timeLayout),
		ReservedInstancesIDs:            m.SourceIDs,
	}

	for _, res := range m.Results {
		out.ModificationResults = append(out.ModificationResults, modificationResultXML{
			ReservedInstancesID: res.ReservedInstancesID,
			AvailabilityZone:    res.AvailabilityZone,
			InstanceCount:       res.InstanceCount,
			InstanceType:        res.InstanceType,
			Platform:            res.Platform,
			Scope:               res.Scope,
		})
	}

	return out
}
