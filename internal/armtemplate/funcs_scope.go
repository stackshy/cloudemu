package armtemplate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

func addScope(t map[string]fn) {
	t["parameters"] = eager("parameters", 1, 1, func(c *Context, a []any) (any, error) {
		return c.parameter(toStr(a[0]))
	})
	t["variables"] = eager("variables", 1, 1, func(c *Context, a []any) (any, error) {
		return c.variable(toStr(a[0]))
	})
	t["resourcegroup"] = eager("resourceGroup", 0, pair, fnResourceGroup)
	t["subscription"] = eager("subscription", 0, 1, fnSubscription)
	t["deployment"] = eager("deployment", 0, 0, fnDeployment)
	t["resourceid"] = eager("resourceId", 1, varargs, func(c *Context, a []any) (any, error) {
		return resourceID(c, "resourceId", a, false)
	})
	t["subscriptionresourceid"] = eager("subscriptionResourceId", 1, varargs, func(c *Context, a []any) (any, error) {
		return resourceID(c, "subscriptionResourceId", a, true)
	})
	t["reference"] = eager("reference", 1, triple, fnReference)
	t["providers"] = eager("providers", 1, pair, fnProviders)
	t["copyindex"] = eager("copyIndex", 0, pair, fnCopyIndex)
	t["uniquestring"] = eager("uniqueString", 1, varargs, func(_ *Context, a []any) (any, error) {
		return uniqueString(a), nil
	})
	t["guid"] = eager("guid", 1, varargs, func(_ *Context, a []any) (any, error) { return guidFrom(a), nil })
	t["newguid"] = eager("newGuid", 0, 0, func(_ *Context, _ []any) (any, error) { return randomGUID(), nil })
	t["utcnow"] = eager("utcNow", 0, 1, func(c *Context, a []any) (any, error) {
		layout := "20060102T150405Z"
		if len(a) == 1 {
			layout = dotnetLayout(toStr(a[0]))
		}

		return c.now().Format(layout), nil
	})
}

func fnResourceGroup(c *Context, a []any) (any, error) {
	if c.env.ResourceGroup == "" {
		return subscriptionScopeGroup(c, a)
	}

	tags := map[string]any{}
	for k, v := range c.env.Tags {
		tags[k] = v
	}

	return map[string]any{
		keyID:         c.resourceGroupID(),
		keyName:       c.env.ResourceGroup,
		keyType:       "Microsoft.Resources/resourceGroups",
		"location":    c.env.Location,
		"tags":        tags,
		keyProperties: map[string]any{keyProvisioningState: stateSucceeded},
	}, nil
}

// subscriptionScopeGroup evaluates resourceGroup() at subscription scope, where
// there is no current group: only resourceGroup(name) is valid.
func subscriptionScopeGroup(c *Context, a []any) (any, error) {
	if len(a) == 0 {
		return nil, fnError("resourceGroup", "the function is not valid at subscription scope without a resource group name")
	}

	name := toStr(a[len(a)-1])
	sub := c.env.Subscription

	if len(a) == pair {
		sub = toStr(a[0])
	}

	return map[string]any{
		keyID:         "/subscriptions/" + sub + "/resourceGroups/" + name,
		keyName:       name,
		keyType:       typeResourceGroups,
		keyProperties: map[string]any{keyProvisioningState: stateSucceeded},
	}, nil
}

func fnSubscription(c *Context, _ []any) (any, error) {
	return map[string]any{
		keyID:            "/subscriptions/" + c.env.Subscription,
		"subscriptionId": c.env.Subscription,
		"tenantId":       c.env.TenantID,
		"displayName":    c.env.Subscription,
	}, nil
}

func fnDeployment(c *Context, _ []any) (any, error) {
	d := map[string]any{
		keyName: c.env.DeploymentName,
		keyType: typeDeployments,
		keyProperties: map[string]any{
			"mode":               c.env.Mode,
			keyProvisioningState: "Running",
		},
	}

	if c.env.ResourceGroup == "" {
		d["location"] = c.env.Location
	}

	return d, nil
}

// fnCopyIndex implements copyIndex([loopName], [offset]).
func fnCopyIndex(c *Context, a []any) (any, error) {
	if len(c.frames) == 0 {
		return nil, invalid("The template function 'copyIndex' is not expected at this location. " +
			"The function can only be used in a resource with copy property.")
	}

	frame := c.frames[len(c.frames)-1]

	var (
		offset int64
		loop   string
		numArg any
	)

	switch len(a) {
	case 1:
		if name, ok := a[0].(string); ok {
			loop = name
		} else {
			numArg = a[0]
		}
	case pair:
		loop, numArg = toStr(a[0]), a[1]
	}

	if loop != "" {
		f, found := c.frameNamed(loop)
		if !found {
			return nil, invalid("The template function 'copyIndex' references copy loop " + Quote(loop) + ", which is not active.")
		}

		frame = f
	}

	if numArg != nil {
		o, err := toInt("copyIndex", numArg)
		if err != nil {
			return nil, err
		}

		offset = o
	}

	return int64(frame.index) + offset, nil
}

func (c *Context) frameNamed(name string) (copyFrame, bool) {
	for i := len(c.frames) - 1; i >= 0; i-- {
		if strings.EqualFold(c.frames[i].name, name) {
			return c.frames[i], true
		}
	}

	return copyFrame{}, false
}

// resourceID builds a fully qualified resource id from the (optional
// subscription, optional resource group, type, names...) arguments. The first
// argument holding a "/" is the resource type; anything before it is scope.
func resourceID(c *Context, name string, a []any, subscriptionScope bool) (any, error) {
	args := make([]string, len(a))
	for i, v := range a {
		args[i] = toStr(v)
	}

	typeAt := slices.IndexFunc(args, func(s string) bool { return strings.Contains(s, "/") })
	if typeAt < 0 {
		return nil, fnError(name, "a resource type of the form 'Namespace/type' is required")
	}

	typ := strings.Split(args[typeAt], "/")
	names := args[typeAt+1:]

	if strings.EqualFold(args[typeAt], typeResourceGroups) {
		return groupResourceID(c, name, args[:typeAt], names)
	}

	sub, rg, err := scopeOf(c, name, args[:typeAt], subscriptionScope)
	if err != nil {
		return nil, err
	}

	if rg == "" && !subscriptionScope {
		return nil, fnError(name, "there is no resource group in scope at subscription scope; "+
			"use subscriptionResourceId or pass the resource group name before the resource type")
	}

	if len(names) != len(typ)-1 {
		return nil, fnError(name, "the resource type "+Quote(args[typeAt])+" needs "+strconv.Itoa(len(typ)-1)+" name segment(s)")
	}

	prefix := "/subscriptions/" + sub
	if !subscriptionScope {
		prefix += "/resourceGroups/" + rg
	}

	var b strings.Builder

	b.WriteString(prefix + "/providers/" + typ[0])

	for i, n := range names {
		b.WriteString("/" + typ[i+1] + "/" + n)
	}

	return b.String(), nil
}

// groupResourceID builds the id of a resource group, which lives directly under
// a subscription: resourceId('Microsoft.Resources/resourceGroups', name) with an
// optional leading subscription id.
func groupResourceID(c *Context, name string, scope, names []string) (any, error) {
	if len(scope) > 1 || len(names) != 1 {
		return nil, fnError(name, "a resource group id takes an optional subscription id and exactly one resource group name")
	}

	sub := c.env.Subscription
	if len(scope) == 1 {
		sub = scope[0]
	}

	return "/subscriptions/" + sub + "/resourceGroups/" + names[0], nil
}

// scopeOf resolves the subscription and resource group a resource id is built
// in from the scope arguments that precede the resource type.
func scopeOf(c *Context, name string, scope []string, subscriptionScope bool) (sub, rg string, err error) {
	sub, rg = c.env.Subscription, c.env.ResourceGroup

	switch len(scope) {
	case 0:
	case 1:
		if subscriptionScope {
			sub = scope[0]
		} else {
			rg = scope[0]
		}
	case pair:
		sub, rg = scope[0], scope[1]
	default:
		return "", "", fnError(name, "too many scope arguments before the resource type")
	}

	return sub, rg, nil
}

// fnReference implements reference(resourceIdOrName, [apiVersion], ['Full']).
func fnReference(c *Context, a []any) (any, error) {
	ref := toStr(a[0])

	var apiVersion string

	if len(a) > 1 {
		if s, ok := a[1].(string); ok && !strings.EqualFold(s, "Full") {
			apiVersion = s
		}
	}

	id, apiVersion, err := c.resolveReference(ref, apiVersion)
	if err != nil {
		return nil, err
	}

	body, err := c.env.Reader(id, apiVersion)
	if err != nil {
		return nil, err
	}

	if len(a) > 1 && strings.EqualFold(toStr(a[len(a)-1]), "Full") {
		return body, nil
	}

	props, _ := body[keyProperties].(map[string]any)
	if props == nil {
		props = map[string]any{}
	}

	return props, nil
}

// fnProviders implements providers(providerNamespace, [resourceType]).
//
// With one argument it returns {namespace, resourceTypes: [...]}; with two it
// returns the one resource type {resourceType, locations, apiVersions}.
func fnProviders(c *Context, a []any) (any, error) {
	if c.env.Providers == nil {
		return nil, fnError("providers", "resource provider information is not available")
	}

	namespace := toStr(a[0])

	provider, ok := c.env.Providers(namespace)
	if !ok {
		return nil, fnError("providers", "the resource provider namespace "+Quote(namespace)+" was not found")
	}

	if len(a) == 1 {
		types := make([]any, 0, len(provider.Types))
		for _, t := range provider.Types {
			types = append(types, providerResource(t))
		}

		return map[string]any{"namespace": provider.Namespace, "resourceTypes": types}, nil
	}

	wanted := toStr(a[1])

	for _, t := range provider.Types {
		if strings.EqualFold(t.Name, wanted) {
			return providerResource(t), nil
		}
	}

	return nil, fnError("providers", "the resource type "+Quote(wanted)+" was not found in the namespace "+Quote(provider.Namespace))
}

// providerResource formats one resource type as providers() returns it.
func providerResource(t ProviderType) map[string]any {
	locations := make([]any, 0, len(t.Locations))
	for _, l := range t.Locations {
		locations = append(locations, l)
	}

	versions := make([]any, 0, len(t.APIVersions))
	for _, v := range t.APIVersions {
		versions = append(versions, v)
	}

	return map[string]any{"resourceType": t.Name, "locations": locations, "apiVersions": versions}
}

// resolveReference turns the first argument of reference() into a resource id
// and apiVersion: a name is looked up among the template's resources; a full id
// takes the given apiVersion or, when the template declares it, that one.
func (c *Context) resolveReference(ref, apiVersion string) (id, version string, err error) {
	if c.env.Reader == nil {
		return "", "", fnError("reference", "resource references are not available")
	}

	id, version = ref, apiVersion

	if c.index != nil {
		rid, ver, ok := c.index(ref)

		switch {
		case ok:
			id = rid

			if version == "" {
				version = ver
			}
		case !strings.HasPrefix(ref, "/"):
			return "", "", &Error{Code: CodeResourceNotFound, Message: "The resource " + Quote(ref) + " is not defined in the template."}
		}
	}

	if version == "" {
		return "", "", fnError("reference", "the apiVersion of "+Quote(ref)+" could not be determined; pass it as the second argument")
	}

	return id, version, nil
}

const (
	uniqueStringLen = 13
	uuidBytes       = 16
)

// uniqueString hashes its arguments to a stable 13 character string of
// lowercase letters and digits. It has the shape of ARM's uniqueString but not
// its algorithm, so the values differ from real Azure.
func uniqueString(a []any) string {
	parts := make([]string, len(a))
	for i, v := range a {
		parts[i] = toStr(v)
	}

	sum := sha256.Sum256([]byte(strings.Join(parts, "-")))

	enc := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

	return enc.EncodeToString(sum[:])[:uniqueStringLen]
}

func guidFrom(a []any) string {
	parts := make([]string, len(a))
	for i, v := range a {
		parts[i] = toStr(v)
	}

	sum := sha256.Sum256([]byte(strings.Join(parts, "-")))
	h := hex.EncodeToString(sum[:uuidBytes])

	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

func randomGUID() string {
	b := make([]byte, uuidBytes)
	_, _ = rand.Read(b)

	return guidFrom([]any{hex.EncodeToString(b)})
}

// dotnetLayout converts the common .NET date-format tokens to a Go layout.
func dotnetLayout(f string) string {
	r := strings.NewReplacer("yyyy", "2006", "MM", "01", "dd", "02", "HH", "15", "mm", "04", "ss", "05")
	return r.Replace(f)
}
