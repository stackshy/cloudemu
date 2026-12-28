package apimanagement

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/apimanagement/driver"
)

// Collection keys of the writable child resources, relative to the service.
const (
	KeyAPIs          = "apis"
	KeyProducts      = "products"
	KeyNamedValues   = "namedvalues"
	KeyBackends      = "backends"
	KeyLoggers       = "loggers"
	KeySubscriptions = "subscriptions"

	kindOperations = "operations"
	kindPolicies   = "policies"
	policyDocName  = "policy"
)

// Limits and enums Azure documents for the child resources.
const (
	maxIDLen          = 80
	maxMethodLen      = 40
	maxNamedValueLen  = 256
	maxDisplayNameLen = 300
	maxURLLen         = 2000
	maxPathLen        = 400
	maxURLTemplateLen = 1000
	nestedKeySegs     = 3
	secretMask        = "{{Logger-Credentials--%s}}" //nolint:gosec // placeholder text, not a credential
	stateNotPublished = "notPublished"
	stateActive       = "active"

	protoHTTP        = "http"
	typeAzureMonitor = "azureMonitor"
	fieldFormat      = "format"
	fieldValue       = "value"
	protoHTTPS       = "https"
	fieldHeader      = "header"
	fieldQuery       = "query"
	fieldCreatedDate = "createdDate"
	keyHeaderName    = "Ocp-Apim-Subscription-Key"
	keyQueryName     = "subscription-key"
)

// resourceIDPattern is the id rule shared by every APIM child resource name.
var resourceIDPattern = regexp.MustCompile(`^[^*#&+:<>?/\\]+$`)

// namedValueNamePattern is the displayName rule of a named value.
var namedValueNamePattern = regexp.MustCompile(`^[A-Za-z0-9-._]+$`)

// enums are the closed sets of string values, keyed by field.
//
//nolint:gochecknoglobals // static lookup table of published enums
var enums = map[string][]string{
	"protocols":   {protoHTTP, protoHTTPS, "ws", "wss"},
	"state":       {"notPublished", "published"},
	"method":      {"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE"},
	"backend":     {protoHTTP, "soap"},
	"loggerType":  {"azureEventHub", "applicationInsights", typeAzureMonitor},
	"subscrState": {"suspended", "active", "expired", "submitted", "rejected", "cancelled"}, //nolint:misspell // Azure enum value

}

func validationErr(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// leafKind returns the resource kind a collection key holds, or "" when the
// key is not a modeled collection.
func leafKind(key string) string {
	segs := strings.Split(strings.ToLower(key), "/")

	switch len(segs) {
	case 1:
		switch segs[0] {
		case KeyAPIs, KeyProducts, KeyNamedValues, KeyBackends, KeyLoggers, KeySubscriptions:
			return segs[0]
		}
	case nestedKeySegs:
		switch {
		case segs[0] == KeyAPIs && (segs[2] == kindOperations || segs[2] == kindPolicies):
			return segs[2]
		case segs[0] == KeyProducts && segs[2] == kindPolicies:
			return segs[2]
		}
	}

	return ""
}

// parentExists reports NotFound when a nested collection's API or product does
// not exist.
func parentExists(c *driver.Children, key string) error {
	segs := strings.Split(strings.ToLower(key), "/")
	if len(segs) != nestedKeySegs {
		return nil
	}

	if _, ok := collection(c, segs[0])[segs[1]]; !ok {
		return childNotFound(strings.TrimSuffix(segs[0], "s"), segs[1])
	}

	return nil
}

// dropNested removes the collections that hang off a deleted API or product.
func dropNested(c *driver.Children, kind, name string) {
	kind = strings.ToLower(kind)
	if kind != KeyAPIs && kind != KeyProducts {
		return
	}

	prefix := strings.ToLower(kind + "/" + name + "/")

	for k := range c.Sub {
		if strings.HasPrefix(k, prefix) {
			delete(c.Sub, k)
		}
	}
}

// PutResource creates or updates one child resource of a service collection
// (see the Key constants; nested keys read "apis/{id}/operations"). merge is
// PATCH semantics: the supplied properties are laid over the stored ones. A
// PUT replaces the writable properties and re-applies Azure's defaults. It
// reports whether the resource was newly created.
func (m *Mock) PutResource(
	_ context.Context, sub, rg, svc, key, name string, props json.RawMessage, ifMatch string, merge bool,
) (driver.ChildResource, bool, error) {
	kind, in, err := parsePut(key, name, props)
	if err != nil {
		return driver.ChildResource{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	s, c, err := m.childrenLocked(sub, rg, svc)
	if err != nil {
		return driver.ChildResource{}, false, err
	}

	if pErr := parentExists(c, key); pErr != nil {
		return driver.ChildResource{}, false, pErr
	}

	lname := strings.ToLower(name)
	cur, exists := collection(c, key)[lname]

	if mErr := childIfMatch(etagOf(cur), ifMatch, kind, name); mErr != nil {
		return driver.ChildResource{}, false, mErr
	}

	if merge {
		if !exists {
			return driver.ChildResource{}, false, childNotFound(kind, name)
		}

		in = overlay(cur.Properties, in)
	}

	out, err := m.normalize(s, c, key, kind, name, in, cur)
	if err != nil {
		return driver.ChildResource{}, false, err
	}

	raw, err := json.Marshal(out)
	if err != nil {
		return driver.ChildResource{}, false, cerrors.Newf(cerrors.Internal, "encode %s: %v", kind, err)
	}

	next := cur.Clone()
	if !exists {
		next = newChild(s, key, name, struct{}{})
	}

	next.Name = name
	next.Properties = raw
	rotate(next)

	m.editChildrenLocked(sub, rg, svc, func(c *driver.Children) { subCollection(c, key)[lname] = next })

	return maskResource(kind, *next.Clone()), !exists, nil
}

// etagOf returns a stored resource's etag, "" for none.
func etagOf(r *driver.ChildResource) string {
	if r == nil {
		return ""
	}

	return r.Etag
}

// parsePut validates the collection and name of a write and decodes its
// properties block.
func parsePut(key, name string, props json.RawMessage) (kind string, in map[string]any, err error) {
	kind = leafKind(key)
	if kind == "" {
		return "", nil, validationErr("unsupported API Management collection %q", key)
	}

	if vErr := validateResourceName(kind, name); vErr != nil {
		return "", nil, vErr
	}

	in = map[string]any{}

	if len(props) > 0 && string(props) != "null" {
		if err = json.Unmarshal(props, &in); err != nil {
			return "", nil, validationErr("properties must be a JSON object")
		}
	}

	return kind, in, nil
}

// subCollection returns the writable map for a Sub collection, creating it.
func subCollection(c *driver.Children, key string) map[string]*driver.ChildResource {
	k := strings.ToLower(key)

	switch k {
	case KeyAPIs:
		if c.APIs == nil {
			c.APIs = map[string]*driver.ChildResource{}
		}

		return c.APIs
	case KeyProducts:
		if c.Products == nil {
			c.Products = map[string]*driver.ChildResource{}
		}

		return c.Products
	}

	if c.Sub == nil {
		c.Sub = map[string]map[string]*driver.ChildResource{}
	}

	if c.Sub[k] == nil {
		c.Sub[k] = map[string]*driver.ChildResource{}
	}

	return c.Sub[k]
}

// overlay lays patch's top-level keys over the stored properties block.
func overlay(stored json.RawMessage, patch map[string]any) map[string]any {
	base := map[string]any{}
	_ = json.Unmarshal(stored, &base)

	for k, v := range patch {
		base[k] = v
	}

	return base
}

// ListResources returns a collection sorted by name, secrets masked.
func (m *Mock) ListResources(_ context.Context, sub, rg, svc, key string) ([]driver.ChildResource, error) {
	kind := leafKind(key)
	if kind == "" {
		return nil, validationErr("unsupported API Management collection %q", key)
	}

	items, err := m.listChildren(sub, rg, svc, key)
	if err != nil {
		return nil, err
	}

	for i := range items {
		items[i] = maskResource(kind, items[i])
	}

	return items, nil
}

// GetResource returns one member of a collection, secrets masked.
func (m *Mock) GetResource(_ context.Context, sub, rg, svc, key, name string) (driver.ChildResource, error) {
	kind := leafKind(key)
	if kind == "" {
		return driver.ChildResource{}, validationErr("unsupported API Management collection %q", key)
	}

	r, err := m.getChild(sub, rg, svc, key, name)
	if err != nil {
		return driver.ChildResource{}, err
	}

	return maskResource(kind, r), nil
}

// DeleteResource removes one member of a collection (and anything nested under
// an API or product), reporting whether it existed.
func (m *Mock) DeleteResource(ctx context.Context, sub, rg, svc, key, name, ifMatch string) (_ bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, sub, rg, "Microsoft.ApiManagement/service", svc+"/"+key+"/"+name)

	if leafKind(key) == "" {
		return false, validationErr("unsupported API Management collection %q", key)
	}

	return m.deleteChild(sub, rg, svc, key, name, ifMatch)
}

// ResourceSecrets returns the unmasked properties of a named value or a
// subscription (the listValue and listSecrets actions).
func (m *Mock) ResourceSecrets(_ context.Context, sub, rg, svc, key, name string) (json.RawMessage, error) {
	r, err := m.getChild(sub, rg, svc, key, name)
	if err != nil {
		return nil, err
	}

	return r.Properties, nil
}

// maskResource strips the secret values GET never returns: a secret named
// value's value, a subscription's keys and a logger's credential secrets.
func maskResource(kind string, r driver.ChildResource) driver.ChildResource {
	obj := map[string]any{}
	if json.Unmarshal(r.Properties, &obj) != nil {
		return r
	}

	switch kind {
	case KeyNamedValues:
		if secret, _ := obj["secret"].(bool); secret {
			delete(obj, fieldValue)
		}
	case KeySubscriptions:
		delete(obj, "primaryKey")
		delete(obj, "secondaryKey")
	case KeyLoggers:
		if creds, ok := obj["credentials"].(map[string]any); ok {
			for _, f := range []string{"connectionString", "instrumentationKey"} {
				if _, has := creds[f]; has {
					creds[f] = fmt.Sprintf(secretMask, r.Name)
				}
			}
		}
	default:
		return r
	}

	raw, err := json.Marshal(obj)
	if err != nil {
		return r
	}

	r.Properties = raw

	return r
}

// validateResourceName applies the id rules of a child resource name.
func validateResourceName(kind, name string) error {
	limit := maxIDLen
	if kind == KeyNamedValues {
		limit = maxNamedValueLen
	}

	if kind == kindPolicies {
		if !strings.EqualFold(name, policyDocName) {
			return validationErr("policy resource name must be %q", policyDocName)
		}

		return nil
	}

	if name == "" || len(name) > limit || !resourceIDPattern.MatchString(name) {
		return validationErr("%s id %q is invalid: 1-%d characters, none of * # & + : < > ? / \\", kind, name, limit)
	}

	return nil
}

// normalize validates a properties block, applies Azure's defaults and the
// computed fields, and returns the block to store.
func (m *Mock) normalize(
	s *driver.Service, c *driver.Children, key, kind, name string, in map[string]any, cur *driver.ChildResource,
) (map[string]any, error) {
	switch kind {
	case KeyAPIs:
		return normalizeAPI(c, name, in)
	case KeyProducts:
		return normalizeProduct(in)
	case kindOperations:
		return normalizeOperation(in)
	case kindPolicies:
		return normalizePolicy(in)
	case KeyNamedValues:
		return normalizeNamedValue(c, name, in)
	case KeyBackends:
		return normalizeBackend(in)
	case KeyLoggers:
		return normalizeLogger(in)
	default:
		return m.normalizeSubscription(s, c, key, name, in, cur)
	}
}

// str reads a string field.
func str(in map[string]any, field string) string {
	v, _ := in[field].(string)
	return v
}

// requireString checks a mandatory, length-bounded string field.
func requireString(in map[string]any, field string, limit int) error {
	v, ok := in[field].(string)
	if !ok || strings.TrimSpace(v) == "" {
		return validationErr("%s is required", field)
	}

	if len(v) > limit {
		return validationErr("%s must be at most %d characters", field, limit)
	}

	return nil
}

// inEnum reports whether v is one of the enum's values (case-insensitive) and
// returns its canonical form.
func inEnum(set, v string) (string, bool) {
	for _, e := range enums[set] {
		if strings.EqualFold(e, v) {
			return e, true
		}
	}

	return "", false
}

// rejectImport rejects import payloads this emulator cannot
// honor rather than silently ignoring them.
func rejectImport(in map[string]any) error {
	for _, f := range []string{fieldValue, fieldFormat, "wsdlSelector"} {
		if _, ok := in[f]; ok {
			return validationErr("importing an API definition (%s) is not supported", f)
		}
	}

	return nil
}

func normalizeAPI(c *driver.Children, name string, in map[string]any) (map[string]any, error) {
	if err := rejectImport(in); err != nil {
		return nil, err
	}

	if err := requireString(in, "displayName", maxDisplayNameLen); err != nil {
		return nil, err
	}

	path, ok := in["path"].(string)
	if !ok {
		return nil, validationErr("path is required")
	}

	if len(path) > maxPathLen {
		return nil, validationErr("path must be at most %d characters", maxPathLen)
	}

	if len(str(in, "serviceUrl")) > maxURLLen {
		return nil, validationErr("serviceUrl must be at most %d characters", maxURLLen)
	}

	for id, other := range c.APIs {
		var p struct {
			Path string `json:"path"`
		}

		_ = json.Unmarshal(other.Properties, &p)

		if !strings.EqualFold(id, name) && strings.EqualFold(strings.Trim(p.Path, "/"), strings.Trim(path, "/")) {
			return nil, validationErr("another API (%s) already uses the path %q", other.Name, path)
		}
	}

	protocols, err := canonicalList(in, "protocols", "protocols", []any{protoHTTPS})
	if err != nil {
		return nil, err
	}

	in["protocols"] = protocols
	setDefault(in, "apiRevision", "1")
	setDefault(in, "isCurrent", true)
	setDefault(in, "subscriptionRequired", true)
	setDefault(in, "type", "http")
	setDefault(in, "subscriptionKeyParameterNames", map[string]any{
		fieldHeader: keyHeaderName, fieldQuery: keyQueryName,
	})

	return in, nil
}

// canonicalList validates a string-array field against an enum and returns it
// in canonical casing, def when absent.
func canonicalList(in map[string]any, field, set string, def []any) ([]any, error) {
	raw, ok := in[field]
	if !ok || raw == nil {
		return def, nil
	}

	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil, validationErr("%s must be a non-empty list", field)
	}

	out := make([]any, 0, len(list))

	for _, v := range list {
		s, _ := v.(string)

		canon, valid := inEnum(set, s)
		if !valid {
			return nil, validationErr("%s value %q is not one of %v", field, s, enums[set])
		}

		out = append(out, canon)
	}

	return out, nil
}

func setDefault(in map[string]any, field string, v any) {
	if cur, ok := in[field]; !ok || cur == nil {
		in[field] = v
	}
}

func normalizeProduct(in map[string]any) (map[string]any, error) {
	if err := requireString(in, "displayName", maxDisplayNameLen); err != nil {
		return nil, err
	}

	state, err := enumField(in, "state", "state", stateNotPublished)
	if err != nil {
		return nil, err
	}

	in["state"] = state
	setDefault(in, "subscriptionRequired", true)

	if required, _ := in["subscriptionRequired"].(bool); !required {
		return dropSubscriptionOnly(in)
	}

	setDefault(in, "approvalRequired", false)

	if n, ok := in["subscriptionsLimit"].(float64); ok && n < 0 {
		return nil, validationErr("subscriptionsLimit must not be negative")
	}

	return in, nil
}

// dropSubscriptionOnly strips the fields that only apply to a product that
// requires a subscription, rejecting a caller that set them to a real value.
func dropSubscriptionOnly(in map[string]any) (map[string]any, error) {
	for _, f := range []string{"approvalRequired", "subscriptionsLimit"} {
		v, has := in[f]
		if b, isBool := v.(bool); has && v != nil && (!isBool || b) {
			return nil, validationErr("%s can only be set when subscriptionRequired is true", f)
		}

		delete(in, f)
	}

	return in, nil
}

// enumField validates an optional enum string field and returns its canonical
// value, def when unset.
func enumField(in map[string]any, field, set, def string) (string, error) {
	v := str(in, field)
	if v == "" {
		return def, nil
	}

	canon, ok := inEnum(set, v)
	if !ok {
		return "", validationErr("%s %q is not one of %v", field, v, enums[set])
	}

	return canon, nil
}

func normalizeOperation(in map[string]any) (map[string]any, error) {
	if err := requireString(in, "displayName", maxDisplayNameLen); err != nil {
		return nil, err
	}

	if err := requireString(in, "urlTemplate", maxURLTemplateLen); err != nil {
		return nil, err
	}

	if err := requireString(in, "method", maxMethodLen); err != nil {
		return nil, err
	}

	method, ok := inEnum("method", str(in, "method"))
	if !ok {
		return nil, validationErr("method %q is not one of %v", str(in, "method"), enums["method"])
	}

	in["method"] = method

	return in, nil
}

func normalizePolicy(in map[string]any) (map[string]any, error) {
	format, err := validatePolicy(str(in, fieldValue), str(in, fieldFormat))
	if err != nil {
		return nil, err
	}

	return map[string]any{fieldValue: in[fieldValue], fieldFormat: format}, nil
}

func normalizeNamedValue(c *driver.Children, name string, in map[string]any) (map[string]any, error) {
	if err := requireString(in, "displayName", maxNamedValueLen); err != nil {
		return nil, err
	}

	display := str(in, "displayName")
	if !namedValueNamePattern.MatchString(display) {
		return nil, validationErr("displayName %q may contain only letters, digits, '.', '-' and '_'", display)
	}

	_, keyVault := in["keyVault"]
	if _, hasValue := in[fieldValue]; !hasValue && !keyVault {
		return nil, validationErr("value is required unless keyVault is set")
	}

	if keyVault {
		if _, hasValue := in[fieldValue]; hasValue {
			return nil, validationErr("value and keyVault are mutually exclusive")
		}
	}

	for id, other := range c.Sub[KeyNamedValues] {
		var p struct {
			DisplayName string `json:"displayName"`
		}

		_ = json.Unmarshal(other.Properties, &p)

		if !strings.EqualFold(id, name) && strings.EqualFold(p.DisplayName, display) {
			return nil, validationErr("a named value with displayName %q already exists", display)
		}
	}

	setDefault(in, "secret", false)

	return in, nil
}

func normalizeBackend(in map[string]any) (map[string]any, error) {
	if err := requireString(in, "url", maxURLLen); err != nil {
		return nil, err
	}

	u, err := url.Parse(str(in, "url"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, validationErr("url %q is not an absolute URL", str(in, "url"))
	}

	proto, ok := inEnum("backend", str(in, "protocol"))
	if !ok {
		return nil, validationErr("protocol %q is not one of %v", str(in, "protocol"), enums["backend"])
	}

	in["protocol"] = proto

	return in, nil
}

func normalizeLogger(in map[string]any) (map[string]any, error) {
	lt, ok := inEnum("loggerType", str(in, "loggerType"))
	if !ok {
		return nil, validationErr("loggerType %q is not one of %v", str(in, "loggerType"), enums["loggerType"])
	}

	in["loggerType"] = lt

	creds, hasCreds := in["credentials"].(map[string]any)
	if lt != typeAzureMonitor && (!hasCreds || len(creds) == 0) {
		return nil, validationErr("credentials are required for a %s logger", lt)
	}

	setDefault(in, "isBuffered", true)

	return in, nil
}

// normalizeSubscription validates a subscription's scope and owner fields and
// mints its keys once.
func (m *Mock) normalizeSubscription(
	s *driver.Service, c *driver.Children, _ string, _ string, in map[string]any, cur *driver.ChildResource,
) (map[string]any, error) {
	if err := requireString(in, "displayName", maxDisplayNameLen); err != nil {
		return nil, err
	}

	scope := str(in, "scope")
	if err := validateScope(s, c, scope); err != nil {
		return nil, err
	}

	state, err := enumField(in, "state", "subscrState", stateActive)
	if err != nil {
		return nil, err
	}

	in["state"] = state
	setDefault(in, "allowTracing", false)

	old := map[string]any{}
	if cur != nil {
		_ = json.Unmarshal(cur.Properties, &old)
	}

	for _, f := range []string{"primaryKey", "secondaryKey", fieldCreatedDate} {
		switch {
		case str(in, f) != "":
		case old[f] != nil:
			in[f] = old[f]
		case f == fieldCreatedDate:
			in[f] = m.clock.Now().UTC().Format("2006-01-02T15:04:05Z")
		default:
			in[f] = secretKey("apimanagement/subscription/" + s.ARMID() + "/" + str(in, "displayName") + f + m.clock.Now().String())
		}
	}

	return in, nil
}

// validateScope checks a subscription scope: the service's /apis, one of its
// /apis/{id} or /products/{id}, as a full ARM id or a path under the service.
func validateScope(s *driver.Service, c *driver.Children, scope string) error {
	if scope == "" {
		return validationErr("scope is required")
	}

	rest := strings.TrimPrefix(strings.ToLower(scope), strings.ToLower(s.ARMID()))
	if strings.EqualFold(rest, scope) && !strings.HasPrefix(rest, "/") {
		return validationErr("scope %q must be under the API Management service", scope)
	}

	segs := strings.Split(strings.Trim(rest, "/"), "/")

	switch {
	case len(segs) == 1 && segs[0] == KeyAPIs:
		return nil
	case len(segs) == 2 && (segs[0] == KeyAPIs || segs[0] == KeyProducts):
		if _, ok := collection(c, segs[0])[segs[1]]; ok {
			return nil
		}

		return validationErr("scope %q refers to a %s that does not exist", scope, strings.TrimSuffix(segs[0], "s"))
	default:
		return validationErr("scope %q must be /apis, /apis/{id} or /products/{id}", scope)
	}
}
