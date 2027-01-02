package servicebus

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

var _ driver.AzureNamespaces = (*Mock)(nil)

// SKU tiers a namespace can use.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/namespaces/create-or-update
const (
	tierBasic    = "Basic"
	tierStandard = "Standard"
	tierPremium  = "Premium"
)

const (
	defaultLocation       = "eastus"
	defaultMinimumTLS     = "1.2"
	publicAccessEnabled   = "Enabled"
	defaultPremiumUnits   = 1
	defaultPremiumParts   = 1
	sbResourceMgrHelpLink = " To know more visit https://aka.ms/sbResourceMgrExceptions."
)

// invalidNamespaceMsg explains the namespace naming rules.
const invalidNamespaceMsg = "The specified service namespace is invalid. The name must be 6 to 50 characters long, " +
	"contain only letters, numbers and hyphens, start with a letter, end with a letter or number, " +
	"and not end with -sb or -mgmt."

const (
	minNamespaceName        = 6
	maxNamespaceName        = 50
	maxQueueTopicName       = 260
	maxSubscriptionRuleName = 50
)

const (
	invalidQueueTopicNameMsg = "The name must be 1 to 260 characters long, contain only alphanumerics, periods, " +
		"hyphens, underscores, and slashes, and start and end with an alphanumeric."
	invalidSubRuleNameMsg = "The name must be 1 to 50 characters long, contain only alphanumerics, periods, " +
		"hyphens, and underscores, and start and end with an alphanumeric."
)

// namespaceState is a stored namespace with everything it owns, except the
// messages, which are in the queue stores its queues and subscriptions name.
type namespaceState struct {
	Name          string
	Subscription  string
	ResourceGroup string
	Location      string
	Tags          map[string]string
	SKU           driver.AzureNamespaceSKU
	Settings      driver.AzureNamespaceSettings
	CreatedAt     time.Time
	UpdatedAt     time.Time
	Queues        map[string]*queueRecord
	Topics        map[string]*topicRecord
	AuthRules     map[string]*authRuleRecord
	// NetworkRuleSet is nil until first written.
	NetworkRuleSet *driver.AzureNetworkRuleSet
}

// namespaceKey is the store key of a namespace name. Names are DNS labels, so
// Azure compares them without case.
func namespaceKey(name string) string { return strings.ToLower(name) }

// inScope reports whether the namespace belongs to ref's subscription and
// resource group.
func (ns *namespaceState) inScope(ref driver.AzureNamespaceRef) bool {
	return strings.EqualFold(ns.Subscription, ref.Subscription) && strings.EqualFold(ns.ResourceGroup, ref.ResourceGroup)
}

func (ns *namespaceState) namespace() *driver.AzureNamespace {
	return &driver.AzureNamespace{
		Name: ns.Name, Subscription: ns.Subscription, ResourceGroup: ns.ResourceGroup, Location: ns.Location,
		Tags: maps.Clone(ns.Tags), SKU: ns.SKU.Clone(), Settings: ns.Settings.Clone(), NetworkRuleSet: ns.NetworkRuleSet.Clone(),
		CreatedAt: ns.CreatedAt, UpdatedAt: ns.UpdatedAt,
	}
}

// storeURLs are the message stores of every queue and subscription of the
// namespace, and of their dead-letter queues.
func (ns *namespaceState) storeURLs() []string {
	urls := make([]string, 0, len(ns.Queues))
	for _, q := range ns.Queues {
		urls = append(urls, q.URL, q.DeadLetterURL)
	}

	for _, t := range ns.Topics {
		urls = append(urls, t.storeURLs()...)
	}

	return urls
}

func namespaceNotFound(name string) error {
	return cerrors.Newf(cerrors.NotFound, "namespace not found: %s", name)
}

// getNamespace returns the stored namespace ref names. It is shared and
// read-only.
func (m *Mock) getNamespace(ref driver.AzureNamespaceRef) (*namespaceState, error) {
	ns, ok := m.namespaces.Get(namespaceKey(ref.Name))
	if !ok || !ns.inScope(ref) {
		return nil, namespaceNotFound(ref.Name)
	}

	return ns, nil
}

// editNamespace runs fn on a copy of the namespace ref names and stores the
// copy when fn returns nil. fn may use the queue stores: they never take the
// namespace lock.
func (m *Mock) editNamespace(ref driver.AzureNamespaceRef, fn func(ns *namespaceState) error) error {
	found, err := m.namespaces.Mutate(namespaceKey(ref.Name), func(ns **namespaceState) error {
		if !(*ns).inScope(ref) {
			return namespaceNotFound(ref.Name)
		}

		return fn(*ns)
	})
	if err != nil {
		return err
	}

	if !found {
		return namespaceNotFound(ref.Name)
	}

	return nil
}

// PutNamespace creates or replaces a namespace. Names are global, so a name
// another scope owns is rejected.
//
//cloudemu:operation arm
func (m *Mock) PutNamespace(
	_ context.Context, ref driver.AzureNamespaceRef, in *driver.AzureNamespaceInput,
) (ns *driver.AzureNamespace, created bool, err error) {
	if !validNamespaceName(ref.Name) {
		return nil, false, badRequest(invalidNamespaceMsg)
	}

	sku, settings, err := resolveNamespace(in.SKU, in.Settings)
	if err != nil {
		return nil, false, err
	}

	now := m.opts.Clock.Now().UTC()
	key := namespaceKey(ref.Name)

	put := func(st *namespaceState) {
		st.Tags = maps.Clone(in.Tags)
		st.SKU, st.Settings, st.UpdatedAt = sku, settings, now
		ns = st.namespace()
	}

	for {
		found, err := m.namespaces.Mutate(key, func(st **namespaceState) error {
			if !(*st).inScope(ref) {
				return cerrors.Newf(cerrors.AlreadyExists,
					"Namespace name '%s' is not available. The specified name is already in use.", ref.Name)
			}

			if err := checkLocationChange((*st).Location, in.Location); err != nil {
				return err
			}

			if err := checkSKUChange((*st).SKU.Name, sku.Name); err != nil {
				return err
			}

			put(*st)

			return nil
		})
		if found || err != nil {
			return ns, false, err
		}

		st := &namespaceState{
			Name: ref.Name, Subscription: ref.Subscription, ResourceGroup: ref.ResourceGroup,
			Location: cmp.Or(in.Location, defaultLocation), CreatedAt: now,
			Queues: map[string]*queueRecord{}, Topics: map[string]*topicRecord{},
			AuthRules: map[string]*authRuleRecord{defaultRootRuleName: newAuthRule(now, rightListen, rightSend, rightManage)},
		}
		put(st)

		// A name taken since the check above is judged again.
		if m.namespaces.SetIfAbsent(key, st) {
			return ns, true, nil
		}
	}
}

// UpdateNamespace changes what the input sets and keeps the rest.
func (m *Mock) UpdateNamespace(
	_ context.Context, ref driver.AzureNamespaceRef, in *driver.AzureNamespaceInput,
) (*driver.AzureNamespace, error) {
	var out *driver.AzureNamespace

	err := m.editNamespace(ref, func(ns *namespaceState) error {
		sku := in.SKU
		if sku == nil {
			sku = &ns.SKU
		}

		if err := checkLocationChange(ns.Location, in.Location); err != nil {
			return err
		}

		newSKU, settings, err := resolveNamespace(sku, mergeSettings(ns.Settings, &in.Settings))
		if err != nil {
			return err
		}

		if err := checkSKUChange(ns.SKU.Name, newSKU.Name); err != nil {
			return err
		}

		if in.Tags != nil {
			ns.Tags = maps.Clone(in.Tags)
		}

		ns.SKU, ns.Settings, ns.UpdatedAt = newSKU, settings, m.opts.Clock.Now().UTC()
		out = ns.namespace()

		return nil
	})

	return out, err
}

// GetNamespace returns a namespace.
func (m *Mock) GetNamespace(_ context.Context, ref driver.AzureNamespaceRef) (*driver.AzureNamespace, error) {
	ns, err := m.getNamespace(ref)
	if err != nil {
		return nil, err
	}

	return ns.namespace(), nil
}

// CheckDisasterRecoveryConfig finds none: geo-DR pairings are not modeled.
func (*Mock) CheckDisasterRecoveryConfig(_ context.Context, _ driver.AzureNamespaceRef, name string) error {
	return cerrors.New(cerrors.NotFound, "disaster recovery config not found: "+name)
}

// ListNamespaces lists the namespaces of a subscription, or of one resource
// group when resourceGroup is set, by name.
func (m *Mock) ListNamespaces(_ context.Context, subscription, resourceGroup string) ([]driver.AzureNamespace, error) {
	out := []driver.AzureNamespace{}

	for _, ns := range m.namespaces.SortedValues() {
		if strings.EqualFold(ns.Subscription, subscription) &&
			(resourceGroup == "" || strings.EqualFold(ns.ResourceGroup, resourceGroup)) {
			out = append(out, *ns.namespace())
		}
	}

	return out, nil
}

// DeleteNamespace deletes a namespace with its queues, topics, subscriptions,
// rules, authorization rules and messages.
func (m *Mock) DeleteNamespace(ctx context.Context, ref driver.AzureNamespaceRef) (existed bool, err error) {
	defer m.Extensions().Deleted(ctx, &err, ref.Subscription, ref.ResourceGroup, "Microsoft.ServiceBus/namespaces", ref.Name)

	return m.dropNamespace(ctx, namespaceKey(ref.Name), func(ns *namespaceState) bool { return ns.inScope(ref) }), nil
}

// Purge deletes every namespace of a resource group, as deleting
// the group does.
func (m *Mock) Purge(ctx context.Context, in scope.Scope) error {
	for _, key := range m.namespaces.Keys() {
		m.dropNamespace(ctx, key, func(ns *namespaceState) bool {
			sc := scope.Scope{Subscription: ns.Subscription, ResourceGroup: ns.ResourceGroup}

			return sc.InResourceGroup(in.Subscription, in.ResourceGroup)
		})
	}

	return nil
}

// dropNamespace deletes the namespace at key and its message stores when match
// accepts it, and reports whether it did.
func (m *Mock) dropNamespace(ctx context.Context, key string, match func(*namespaceState) bool) bool {
	dropped := false

	m.namespaces.UpdateOrDelete(key, func(ns *namespaceState) (*namespaceState, bool) {
		if !match(ns) {
			return ns, true
		}

		m.deleteStores(ctx, ns.storeURLs()...)

		dropped = true

		return nil, false
	})

	return dropped
}

// CheckNamespaceName reports whether a namespace of that name can be created.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/namespaces/check-name-availability
func (m *Mock) CheckNamespaceName(_ context.Context, name string) (*driver.AzureNameAvailability, error) {
	switch {
	case !validNamespaceName(name):
		return &driver.AzureNameAvailability{Reason: "InvalidName", Message: invalidNamespaceMsg}, nil
	case m.HasNamespace(name):
		return &driver.AzureNameAvailability{Reason: "NameInUse", Message: "The specified name is already in use."}, nil
	default:
		return &driver.AzureNameAvailability{Available: true, Reason: "None"}, nil
	}
}

// SetNetworkRuleSet replaces the namespace's network rule set.
func (m *Mock) SetNetworkRuleSet(
	_ context.Context, ref driver.AzureNamespaceRef, rules *driver.AzureNetworkRuleSet,
) (*driver.AzureNamespace, error) {
	var out *driver.AzureNamespace

	err := m.editNamespace(ref, func(ns *namespaceState) error {
		ns.NetworkRuleSet = rules.Clone()
		out = ns.namespace()

		return nil
	})

	return out, err
}

// validNamespaceName applies the Service Bus namespace naming rules.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/namespaces/check-name-availability
func validNamespaceName(name string) bool {
	if len(name) < minNamespaceName || len(name) > maxNamespaceName || !isASCIILetter(rune(name[0])) {
		return false
	}

	lower := strings.ToLower(name)
	for _, suffix := range []string{"-", "-sb", "-mgmt"} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}

	return !strings.ContainsFunc(name, func(c rune) bool {
		return !isASCIILetter(c) && (c < '0' || c > '9') && c != '-'
	})
}

func isASCIILetter(c rune) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

func isASCIIAlnum(c rune) bool { return isASCIILetter(c) || (c >= '0' && c <= '9') }

// validEntityName checks Azure Service Bus entity naming rules:
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/management/resource-name-rules#microsoftservicebus
func validEntityName(name string, maxLen int, allowSlash bool) bool {
	if name == "" || len(name) > maxLen {
		return false
	}

	if !isASCIIAlnum(rune(name[0])) || !isASCIIAlnum(rune(name[len(name)-1])) {
		return false
	}

	return !strings.ContainsFunc(name, func(c rune) bool {
		if isASCIIAlnum(c) || c == '.' || c == '-' || c == '_' {
			return false
		}

		return !allowSlash || c != '/'
	})
}

func validQueueOrTopicName(name string) bool {
	return validEntityName(name, maxQueueTopicName, true)
}

func validSubscriptionName(name string) bool {
	return validEntityName(name, maxSubscriptionRuleName, false)
}

func validRuleName(name string) bool {
	return name == defaultRuleName || validEntityName(name, maxSubscriptionRuleName, false)
}

// mergeSettings overlays the fields set in patch onto s.
func mergeSettings(s driver.AzureNamespaceSettings, patch *driver.AzureNamespaceSettings) driver.AzureNamespaceSettings {
	if patch.MinimumTLSVersion != "" {
		s.MinimumTLSVersion = patch.MinimumTLSVersion
	}

	if patch.PublicNetworkAccess != "" {
		s.PublicNetworkAccess = patch.PublicNetworkAccess
	}

	if patch.DisableLocalAuth != nil {
		s.DisableLocalAuth = patch.DisableLocalAuth
	}

	if patch.ZoneRedundant != nil {
		s.ZoneRedundant = patch.ZoneRedundant
	}

	if patch.PremiumMessagingPartitions != nil {
		s.PremiumMessagingPartitions = patch.PremiumMessagingPartitions
	}

	return s
}

// resolveNamespace validates a namespace's SKU and settings and fills the
// service defaults, returning the stored forms, which share nothing with the
// input.
func resolveNamespace(
	in *driver.AzureNamespaceSKU, settings driver.AzureNamespaceSettings,
) (driver.AzureNamespaceSKU, driver.AzureNamespaceSettings, error) {
	sku, err := resolveSKU(in)
	if err != nil {
		return sku, settings, err
	}

	settings = settings.Clone()

	if settings.MinimumTLSVersion == "" {
		settings.MinimumTLSVersion = defaultMinimumTLS
	}

	if !slices.Contains([]string{"1.0", "1.1", "1.2"}, settings.MinimumTLSVersion) {
		return sku, settings, badRequest(
			"The value '%s' is not valid for minimumTlsVersion. Allowed values are 1.0, 1.1 and 1.2.", settings.MinimumTLSVersion)
	}

	access, ok := canonical(settings.PublicNetworkAccess, publicAccessEnabled, "Enabled", "Disabled", "SecuredByPerimeter")
	if !ok {
		return sku, settings, badRequest(
			"The value '%s' is not valid for publicNetworkAccess. Allowed values are Enabled, Disabled and SecuredByPerimeter.",
			settings.PublicNetworkAccess)
	}

	settings.PublicNetworkAccess = access

	if settings.DisableLocalAuth == nil {
		settings.DisableLocalAuth = ptrOf(false)
	}

	if settings.ZoneRedundant == nil {
		settings.ZoneRedundant = ptrOf(false)
	}

	err = resolvePartitions(sku.Name, &settings)

	return sku, settings, err
}

// resolveSKU checks the SKU name and capacity. Capacity (messaging units)
// applies only to Premium, where it is 1, 2, 4, 8 or 16. The name decides the
// tier: a read-modify-write client such as az changes the name and sends the
// old tier back.
func resolveSKU(in *driver.AzureNamespaceSKU) (driver.AzureNamespaceSKU, error) {
	if in == nil {
		in = &driver.AzureNamespaceSKU{}
	}

	name, ok := canonical(in.Name, tierStandard, tierBasic, tierStandard, tierPremium)
	if !ok {
		return *in, badRequest("The SKU name '%s' is invalid. Allowed values are Basic, Standard and Premium.", in.Name)
	}

	if _, ok := canonical(in.Tier, name, tierBasic, tierStandard, tierPremium); !ok {
		return *in, badRequest("The SKU tier '%s' is invalid. Allowed values are Basic, Standard and Premium.", in.Tier)
	}

	out := driver.AzureNamespaceSKU{Name: name, Tier: name}

	if name != tierPremium {
		return out, nil
	}

	units := defaultPremiumUnits
	if in.Capacity != nil && *in.Capacity != 0 {
		units = *in.Capacity
	}

	if !slices.Contains([]int{1, 2, 4, 8, 16}, units) {
		return out, badRequest("The capacity %d is invalid for the Premium SKU. Allowed values are 1, 2, 4, 8 and 16.", units)
	}

	out.Capacity = &units

	return out, nil
}

// checkLocationChange rejects moving an existing namespace: ARM sets a location
// only at create. "East US" and "eastus" are one location.
// https://github.com/Azure/azure-rest-api-specs/blob/main/specification/common-types/resource-management/v3/types.json
func checkLocationChange(from, to string) error {
	norm := func(l string) string { return strings.ToLower(strings.ReplaceAll(l, " ", "")) }
	if to == "" || norm(from) == norm(to) {
		return nil
	}

	return cerrors.NewReasonf(cerrors.FailedPrecondition, "InvalidResourceLocation",
		"The provided location '%s' is not the same as the existing resource location '%s'.", to, from)
}

// checkSKUChange rejects moving an existing namespace into or out of Premium,
// which Service Bus supports only through a migration to a new namespace.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-migrate-standard-premium
func checkSKUChange(from, to string) error {
	if from == to || (from != tierPremium && to != tierPremium) {
		return nil
	}

	return badRequest("The namespace SKU cannot be changed from %s to %s.", from, to)
}

// resolvePartitions applies premiumMessagingPartitions: 1, 2 or 4 on Premium
// (default 1), not allowed on Basic or Standard.
func resolvePartitions(tier string, s *driver.AzureNamespaceSettings) error {
	if tier != tierPremium {
		if s.PremiumMessagingPartitions != nil && *s.PremiumMessagingPartitions != 0 {
			return badRequest("premiumMessagingPartitions is supported only for the Premium tier, not %s.", tier)
		}

		s.PremiumMessagingPartitions = nil

		return nil
	}

	if s.PremiumMessagingPartitions == nil || *s.PremiumMessagingPartitions == 0 {
		s.PremiumMessagingPartitions = ptrOf(defaultPremiumParts)
	}

	if !slices.Contains([]int{1, 2, 4}, *s.PremiumMessagingPartitions) {
		return badRequest("The value %d is invalid for premiumMessagingPartitions. Allowed values are 1, 2 and 4.",
			*s.PremiumMessagingPartitions)
	}

	return nil
}

// canonical matches v case-insensitively against allowed and returns the
// documented casing; an empty v yields def.
func canonical(v, def string, allowed ...string) (string, bool) {
	if v == "" {
		return def, true
	}

	for _, a := range allowed {
		if strings.EqualFold(v, a) {
			return a, true
		}
	}

	return "", false
}

func badRequest(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// tierError is an invalid value in the Service Bus resource-manager message
// form.
func tierError(format string, args ...any) error {
	return badRequest("SubCode=40000. "+format+sbResourceMgrHelpLink, args...)
}

func ptrOf[T any](v T) *T { return &v }
