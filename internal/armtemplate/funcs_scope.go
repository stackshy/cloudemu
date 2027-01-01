package armtemplate

import (
	"cmp"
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
	t["tenant"] = eager("tenant", 0, 0, fnTenant)
	t["managementgroup"] = eager("managementGroup", 0, 0, fnManagementGroup)
	t["environment"] = eager("environment", 0, 0, fnEnvironment)
	t["deployer"] = eager("deployer", 0, 0, fnDeployer)
	t["deployment"] = eager("deployment", 0, 0, fnDeployment)
	t["resourceid"] = eager("resourceId", 1, varargs, func(c *Context, a []any) (any, error) {
		return resourceID(c, "resourceId", a, false)
	})
	t["subscriptionresourceid"] = eager("subscriptionResourceId", 1, varargs, func(c *Context, a []any) (any, error) {
		return resourceID(c, "subscriptionResourceId", a, true)
	})
	t["tenantresourceid"] = eager("tenantResourceId", pair, varargs, fnTenantResourceID)
	t["managementgroupresourceid"] = eager("managementGroupResourceId", pair, varargs, fnManagementGroupResourceID)
	t["extensionresourceid"] = eager("extensionResourceId", triple, varargs, fnExtensionResourceID)
	t["reference"] = eager("reference", 1, triple, fnReference)
	t["references"] = eager("references", 1, pair, fnReferences)
	t["listkeys"] = eager("listKeys", pair, triple, func(c *Context, a []any) (any, error) {
		return evalListAction(c, "listKeys", a)
	})
	t["pickzones"] = eager("pickZones", triple, pickZonesMaxArgs, fnPickZones)
	t["providers"] = eager("providers", 1, pair, fnProviders)
	t["copyindex"] = eager("copyIndex", 0, pair, fnCopyIndex)
	t["uniquestring"] = eager("uniqueString", 1, varargs, func(_ *Context, a []any) (any, error) {
		return uniqueString(a), nil
	})
	t["guid"] = eager("guid", 1, varargs, func(_ *Context, a []any) (any, error) { return guidFrom(a), nil })
	t["newguid"] = eager("newGuid", 0, 0, func(_ *Context, _ []any) (any, error) { return randomGUID(), nil })
	t["utcnow"] = eager("utcNow", 0, 1, func(c *Context, a []any) (any, error) {
		if len(a) == 1 {
			return formatDotNetTime(c.now(), toStr(a[0])), nil
		}

		return c.now().Format("20060102T150405Z"), nil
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

const (
	keyTenantID    = "tenantId"
	keyDisplayName = "displayName"
	graphEndpoint  = "https://graph.windows.net/"
	armEndpoint    = "https://management.azure.com/"
)

func fnSubscription(c *Context, _ []any) (any, error) {
	return map[string]any{
		keyID:            "/subscriptions/" + c.env.Subscription,
		"subscriptionId": c.env.Subscription,
		keyTenantID:      c.env.TenantID,
		keyDisplayName:   c.env.Subscription,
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

const (
	uniqueStringLen  = 13
	uuidBytes        = 16
	pickZonesMaxArgs = 5
	listFuncPrefix   = "list"
)

func isListFunc(name string) bool {
	return len(name) > len(listFuncPrefix) && strings.HasPrefix(strings.ToLower(name), listFuncPrefix)
}

func evalListFunc(c *Context, actionName string, args []*node) (any, error) {
	return eager(actionName, pair, triple, func(ctx *Context, a []any) (any, error) {
		return evalListAction(ctx, actionName, a)
	})(c, args)
}

func evalListAction(c *Context, actionName string, a []any) (any, error) {
	if c.env.List == nil {
		return nil, fnError(actionName, "list actions are not available")
	}

	id, apiVersion, err := c.resolveTarget(actionName, toStr(a[0]), toStr(a[1]))
	if err != nil {
		return nil, err
	}

	var body map[string]any

	if len(a) == triple {
		obj, ok := a[pair].(map[string]any)
		if !ok {
			return nil, fnError(actionName, "the third argument must be an object")
		}

		body = obj
	}

	return c.env.List(id, actionName, apiVersion, body)
}

func fnTenant(c *Context, _ []any) (any, error) {
	return map[string]any{
		keyID:          "/tenants/" + c.env.TenantID,
		"countryCode":  "US",
		keyDisplayName: c.env.TenantID,
		keyTenantID:    c.env.TenantID,
	}, nil
}

func fnManagementGroup(c *Context, _ []any) (any, error) {
	mg := cmp.Or(c.env.ManagementGroup, c.env.TenantID)

	return map[string]any{
		keyID:   "/providers/Microsoft.Management/managementGroups/" + mg,
		keyName: mg,
		keyType: "Microsoft.Management/managementGroups",
		keyProperties: map[string]any{
			keyDisplayName: mg,
			keyTenantID:    c.env.TenantID,
			"details": map[string]any{
				"parent":      map[string]any{keyID: "/providers/Microsoft.Management/managementGroups/" + mg},
				"updatedBy":   cmp.Or(c.env.DeployerObjectID, "00000000-0000-0000-0000-000000000000"),
				"updatedTime": c.now().Format("2006-01-02T15:04:05Z"),
				"version":     int64(1),
			},
		},
	}, nil
}

func fnEnvironment(_ *Context, _ []any) (any, error) {
	return map[string]any{
		keyName:                   "AzureCloud",
		"gallery":                 "https://gallery.azure.com/",
		"graph":                   graphEndpoint,
		"portal":                  "https://portal.azure.com",
		"graphAudience":           graphEndpoint,
		"activeDirectoryDataLake": "https://datalake.azure.net/",
		"batch":                   "https://batch.core.windows.net/",
		"media":                   "https://rest.media.azure.net",
		"sqlManagement":           "https://management.core.windows.net:8443/",
		"vmImageAliasDoc": "https://raw.githubusercontent.com/Azure/azure-rest-api-specs/main/" +
			"arm-compute/quickstart-templates/aliases.json",
		"resourceManager": armEndpoint,
		"authentication": map[string]any{
			"loginEndpoint":    "https://login.microsoftonline.com/",
			"audiences":        []any{"https://management.core.windows.net/", armEndpoint},
			"tenant":           "common",
			"identityProvider": "AAD",
		},
		"suffixes": map[string]any{
			"acrLoginServer":                      ".azurecr.io",
			"azureDatalakeAnalyticsCatalogAndJob": "azuredatalakeanalytics.net",
			"azureDatalakeStoreFileSystem":        "azuredatalakestore.net",
			"azureFrontDoorEndpointSuffix":        "azurefd.net",
			"keyvaultDns":                         ".vault.azure.net",
			"sqlServerHostname":                   ".database.windows.net",
			"storage":                             "core.windows.net",
		},
	}, nil
}

func fnDeployer(c *Context, _ []any) (any, error) {
	return map[string]any{
		"objectId":          cmp.Or(c.env.DeployerObjectID, "00000000-0000-0000-0000-000000000000"),
		keyTenantID:         c.env.TenantID,
		"userPrincipalName": cmp.Or(c.env.DeployerUPN, "deployer@cloudemu.local"),
	}, nil
}

func buildProviderTail(fnName, resType string, names []string) (string, error) {
	typ := strings.Split(resType, "/")
	if len(typ) < pair || len(names) != len(typ)-1 {
		return "", fnError(fnName, "the resource type "+Quote(resType)+" needs "+strconv.Itoa(len(typ)-1)+" name segment(s)")
	}

	var b strings.Builder

	b.WriteString("/providers/" + typ[0])

	for i, n := range names {
		b.WriteString("/" + typ[i+1] + "/" + n)
	}

	return b.String(), nil
}

func fnTenantResourceID(_ *Context, a []any) (any, error) {
	names := make([]string, len(a)-1)
	for i := 1; i < len(a); i++ {
		names[i-1] = toStr(a[i])
	}

	return buildProviderTail("tenantResourceId", toStr(a[0]), names)
}

func fnManagementGroupResourceID(c *Context, a []any) (any, error) {
	args := make([]string, len(a))
	for i, v := range a {
		args[i] = toStr(v)
	}

	typeAt := slices.IndexFunc(args, func(s string) bool { return strings.Contains(s, "/") })
	if typeAt < 0 {
		return nil, fnError("managementGroupResourceId", "a resource type of the form 'Namespace/type' is required")
	}

	mg := cmp.Or(c.env.ManagementGroup, c.env.TenantID)
	if typeAt == 1 {
		mg = args[0]
	} else if typeAt > 1 {
		return nil, fnError("managementGroupResourceId", "too many scope arguments before the resource type")
	}

	tail, err := buildProviderTail("managementGroupResourceId", args[typeAt], args[typeAt+1:])
	if err != nil {
		return nil, err
	}

	return "/providers/Microsoft.Management/managementGroups/" + mg + tail, nil
}

func fnExtensionResourceID(_ *Context, a []any) (any, error) {
	base := strings.TrimRight(toStr(a[0]), "/")
	names := make([]string, len(a)-pair)

	for i := pair; i < len(a); i++ {
		names[i-pair] = toStr(a[i])
	}

	tail, err := buildProviderTail("extensionResourceId", toStr(a[1]), names)
	if err != nil {
		return nil, err
	}

	return base + tail, nil
}

func fnReferences(c *Context, a []any) (any, error) {
	if c.env.Reader == nil {
		return nil, fnError("references", "resource references are not available")
	}

	copyName := toStr(a[0])

	resources, exists := c.copies[strings.ToLower(copyName)]
	if !exists {
		return nil, &Error{
			Code:    CodeResourceNotFound,
			Message: "The resource collection " + Quote(copyName) + " is not defined in the template.",
		}
	}

	full := len(a) == pair && strings.EqualFold(toStr(a[1]), "Full")
	out := make([]any, 0, len(resources))

	for _, r := range resources {
		body, err := c.env.Reader(r.ID, r.APIVersion)
		if err != nil {
			return nil, err
		}

		if full {
			out = append(out, body)
			continue
		}

		props, _ := body[keyProperties].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}

		out = append(out, props)
	}

	return out, nil
}

func fnPickZones(c *Context, a []any) (any, error) {
	zones := supportedZones(c, toStr(a[0]), toStr(a[1]), toStr(a[pair]))
	if len(zones) == 0 {
		return []any{}, nil
	}

	count, offset, err := parsePickZonesArgs(a)
	if err != nil {
		return nil, err
	}

	maxZones := int64(len(zones))
	if count < 1 || count > maxZones {
		return nil, fnError("pickZones", "numberOfZones must be between 1 and "+strconv.FormatInt(maxZones, 10))
	}

	if offset < 0 || offset > maxZones-count {
		return nil, fnError("pickZones", "offset plus numberOfZones exceeds available zones")
	}

	out := make([]any, count)
	for i := range count {
		out[i] = zones[offset+i]
	}

	return out, nil
}

func parsePickZonesArgs(a []any) (count, offset int64, err error) {
	count = 1

	if len(a) >= 4 { //nolint:mnd // optional fourth argument is numberOfZones
		count, err = toInt("pickZones", a[triple])
		if err != nil {
			return 0, 0, err
		}
	}

	if len(a) == pickZonesMaxArgs {
		offset, err = toInt("pickZones", a[4])
		if err != nil {
			return 0, 0, err
		}
	}

	return count, offset, nil
}

const locationGlobal = "global"

func supportedZones(c *Context, namespace, resType, location string) []string {
	loc := normalizeAzureLocation(location)
	ns := strings.ToLower(strings.TrimSpace(namespace))
	rt := strings.ToLower(strings.TrimSpace(resType))

	if loc == "" || loc == locationGlobal || ns == "" || rt == "" {
		return nil
	}

	if isNonZonalLocation(loc) || isNonZonalResourceType(ns, rt) {
		return nil
	}

	if c != nil && c.env.Providers != nil && providerIsGlobalOnly(c.env.Providers, namespace, resType) {
		return nil
	}

	return []string{"1", "2", "3"}
}

func normalizeAzureLocation(loc string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(loc)), " ", "")
}

func isNonZonalLocation(loc string) bool {
	switch loc {
	case "westus", "northcentralus", "westcentralus", "ukwest",
		"westindia", "southindia", "australiasoutheast", "canadaeast",
		"jioindiawest", "koreasouth", "francesouth", "germanynorth",
		"norwaywest", "switzerlandwest", "uaecentral", "southafricawest":
		return true
	default:
		return false
	}
}

func isNonZonalResourceType(ns, rt string) bool {
	switch ns {
	case "microsoft.cdn", "microsoft.dns", "microsoft.resources", "microsoft.authorization", "microsoft.managedidentity":
		return true
	case "microsoft.network":
		return rt == "dnszones" || rt == "privatednszones" || rt == "trafficmanagerprofiles"
	default:
		return false
	}
}

func providerIsGlobalOnly(lookup ProviderLookup, namespace, resType string) bool {
	provider, ok := lookup(namespace)
	if !ok {
		return false
	}

	for _, t := range provider.Types {
		if !strings.EqualFold(t.Name, resType) || len(t.Locations) == 0 {
			continue
		}

		for _, l := range t.Locations {
			if normalizeAzureLocation(l) != locationGlobal {
				return false
			}
		}

		return true
	}

	return false
}

// resolveReference turns the first argument of reference() into a resource id
// and apiVersion: a name is looked up among the template's resources; a full id
// takes the given apiVersion or, when the template declares it, that one.
func (c *Context) resolveReference(ref, apiVersion string) (id, version string, err error) {
	if c.env.Reader == nil {
		return "", "", fnError("reference", "resource references are not available")
	}

	return c.resolveTarget("reference", ref, apiVersion)
}

func (c *Context) resolveTarget(fnName, ref, apiVersion string) (id, version string, err error) {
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
		return "", "", fnError(fnName, "the apiVersion of "+Quote(ref)+" could not be determined; pass it as the second argument")
	}

	return id, version, nil
}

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
