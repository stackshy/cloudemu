package cloudfront

import (
	"context"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/cloudfront/driver"
)

// policyErrors are the sentinel errors of one policy kind.
type policyErrors struct {
	notFound, exists, inUse error
}

//nolint:gochecknoglobals // static lookup table
var policyErrorsByKind = map[string]policyErrors{
	driver.PolicyKindCache: {
		notFound: driver.ErrNoSuchCachePolicy, exists: driver.ErrCachePolicyAlreadyExists, inUse: driver.ErrCachePolicyInUse,
	},
	driver.PolicyKindOriginRequest: {
		notFound: driver.ErrNoSuchOriginRequestPolicy, exists: driver.ErrOriginRequestPolicyAlreadyExists,
		inUse: driver.ErrOriginRequestPolicyInUse,
	},
	driver.PolicyKindResponseHeaders: {
		notFound: driver.ErrNoSuchResponseHeadersPolicy, exists: driver.ErrResponseHeadersPolicyAlreadyExists,
		inUse: driver.ErrResponseHeadersPolicyInUse,
	},
}

// policyKinds is every policy kind, in the order references are validated.
//
//nolint:gochecknoglobals // static lookup table
var policyKinds = []string{driver.PolicyKindCache, driver.PolicyKindOriginRequest, driver.PolicyKindResponseHeaders}

// uuidBytes, uuidVersionByte and the masks below shape a random UUID (version 4).
const (
	uuidBytes       = 16
	uuidVersionByte = 6
	uuidVariantByte = 8
)

// newPolicyID returns a random UUID, the id shape CloudFront gives policies.
func newPolicyID() string {
	b := make([]byte, uuidBytes)
	if _, err := rand.Read(b); err != nil {
		return strings.ToLower(idgen.GenerateID(""))
	}

	b[uuidVersionByte] = b[uuidVersionByte]&0x0f | 0x40
	b[uuidVariantByte] = b[uuidVariantByte]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// behaviorRefs picks the policy ids out of a distribution config: the default
// cache behavior and every ordered cache behavior.
type behaviorRefs struct {
	DefaultCache    []string `xml:"DefaultCacheBehavior>CachePolicyId"`
	OrderedCache    []string `xml:"CacheBehaviors>Items>CacheBehavior>CachePolicyId"`
	DefaultOrigin   []string `xml:"DefaultCacheBehavior>OriginRequestPolicyId"`
	OrderedOrigin   []string `xml:"CacheBehaviors>Items>CacheBehavior>OriginRequestPolicyId"`
	DefaultResponse []string `xml:"DefaultCacheBehavior>ResponseHeadersPolicyId"`
	OrderedResponse []string `xml:"CacheBehaviors>Items>CacheBehavior>ResponseHeadersPolicyId"`
}

// policyRefs returns the trimmed, non-empty ids of kind that the cache
// behaviors of a distribution config reference.
func policyRefs(configXML []byte, kind string) []string {
	var doc behaviorRefs

	wrapped := append(append([]byte("<c>"), configXML...), "</c>"...)
	if err := xml.Unmarshal(wrapped, &doc); err != nil {
		return nil
	}

	var raw []string

	switch kind {
	case driver.PolicyKindCache:
		raw = slices.Concat(doc.DefaultCache, doc.OrderedCache)
	case driver.PolicyKindOriginRequest:
		raw = slices.Concat(doc.DefaultOrigin, doc.OrderedOrigin)
	default:
		raw = slices.Concat(doc.DefaultResponse, doc.OrderedResponse)
	}

	refs := make([]string, 0, len(raw))

	for _, r := range raw {
		if r = strings.TrimSpace(r); r != "" {
			refs = append(refs, r)
		}
	}

	return refs
}

// checkPolicyRefs fails with the NoSuch error of the first policy id a cache
// behavior names that does not exist. The caller holds m.mu.
func (m *Mock) checkPolicyRefs(configXML []byte) error {
	for _, kind := range policyKinds {
		for _, id := range policyRefs(configXML, kind) {
			if _, ok := m.findPolicy(kind, id); !ok {
				return policyErrorsByKind[kind].notFound
			}
		}
	}

	return nil
}

// policyInUse reports whether any distribution cache behavior references id.
// The caller holds m.mu.
func (m *Mock) policyInUse(kind, id string) bool {
	all := m.dists.All()
	for k := range all {
		for _, ref := range policyRefs(all[k].ConfigXML, kind) {
			if ref == id {
				return true
			}
		}
	}

	return false
}

// findPolicy looks a policy up among the custom and managed policies of kind.
func (m *Mock) findPolicy(kind, id string) (driver.Policy, bool) {
	if p, ok := m.policies.Get(id); ok && p.Kind == kind {
		return p, true
	}

	for i := range m.managed {
		if m.managed[i].Kind == kind && m.managed[i].ID == id {
			return m.managed[i], true
		}
	}

	return driver.Policy{}, false
}

// policyNameTaken reports whether a policy of kind other than exceptID already
// uses name. Managed names are reserved. The caller holds m.mu.
func (m *Mock) policyNameTaken(kind, name, exceptID string) bool {
	for i := range m.managed {
		if m.managed[i].Kind == kind && m.managed[i].Name == name {
			return true
		}
	}

	all := m.policies.All()
	for id := range all {
		if id != exceptID && all[id].Kind == kind && all[id].Name == name {
			return true
		}
	}

	return false
}

func validatePolicyInput(in *driver.PolicyInput) error {
	if in.Name == "" {
		return fmt.Errorf("%w: Name is required", driver.ErrInvalidArgument)
	}

	return nil
}

func (m *Mock) createPolicy(kind string, in *driver.PolicyInput) (*driver.Policy, error) {
	if err := validatePolicyInput(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.policyNameTaken(kind, in.Name, "") {
		return nil, policyErrorsByKind[kind].exists
	}

	p := driver.Policy{
		Kind:             kind,
		ID:               newPolicyID(),
		ETag:             newETag(),
		Name:             in.Name,
		Comment:          in.Comment,
		ConfigXML:        cloneBytes(in.ConfigXML),
		LastModifiedTime: m.now(),
		Seq:              m.nextSeq(),
	}

	m.policies.Set(p.ID, p)

	return policyPtr(&p), nil
}

func (m *Mock) getPolicy(kind, id string) (*driver.Policy, error) {
	p, ok := m.findPolicy(kind, id)
	if !ok {
		return nil, policyErrorsByKind[kind].notFound
	}

	return policyPtr(&p), nil
}

func (m *Mock) updatePolicy(kind, id, ifMatch string, in *driver.PolicyInput) (*driver.Policy, error) {
	if strings.TrimSpace(ifMatch) == "" {
		return nil, driver.ErrInvalidIfMatchVersion
	}

	if err := validatePolicyInput(in); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	p, ok := m.findPolicy(kind, id)
	if !ok {
		return nil, policyErrorsByKind[kind].notFound
	}

	if p.Managed {
		return nil, driver.ErrIllegalUpdate
	}

	if ifMatch != p.ETag {
		return nil, driver.ErrPreconditionFailed
	}

	if m.policyNameTaken(kind, in.Name, id) {
		return nil, policyErrorsByKind[kind].exists
	}

	p.Name = in.Name
	p.Comment = in.Comment
	p.ConfigXML = cloneBytes(in.ConfigXML)
	p.ETag = newETag()
	p.LastModifiedTime = m.now()
	m.policies.Set(id, p)

	return policyPtr(&p), nil
}

func (m *Mock) deletePolicy(kind, id, ifMatch string) error {
	if strings.TrimSpace(ifMatch) == "" {
		return driver.ErrInvalidIfMatchVersion
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	p, ok := m.findPolicy(kind, id)
	if !ok {
		return policyErrorsByKind[kind].notFound
	}

	if p.Managed {
		return driver.ErrIllegalDelete
	}

	if ifMatch != p.ETag {
		return driver.ErrPreconditionFailed
	}

	if m.policyInUse(kind, id) {
		return policyErrorsByKind[kind].inUse
	}

	m.policies.Delete(id)

	return nil
}

// listPolicies returns a page of policies of kind, AWS managed first, then
// custom ones in creation order. The page starts after the policy whose id is
// marker.
func (m *Mock) listPolicies(kind, policyType, marker string, maxItems int) ([]driver.Policy, string, error) {
	if maxItems < 1 {
		return nil, "", fmt.Errorf("%w: MaxItems must be at least 1", driver.ErrInvalidArgument)
	}

	if policyType != "" && policyType != driver.PolicyTypeManaged && policyType != driver.PolicyTypeCustom {
		return nil, "", fmt.Errorf("%w: Type must be managed or custom", driver.ErrInvalidArgument)
	}

	var items []driver.Policy

	if policyType != driver.PolicyTypeCustom {
		for i := range m.managed {
			if m.managed[i].Kind == kind {
				items = append(items, *policyPtr(&m.managed[i]))
			}
		}
	}

	if policyType != driver.PolicyTypeManaged {
		items = append(items, m.customPolicies(kind)...)
	}

	items, next := pageAfter(items, marker, maxItems)

	return items, next, nil
}

// customPolicies returns the custom policies of kind in creation order.
func (m *Mock) customPolicies(kind string) []driver.Policy {
	var custom []driver.Policy

	all := m.policies.All()
	for id := range all {
		if p := all[id]; p.Kind == kind {
			custom = append(custom, *policyPtr(&p))
		}
	}

	sort.Slice(custom, func(i, j int) bool { return custom[i].Seq < custom[j].Seq })

	return custom
}

// pageAfter returns up to maxItems policies after the one whose id is marker,
// and the marker of the next page ("" on the last).
func pageAfter(items []driver.Policy, marker string, maxItems int) (page []driver.Policy, next string) {
	if marker != "" {
		for i := range items {
			if items[i].ID == marker {
				items = items[i+1:]
				break
			}
		}
	}

	if len(items) > maxItems {
		return items[:maxItems], items[maxItems-1].ID
	}

	return items, ""
}

func policyPtr(p *driver.Policy) *driver.Policy {
	cp := *p
	cp.ConfigXML = cloneBytes(p.ConfigXML)

	return &cp
}

// CreateCachePolicy stores a new cache policy. Names are unique per account.
func (m *Mock) CreateCachePolicy(_ context.Context, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.createPolicy(driver.PolicyKindCache, in)
}

// GetCachePolicy returns a custom or managed cache policy by id.
func (m *Mock) GetCachePolicy(_ context.Context, id string) (*driver.Policy, error) {
	return m.getPolicy(driver.PolicyKindCache, id)
}

// UpdateCachePolicy replaces a custom cache policy under an If-Match ETag.
func (m *Mock) UpdateCachePolicy(_ context.Context, id, ifMatch string, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.updatePolicy(driver.PolicyKindCache, id, ifMatch, in)
}

// DeleteCachePolicy removes a custom cache policy that no cache behavior uses.
func (m *Mock) DeleteCachePolicy(_ context.Context, id, ifMatch string) error {
	return m.deletePolicy(driver.PolicyKindCache, id, ifMatch)
}

// ListCachePolicies returns a page of cache policies.
func (m *Mock) ListCachePolicies(_ context.Context, policyType, marker string, maxItems int) ([]driver.Policy, string, error) {
	return m.listPolicies(driver.PolicyKindCache, policyType, marker, maxItems)
}

// CreateOriginRequestPolicy stores a new origin request policy.
func (m *Mock) CreateOriginRequestPolicy(_ context.Context, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.createPolicy(driver.PolicyKindOriginRequest, in)
}

// GetOriginRequestPolicy returns a custom or managed origin request policy by id.
func (m *Mock) GetOriginRequestPolicy(_ context.Context, id string) (*driver.Policy, error) {
	return m.getPolicy(driver.PolicyKindOriginRequest, id)
}

// UpdateOriginRequestPolicy replaces a custom origin request policy under an If-Match ETag.
func (m *Mock) UpdateOriginRequestPolicy(_ context.Context, id, ifMatch string, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.updatePolicy(driver.PolicyKindOriginRequest, id, ifMatch, in)
}

// DeleteOriginRequestPolicy removes a custom origin request policy that no cache behavior uses.
func (m *Mock) DeleteOriginRequestPolicy(_ context.Context, id, ifMatch string) error {
	return m.deletePolicy(driver.PolicyKindOriginRequest, id, ifMatch)
}

// ListOriginRequestPolicies returns a page of origin request policies.
func (m *Mock) ListOriginRequestPolicies(_ context.Context, policyType, marker string, maxItems int) ([]driver.Policy, string, error) {
	return m.listPolicies(driver.PolicyKindOriginRequest, policyType, marker, maxItems)
}

// CreateResponseHeadersPolicy stores a new response headers policy.
func (m *Mock) CreateResponseHeadersPolicy(_ context.Context, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.createPolicy(driver.PolicyKindResponseHeaders, in)
}

// GetResponseHeadersPolicy returns a custom or managed response headers policy by id.
func (m *Mock) GetResponseHeadersPolicy(_ context.Context, id string) (*driver.Policy, error) {
	return m.getPolicy(driver.PolicyKindResponseHeaders, id)
}

// UpdateResponseHeadersPolicy replaces a custom response headers policy under an If-Match ETag.
func (m *Mock) UpdateResponseHeadersPolicy(_ context.Context, id, ifMatch string, in *driver.PolicyInput) (*driver.Policy, error) {
	return m.updatePolicy(driver.PolicyKindResponseHeaders, id, ifMatch, in)
}

// DeleteResponseHeadersPolicy removes a custom response headers policy that no cache behavior uses.
func (m *Mock) DeleteResponseHeadersPolicy(_ context.Context, id, ifMatch string) error {
	return m.deletePolicy(driver.PolicyKindResponseHeaders, id, ifMatch)
}

// ListResponseHeadersPolicies returns a page of response headers policies.
func (m *Mock) ListResponseHeadersPolicies(_ context.Context, policyType, marker string, maxItems int) ([]driver.Policy, string, error) {
	return m.listPolicies(driver.PolicyKindResponseHeaders, policyType, marker, maxItems)
}
