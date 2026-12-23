package redshift

import (
	"context"
	"fmt"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
)

const (
	oneYearSeconds   = 31536000
	threeYearSeconds = 94608000

	offeringNoUpfront      = "No Upfront"
	offeringPartialUpfront = "Partial Upfront"
	offeringAllUpfront     = "All Upfront"

	reservedNodeActive  = "active"
	reservedNodeRetired = "retired"
)

// ReservedNodeOffering is a reserved node plan that can be bought. Prices are
// in US dollars.
type ReservedNodeOffering struct {
	ID       string
	NodeType string
	// Duration is the length of the plan in seconds.
	Duration     int
	OfferingType string
	FixedPrice   float64
	// HourlyPrice is the recurring charge. Zero for an all-upfront plan.
	HourlyPrice float64
}

// ReservedNode is a purchased reserved node plan.
type ReservedNode struct {
	ID        string
	Offering  ReservedNodeOffering
	NodeCount int
	StartTime time.Time
	// State is worked out on read: active, or retired once the plan has ended.
	State string `json:"-"`
}

type offeringPrice struct {
	nodeType     string
	duration     int
	offeringType string
	fixed        float64
	hourly       float64
}

// reservedPrices are the us-east-1 reserved node prices from the public AWS
// price list for Amazon Redshift, published 2026-12-11. Every region reports
// them.
//
//nolint:gochecknoglobals // static lookup table
var reservedPrices = []offeringPrice{
	{nodeRGLarge, oneYearSeconds, offeringNoUpfront, 0, 0.26607},
	{nodeRGLarge, oneYearSeconds, offeringPartialUpfront, 1115.8, 0.1274},
	{nodeRGLarge, oneYearSeconds, offeringAllUpfront, 2198.7, 0},
	{nodeRGLarge, threeYearSeconds, offeringNoUpfront, 0, 0.16538},
	{nodeRGLarge, threeYearSeconds, offeringPartialUpfront, 1973.3, 0.07508},
	{nodeRGLarge, threeYearSeconds, offeringAllUpfront, 3743.6, 0},
	{nodeRGXL, oneYearSeconds, offeringNoUpfront, 0, 0.53214},
	{nodeRGXL, oneYearSeconds, offeringPartialUpfront, 2230.9, 0.25467},
	{nodeRGXL, oneYearSeconds, offeringAllUpfront, 4395.3, 0},
	{nodeRGXL, threeYearSeconds, offeringNoUpfront, 0, 0.33075},
	{nodeRGXL, threeYearSeconds, offeringPartialUpfront, 3945.9, 0.15015},
	{nodeRGXL, threeYearSeconds, offeringAllUpfront, 7492.1, 0},
	{nodeRG4XL, oneYearSeconds, offeringNoUpfront, 0, 2.12987},
	{nodeRG4XL, oneYearSeconds, offeringPartialUpfront, 8928.73, 1.01926},
	{nodeRG4XL, oneYearSeconds, offeringAllUpfront, 17591.47, 0},
	{nodeRG4XL, threeYearSeconds, offeringNoUpfront, 0, 1.32356},
	{nodeRG4XL, threeYearSeconds, offeringPartialUpfront, 15792, 0.60091},
	{nodeRG4XL, threeYearSeconds, offeringAllUpfront, 29985.2, 0},
	{nodeRG12XL, oneYearSeconds, offeringNoUpfront, 0, 6.3896},
	{nodeRG12XL, oneYearSeconds, offeringPartialUpfront, 26786.9, 3.05787},
	{nodeRG12XL, oneYearSeconds, offeringAllUpfront, 52774.4, 0},
	{nodeRG12XL, threeYearSeconds, offeringNoUpfront, 0, 3.97068},
	{nodeRG12XL, threeYearSeconds, offeringPartialUpfront, 47377.05, 1.80278},
	{nodeRG12XL, threeYearSeconds, offeringAllUpfront, 89956.3, 0},
	{nodeRA3Large, oneYearSeconds, offeringNoUpfront, 0, 0.3801},
	{nodeRA3Large, oneYearSeconds, offeringPartialUpfront, 1594, 0.182},
	{nodeRA3Large, oneYearSeconds, offeringAllUpfront, 3141, 0},
	{nodeRA3Large, threeYearSeconds, offeringNoUpfront, 0, 0.23625},
	{nodeRA3Large, threeYearSeconds, offeringPartialUpfront, 2819, 0.10725},
	{nodeRA3Large, threeYearSeconds, offeringAllUpfront, 5348, 0},
	{nodeRA3XLPlus, oneYearSeconds, offeringNoUpfront, 0, 0.7602},
	{nodeRA3XLPlus, oneYearSeconds, offeringPartialUpfront, 3187, 0.363813},
	{nodeRA3XLPlus, oneYearSeconds, offeringAllUpfront, 6279, 0},
	{nodeRA3XLPlus, threeYearSeconds, offeringNoUpfront, 0, 0.4725},
	{nodeRA3XLPlus, threeYearSeconds, offeringPartialUpfront, 5637, 0.214498},
	{nodeRA3XLPlus, threeYearSeconds, offeringAllUpfront, 10703, 0},
	{nodeRA34XL, oneYearSeconds, offeringNoUpfront, 0, 2.282},
	{nodeRA34XL, oneYearSeconds, offeringPartialUpfront, 9566.5, 1.092066},
	{nodeRA34XL, oneYearSeconds, offeringAllUpfront, 18848, 0},
	{nodeRA34XL, threeYearSeconds, offeringNoUpfront, 0, 1.4181},
	{nodeRA34XL, threeYearSeconds, offeringPartialUpfront, 16920, 0.643836},
	{nodeRA34XL, threeYearSeconds, offeringAllUpfront, 32127, 0},
	{nodeRA316XL, oneYearSeconds, offeringNoUpfront, 0, 9.128},
	{nodeRA316XL, oneYearSeconds, offeringPartialUpfront, 38267, 4.368379},
	{nodeRA316XL, oneYearSeconds, offeringAllUpfront, 75392, 0},
	{nodeRA316XL, threeYearSeconds, offeringNoUpfront, 0, 5.6724},
	{nodeRA316XL, threeYearSeconds, offeringPartialUpfront, 67681.5, 2.5754},
	{nodeRA316XL, threeYearSeconds, offeringAllUpfront, 128509, 0},
}

func reservedNodeOfferings() []ReservedNodeOffering {
	out := make([]ReservedNodeOffering, 0, len(reservedPrices))

	for _, p := range reservedPrices {
		out = append(out, ReservedNodeOffering{
			// AWS offering IDs are opaque. This one is made from the plan, so it
			// stays the same across restarts.
			ID:           idgen.SyntheticGUID(fmt.Sprintf("redshift-offering/%s/%d/%s", p.nodeType, p.duration, p.offeringType)),
			NodeType:     p.nodeType,
			Duration:     p.duration,
			OfferingType: p.offeringType,
			FixedPrice:   p.fixed,
			HourlyPrice:  p.hourly,
		})
	}

	return out
}

// DescribeReservedNodeOfferings returns the offering with the given ID, or all
// of them when id is empty.
func (*Mock) DescribeReservedNodeOfferings(_ context.Context, id string) ([]ReservedNodeOffering, error) {
	all := reservedNodeOfferings()
	if id == "" {
		return all, nil
	}

	for i := range all {
		if all[i].ID == id {
			return all[i : i+1], nil
		}
	}

	return nil, newFault(cerrors.NotFound, "ReservedNodeOfferingNotFound", "reserved node offering %q not found", id)
}

// PurchaseReservedNodeOffering buys count nodes of an offering. The purchase is
// active right away.
func (m *Mock) PurchaseReservedNodeOffering(ctx context.Context, offeringID string, count int) (*ReservedNode, error) {
	if offeringID == "" {
		return nil, cerrors.New(cerrors.InvalidArgument, "ReservedNodeOfferingId is required")
	}

	if count < 1 {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "invalid NodeCount %d: must be at least 1", count)
	}

	offerings, err := m.DescribeReservedNodeOfferings(ctx, offeringID)
	if err != nil {
		return nil, err
	}

	node := ReservedNode{
		ID:        idgen.UUID(),
		Offering:  offerings[0],
		NodeCount: count,
		StartTime: m.opts.Clock.Now().UTC(),
	}
	m.reservedNodes.Set(node.ID, node)

	out := m.readReservedNode(node)

	return &out, nil
}

// DescribeReservedNodes returns the purchase with the given ID, or all of them
// when id is empty.
func (m *Mock) DescribeReservedNodes(_ context.Context, id string) ([]ReservedNode, error) {
	nodes := m.reservedNodes.SortedValues()

	if id != "" {
		node, ok := m.reservedNodes.Get(id)
		if !ok {
			return nil, newFault(cerrors.NotFound, "ReservedNodeNotFound", "reserved node %q not found", id)
		}

		nodes = []ReservedNode{node}
	}

	for i := range nodes {
		nodes[i] = m.readReservedNode(nodes[i])
	}

	return nodes, nil
}

//nolint:gocritic // takes a value on purpose: it returns an independent copy.
func (m *Mock) readReservedNode(node ReservedNode) ReservedNode {
	node.State = reservedNodeActive

	if end := node.StartTime.Add(time.Duration(node.Offering.Duration) * time.Second); !m.opts.Clock.Now().Before(end) {
		node.State = reservedNodeRetired
	}

	return node
}
