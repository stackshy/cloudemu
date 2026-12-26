package apimanagement

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"sort"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
)

// Tenant access names (…/tenant/{name}).
const (
	TenantAccessName    = "access"
	TenantGitAccessName = "gitAccess"
)

// Policy formats the service-level policy accepts and stores inline.
const (
	PolicyFormatXML    = "xml"
	PolicyFormatRawXML = "rawxml"
)

// delegationValidationKey is the secret key of the delegation settings; Azure
// returns it only from listSecrets, never from a GET.
const delegationValidationKey = "validationKey"

// hasDeveloperPortal reports whether the tier has the classic developer portal
// and tenant access surface: every tier but Consumption and the v2 tiers.
func hasDeveloperPortal(sku string) bool {
	return sku != skuConsumption && !strings.HasSuffix(strings.ToUpper(sku), "V2")
}

// productPublished is the state of a product visible on the developer portal.
const productPublished = "published"

// enabledFlag is the {"enabled": bool} block the portal settings share.
type enabledFlag struct {
	Enabled bool `json:"enabled"`
}

// apiSeed is the sample Echo API's properties block.
type apiSeed struct {
	DisplayName          string            `json:"displayName"`
	APIRevision          string            `json:"apiRevision"`
	Description          string            `json:"description"`
	SubscriptionRequired bool              `json:"subscriptionRequired"`
	ServiceURL           string            `json:"serviceUrl"`
	Path                 string            `json:"path"`
	Protocols            []string          `json:"protocols"`
	IsCurrent            bool              `json:"isCurrent"`
	KeyParameterNames    map[string]string `json:"subscriptionKeyParameterNames"`
}

// productSeed is a sample product's properties block.
type productSeed struct {
	DisplayName          string `json:"displayName"`
	Description          string `json:"description"`
	SubscriptionRequired bool   `json:"subscriptionRequired"`
	ApprovalRequired     bool   `json:"approvalRequired"`
	SubscriptionsLimit   int    `json:"subscriptionsLimit"`
	State                string `json:"state"`
}

// signUpSeed / delegationSeed are the default sign-up and delegation settings.
type signUpSeed struct {
	Enabled        bool `json:"enabled"`
	TermsOfService struct {
		Enabled         bool   `json:"enabled"`
		ConsentRequired bool   `json:"consentRequired"`
		Text            string `json:"text"`
	} `json:"termsOfService"`
}

type delegationSeed struct {
	URL              string      `json:"url"`
	Subscriptions    enabledFlag `json:"subscriptions"`
	UserRegistration enabledFlag `json:"userRegistration"`
}

// seedChildren is what Azure provisions with a new service: every tier but
// Consumption gets the sample Echo API and the Starter and Unlimited products,
// and the tiers with a developer portal get its default settings and the tenant
// access entities.
func seedChildren(s *driver.Service) *driver.Children {
	c := defaultSettings(s)

	if s.SkuName == skuConsumption {
		return c
	}

	c.APIs = map[string]*driver.ChildResource{
		"echo-api": newChild(s, "apis", "echo-api", apiSeed{
			DisplayName:          "Echo API",
			APIRevision:          "1",
			SubscriptionRequired: true,
			ServiceURL:           "http://echoapi.cloudapp.net/api",
			Path:                 "echo",
			Protocols:            []string{"https"},
			IsCurrent:            true,
			KeyParameterNames:    map[string]string{fieldHeader: keyHeaderName, fieldQuery: keyQueryName},
		}),
	}

	c.Products = map[string]*driver.ChildResource{
		"starter": newChild(s, "products", "starter", productSeed{
			DisplayName:          "Starter",
			Description:          "Subscribers will be able to run 5 calls/minute up to a maximum of 100 calls/week.",
			SubscriptionRequired: true,
			SubscriptionsLimit:   1,
			State:                productPublished,
		}),
		"unlimited": newChild(s, "products", "unlimited", productSeed{
			DisplayName:          "Unlimited",
			Description:          "Subscribers have completely unlimited access to the API. Administrator approval is required.",
			SubscriptionRequired: true,
			ApprovalRequired:     true,
			SubscriptionsLimit:   1,
			State:                productPublished,
		}),
	}

	return c
}

// defaultSettings is the developer portal settings and tenant access a service
// starts with (none on the tiers without a developer portal).
func defaultSettings(s *driver.Service) *driver.Children {
	c := &driver.Children{}
	if !hasDeveloperPortal(s.SkuName) {
		return c
	}

	c.Portal = map[string]*driver.ChildResource{
		driver.PortalSignIn:     newChild(s, "portalsettings", driver.PortalSignIn, enabledFlag{}),
		driver.PortalSignUp:     newChild(s, "portalsettings", driver.PortalSignUp, signUpSeed{Enabled: true}),
		driver.PortalDelegation: newChild(s, "portalsettings", driver.PortalDelegation, delegationSeed{}),
	}

	principals := map[string]string{TenantAccessName: "integration", TenantGitAccessName: "git"}
	c.Tenant = map[string]*driver.TenantAccess{}

	for n, principal := range principals {
		seed := "apimanagement/tenant/" + serviceKey(s.Subscription, s.ResourceGroup, s.Name) + "/" + n
		c.Tenant[strings.ToLower(n)] = &driver.TenantAccess{
			Name:         n,
			PrincipalID:  principal,
			PrimaryKey:   secretKey(seed + "/primary"),
			SecondaryKey: secretKey(seed + "/secondary"),
			Etag:         idgen.SyntheticGUID(seed + "/etag"),
		}
	}

	return c
}

// secretKey renders a deterministic base64 access key.
func secretKey(seed string) string {
	return base64.StdEncoding.EncodeToString([]byte(idgen.SyntheticGUID(seed) + idgen.SyntheticGUID(seed+"/2")))
}

// newChild builds a seeded child resource with its first etag.
func newChild(s *driver.Service, kind, name string, props any) *driver.ChildResource {
	raw, err := json.Marshal(props)
	if err != nil {
		raw = json.RawMessage(`{}`)
	}

	return &driver.ChildResource{
		Name:       name,
		Properties: raw,
		Etag:       idgen.SyntheticGUID("apimanagement/" + serviceKey(s.Subscription, s.ResourceGroup, s.Name) + "/" + kind + "/" + name),
	}
}

// editChildrenLocked changes the children of a service childrenLocked found.
// The caller holds m.mu for writing.
func (m *Mock) editChildrenLocked(sub, rg, name string, fn func(*driver.Children)) {
	_, _ = m.children.Mutate(serviceKey(sub, rg, name), func(p **driver.Children) error {
		fn(*p)

		return nil
	})
}

// childrenLocked returns the live service at sub/rg/name and its children.
// A service and its children are stored together, so a missing record of
// either is a missing service. The caller holds m.mu.
func (m *Mock) childrenLocked(sub, rg, name string) (*driver.Service, *driver.Children, error) {
	k := serviceKey(sub, rg, name)

	s, ok := m.services.Get(k)
	if !ok {
		return nil, nil, notFound(name)
	}

	c, ok := m.children.Get(k)
	if !ok {
		return nil, nil, notFound(name)
	}

	return s, c, nil
}

// childNotFound is the NotFound error for a missing child resource.
func childNotFound(kind, name string) error {
	return cerrors.Newf(cerrors.NotFound, "%s %q not found", kind, name)
}

// childIfMatch enforces a conditional child write or delete.
func childIfMatch(etag, ifMatch, kind, name string) error {
	if ifMatch == "" || ifMatch == wildcardETag || etagMatches(etag, ifMatch) {
		return nil
	}

	return cerrors.Newf(cerrors.FailedPrecondition,
		"the If-Match etag %s does not match the current state of %s %q", ifMatch, kind, name)
}

// collection selects one of the named child collections.
func collection(c *driver.Children, kind string) map[string]*driver.ChildResource {
	switch k := strings.ToLower(kind); k {
	case "apis":
		return c.APIs
	case "products":
		return c.Products
	default:
		return c.Sub[k]
	}
}

// listChildren returns a child collection sorted by name.
func (m *Mock) listChildren(sub, rg, svc, kind string) ([]driver.ChildResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return nil, err
	}

	if err := parentExists(c, kind); err != nil {
		return nil, err
	}

	out := make([]driver.ChildResource, 0, len(collection(c, kind)))
	for _, r := range collection(c, kind) {
		out = append(out, *r.Clone())
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out, nil
}

// getChild returns one member of a child collection.
func (m *Mock) getChild(sub, rg, svc, kind, name string) (driver.ChildResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return driver.ChildResource{}, err
	}

	if err := parentExists(c, kind); err != nil {
		return driver.ChildResource{}, err
	}

	r, ok := collection(c, kind)[strings.ToLower(name)]
	if !ok {
		return driver.ChildResource{}, childNotFound(kind, name)
	}

	return *r.Clone(), nil
}

// deleteChild removes one member of a child collection, reporting whether it
// existed.
func (m *Mock) deleteChild(sub, rg, svc, kind, name, ifMatch string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return false, err
	}

	if err := parentExists(c, kind); err != nil {
		return false, err
	}

	r, ok := collection(c, kind)[strings.ToLower(name)]
	if !ok {
		return false, nil
	}

	if err := childIfMatch(r.Etag, ifMatch, kind, name); err != nil {
		return false, err
	}

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) {
		delete(collection(c, kind), strings.ToLower(name))
		dropNested(c, kind, name)
	})

	return true, nil
}

// ListAPIs returns the service's APIs, sorted by id.
func (m *Mock) ListAPIs(_ context.Context, sub, rg, svc string) ([]driver.ChildResource, error) {
	return m.listChildren(sub, rg, svc, "apis")
}

// GetAPI returns one API of the service.
func (m *Mock) GetAPI(_ context.Context, sub, rg, svc, apiID string) (driver.ChildResource, error) {
	return m.getChild(sub, rg, svc, "apis", apiID)
}

// DeleteAPI removes an API, reporting whether it existed.
func (m *Mock) DeleteAPI(ctx context.Context, sub, rg, svc, apiID, ifMatch string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.ApiManagement/service/apis", svc, apiID)

	return m.deleteChild(sub, rg, svc, "apis", apiID, ifMatch)
}

// ListProducts returns the service's products, sorted by id.
func (m *Mock) ListProducts(_ context.Context, sub, rg, svc string) ([]driver.ChildResource, error) {
	return m.listChildren(sub, rg, svc, "products")
}

// GetProduct returns one product of the service.
func (m *Mock) GetProduct(_ context.Context, sub, rg, svc, productID string) (driver.ChildResource, error) {
	return m.getChild(sub, rg, svc, "products", productID)
}

// DeleteProduct removes a product, reporting whether it existed.
func (m *Mock) DeleteProduct(ctx context.Context, sub, rg, svc, productID, ifMatch string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.ApiManagement/service/products", svc, productID)

	return m.deleteChild(sub, rg, svc, "products", productID, ifMatch)
}

// GetPolicy returns the service-level (global) policy, or NotFound when none is
// set.
func (m *Mock) GetPolicy(_ context.Context, sub, rg, svc string) (driver.ChildResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return driver.ChildResource{}, err
	}

	if c.Policy == nil {
		return driver.ChildResource{}, childNotFound("policy", "policy")
	}

	return *c.Policy.Clone(), nil
}

// PutPolicy sets the service-level policy from an inline XML document (format
// xml or rawxml; the -link formats, which make Azure fetch the document, are
// not supported). The document must be well-formed XML. It reports whether the
// policy was newly created.
func (m *Mock) PutPolicy(_ context.Context, sub, rg, svc, value, format, ifMatch string) (driver.ChildResource, bool, error) {
	format, err := validatePolicy(value, format)
	if err != nil {
		return driver.ChildResource{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return driver.ChildResource{}, false, err
	}

	created := c.Policy == nil
	current := etagOf(c.Policy)

	// A conditional write on a policy that does not exist yet fails: no etag
	// can match it.
	if mErr := childIfMatch(current, ifMatch, "policy", "policy"); mErr != nil {
		return driver.ChildResource{}, false, mErr
	}

	policy := c.Policy.Clone()
	if created {
		policy = &driver.ChildResource{Name: "policy"}
	}

	raw, err := json.Marshal(map[string]string{"value": value, "format": format})
	if err != nil {
		return driver.ChildResource{}, false, cerrors.Newf(cerrors.Internal, "encode policy: %v", err)
	}

	policy.Properties = raw
	rotate(policy)

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) { c.Policy = policy })

	return *policy.Clone(), created, nil
}

// validatePolicy checks the format (defaulting to xml) and the document, and
// returns the format to store.
func validatePolicy(value, format string) (string, error) {
	if format == "" {
		format = PolicyFormatXML
	}

	if format != PolicyFormatXML && format != PolicyFormatRawXML {
		return "", cerrors.Newf(cerrors.InvalidArgument,
			"policy format %q is not supported: use %q or %q", format, PolicyFormatXML, PolicyFormatRawXML)
	}

	return format, wellFormedXML(value)
}

// wellFormedXML rejects a policy document that is empty or not well-formed.
func wellFormedXML(doc string) error {
	if strings.TrimSpace(doc) == "" {
		return cerrors.New(cerrors.InvalidArgument, "policy value is required")
	}

	dec := xml.NewDecoder(strings.NewReader(doc))

	for {
		_, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return cerrors.Newf(cerrors.InvalidArgument, "policy value is not well-formed XML: %v", err)
		}
	}
}

// DeletePolicy removes the service-level policy, reporting whether one was set.
func (m *Mock) DeletePolicy(ctx context.Context, sub, rg, svc, ifMatch string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.ApiManagement/service/policies", svc, "policy")

	m.mu.Lock()
	defer m.mu.Unlock()

	_, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return false, err
	}

	if c.Policy == nil {
		return false, nil
	}

	if err := childIfMatch(c.Policy.Etag, ifMatch, "policy", "policy"); err != nil {
		return false, err
	}

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) { c.Policy = nil })

	return true, nil
}

// portalLocked returns the named portal setting of a service whose tier has a
// developer portal. The caller holds m.mu.
func (m *Mock) portalLocked(sub, rg, svc, name string) (*driver.ChildResource, error) {
	s, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return nil, err
	}

	if !hasDeveloperPortal(s.SkuName) {
		return nil, coded(driver.ErrTierNotSupported, cerrors.Newf(cerrors.InvalidArgument,
			"portal settings are not supported in the %s tier", s.SkuName))
	}

	r, ok := c.Portal[strings.ToLower(name)]
	if !ok {
		return nil, childNotFound("portal setting", name)
	}

	return r, nil
}

// GetPortalSetting returns a developer portal setting (signin, signup or
// delegation). The delegation validation key is a secret and is left out; read
// it with DelegationValidationKey.
func (m *Mock) GetPortalSetting(_ context.Context, sub, rg, svc, name string) (driver.ChildResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.portalLocked(sub, rg, svc, name)
	if err != nil {
		return driver.ChildResource{}, err
	}

	out := *r.Clone()
	out.Properties = withoutKey(out.Properties, delegationValidationKey)

	return out, nil
}

// PutPortalSetting replaces a developer portal setting's properties block.
func (m *Mock) PutPortalSetting(
	_ context.Context, sub, rg, svc, name string, props json.RawMessage, ifMatch string,
) (driver.ChildResource, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(props, &obj); err != nil || obj == nil {
		return driver.ChildResource{}, cerrors.New(cerrors.InvalidArgument, "properties must be a JSON object")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.portalLocked(sub, rg, svc, name)
	if err != nil {
		return driver.ChildResource{}, err
	}

	if err := childIfMatch(stored.Etag, ifMatch, "portal setting", name); err != nil {
		return driver.ChildResource{}, err
	}

	r := stored.Clone()
	r.Properties = append(json.RawMessage(nil), props...)
	rotate(r)

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) { c.Portal[strings.ToLower(name)] = r })

	out := *r.Clone()
	out.Properties = withoutKey(out.Properties, delegationValidationKey)

	return out, nil
}

// DelegationValidationKey returns the delegation settings' validation key (the
// delegation listSecrets action), "" when none is set.
func (m *Mock) DelegationValidationKey(_ context.Context, sub, rg, svc string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	r, err := m.portalLocked(sub, rg, svc, driver.PortalDelegation)
	if err != nil {
		return "", err
	}

	var p struct {
		ValidationKey string `json:"validationKey"`
	}

	_ = json.Unmarshal(r.Properties, &p)

	return p.ValidationKey, nil
}

// withoutKey drops one top-level key from a JSON object.
func withoutKey(raw json.RawMessage, key string) json.RawMessage {
	obj := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return raw
	}

	if _, ok := obj[key]; !ok {
		return raw
	}

	delete(obj, key)

	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}

	return out
}

// tenantLocked returns a tenant access entity of a service whose tier supports
// it. The caller holds m.mu.
func (m *Mock) tenantLocked(sub, rg, svc, name string) (*driver.TenantAccess, error) {
	s, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return nil, err
	}

	if !hasDeveloperPortal(s.SkuName) {
		return nil, coded(driver.ErrTierNotSupported, cerrors.Newf(cerrors.InvalidArgument,
			"tenant access is not supported in the %s tier", s.SkuName))
	}

	t, ok := c.Tenant[strings.ToLower(name)]
	if !ok {
		return nil, childNotFound("tenant access", name)
	}

	return t, nil
}

// GetTenantAccess returns a tenant access entity (access or gitAccess),
// including its keys; the HTTP layer reveals them only from listSecrets.
func (m *Mock) GetTenantAccess(_ context.Context, sub, rg, svc, name string) (driver.TenantAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, err := m.tenantLocked(sub, rg, svc, name)
	if err != nil {
		return driver.TenantAccess{}, err
	}

	return *t, nil
}

// UpdateTenantAccess enables or disables a tenant access entity.
func (m *Mock) UpdateTenantAccess(
	_ context.Context, sub, rg, svc, name string, enabled *bool, ifMatch string,
) (driver.TenantAccess, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stored, err := m.tenantLocked(sub, rg, svc, name)
	if err != nil {
		return driver.TenantAccess{}, err
	}

	if err := childIfMatch(stored.Etag, ifMatch, "tenant access", name); err != nil {
		return driver.TenantAccess{}, err
	}

	t := *stored
	if enabled != nil {
		t.Enabled = *enabled
	}

	t.Etag = idgen.SyntheticGUID("apimanagement/tenant/" + t.Name + "/" + t.Etag)

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) {
		updated := t
		c.Tenant[strings.ToLower(name)] = &updated
	})

	return t, nil
}

// rotate gives a child resource a new etag after a write.
func rotate(c *driver.ChildResource) {
	c.Etag = idgen.SyntheticGUID("apimanagement/child/" + c.Name + "/" + c.Etag + "/" + string(c.Properties))
}
