package cloudfront

import (
	"context"
	"encoding/xml"
	"fmt"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// distRefs picks out of a distribution config everything that points at another
// resource: origins, the behaviors that target them, and the identities,
// key groups and functions the behaviors and origins name.
type distRefs struct {
	Aliases        []string      `xml:"Aliases>Items>CNAME"`
	OriginIDs      []string      `xml:"Origins>Items>Origin>Id"`
	OriginGroupIDs []string      `xml:"OriginGroups>Items>OriginGroup>Id"`
	OAIs           []string      `xml:"Origins>Items>Origin>S3OriginConfig>OriginAccessIdentity"`
	WebACLID       string        `xml:"WebACLId"`
	Default        behaviorDoc   `xml:"DefaultCacheBehavior"`
	Ordered        []behaviorDoc `xml:"CacheBehaviors>Items>CacheBehavior"`
}

// behaviorDoc is one cache behavior's references.
type behaviorDoc struct {
	TargetOriginID string   `xml:"TargetOriginId"`
	KeyGroups      []string `xml:"TrustedKeyGroups>Items>KeyGroup"`
	Functions      []string `xml:"FunctionAssociations>Items>FunctionAssociation>FunctionARN"`
}

// oaiPathPrefix is how an origin names its origin access identity.
const oaiPathPrefix = "origin-access-identity/cloudfront/"

func parseRefs(configXML []byte) *distRefs {
	var d distRefs

	wrapped := append(append([]byte("<c>"), configXML...), "</c>"...)
	if err := xml.Unmarshal(wrapped, &d); err != nil {
		return &distRefs{}
	}

	return &d
}

func (d *distRefs) behaviors() []behaviorDoc {
	return append([]behaviorDoc{d.Default}, d.Ordered...)
}

func (d *distRefs) keyGroups() []string {
	out := make([]string, 0, len(d.Ordered)+1)

	for _, b := range d.behaviors() {
		out = append(out, trimAll(b.KeyGroups)...)
	}

	return out
}

func (d *distRefs) functionARNs() []string {
	out := make([]string, 0, len(d.Ordered)+1)

	for _, b := range d.behaviors() {
		out = append(out, trimAll(b.Functions)...)
	}

	return out
}

func (d *distRefs) oaiIDs() []string {
	trimmed := trimAll(d.OAIs)
	out := make([]string, 0, len(trimmed))

	for _, o := range trimmed {
		out = append(out, strings.TrimPrefix(o, oaiPathPrefix))
	}

	return out
}

func trimAll(in []string) []string {
	out := make([]string, 0, len(in))

	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}

	return out
}

// checkTargets fails with NoSuchOrigin when a cache behavior targets an origin
// or origin group the distribution does not define.
func (d *distRefs) checkTargets() error {
	known := slices.Concat(trimAll(d.OriginIDs), trimAll(d.OriginGroupIDs))

	for _, b := range d.behaviors() {
		if t := strings.TrimSpace(b.TargetOriginID); t != "" && !slices.Contains(known, t) {
			return fmt.Errorf("%w: %s", driver.ErrNoSuchOrigin, t)
		}
	}

	return nil
}

// checkQuantities fails with InconsistentQuantities when any Quantity element
// disagrees with the number of entries in its sibling Items element.
func checkQuantities(configXML []byte) error {
	dec := xml.NewDecoder(strings.NewReader("<c>" + string(configXML) + "</c>"))

	var stack []*quantityFrame

	for {
		tok, err := dec.Token()
		if err != nil {
			// A malformed body is rejected before this check; nothing to compare.
			return nil //nolint:nilerr // see above
		}

		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, &quantityFrame{name: t.Name.Local})
		case xml.CharData:
			stack[len(stack)-1].text += string(t)
		case xml.EndElement:
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]

			if top.mismatch() {
				return driver.ErrInconsistentQuantities
			}

			if n := len(stack); n > 0 {
				stack[n-1].add(top)
			}
		}
	}
}

// quantityFrame tracks one open element: its text, its child count and, for a
// container, the Quantity and Items children it has seen.
type quantityFrame struct {
	name     string
	text     string
	children int
	quantity int
	hasQty   bool
	items    int
	hasItems bool
}

// add records a finished child.
func (f *quantityFrame) add(c *quantityFrame) {
	f.children++

	switch c.name {
	case "Quantity":
		if _, err := fmt.Sscanf(strings.TrimSpace(c.text), "%d", &f.quantity); err == nil {
			f.hasQty = true
		}
	case "Items":
		f.hasItems = true
		f.items = c.children
	}
}

func (f *quantityFrame) mismatch() bool {
	return f.hasQty && f.quantity != f.items
}

// checkDistributionRefs validates everything a distribution config points at.
// selfID is the distribution being updated ("" on create), whose own aliases
// do not conflict. The caller holds m.mu.
func (m *Mock) checkDistributionRefs(configXML []byte, selfID string) error {
	if err := checkQuantities(configXML); err != nil {
		return err
	}

	d := parseRefs(configXML)

	if err := d.checkTargets(); err != nil {
		return err
	}

	for _, id := range d.oaiIDs() {
		if !m.entityExists(driver.EntityOriginAccessIdentity, id) {
			return fmt.Errorf("%w: %s", driver.ErrInvalidOriginAccessIdentity, id)
		}
	}

	for _, id := range d.keyGroups() {
		if !m.entityExists(driver.EntityKeyGroup, id) {
			return fmt.Errorf("%w: %s", driver.ErrTrustedKeyGroupDoesNotExist, id)
		}
	}

	if err := m.checkFunctionRefs(d.functionARNs()); err != nil {
		return err
	}

	return m.checkAliases(trimAll(d.Aliases), selfID)
}

// checkAliases fails with CNAMEAlreadyExists when another distribution already
// serves one of the aliases.
func (m *Mock) checkAliases(aliases []string, selfID string) error {
	if len(aliases) == 0 {
		return nil
	}

	all := m.dists.All()
	for id := range all {
		if id == selfID {
			continue
		}

		for _, a := range trimAll(parseRefs(all[id].ConfigXML).Aliases) {
			if slices.ContainsFunc(aliases, func(b string) bool { return strings.EqualFold(a, b) }) {
				return fmt.Errorf("%w: %s", driver.ErrCNAMEAlreadyExists, a)
			}
		}
	}

	return nil
}

// ListDistributionIDsByRef returns the ids of the distributions whose config
// references refID of the given kind, in creation order.
func (m *Mock) ListDistributionIDsByRef(_ context.Context, refKind, refID string) ([]string, error) {
	all := m.dists.All()
	dists := make([]driver.Distribution, 0, len(all))

	for id := range all {
		dists = append(dists, all[id])
	}

	sortBySeq(dists)

	var ids []string

	for i := range dists {
		if slices.Contains(distRefIDs(&dists[i], refKind), refID) {
			ids = append(ids, dists[i].ID)
		}
	}

	return ids, nil
}

// distRefIDs returns the ids of kind that a distribution's config references.
func distRefIDs(dist *driver.Distribution, refKind string) []string {
	d := parseRefs(dist.ConfigXML)

	switch refKind {
	case driver.RefKeyGroup:
		return d.keyGroups()
	case driver.RefCachePolicy:
		return policyRefs(dist.ConfigXML, driver.PolicyKindCache)
	case driver.RefOriginRequestPolicy:
		return policyRefs(dist.ConfigXML, driver.PolicyKindOriginRequest)
	default:
		return policyRefs(dist.ConfigXML, driver.PolicyKindResponseHeaders)
	}
}
