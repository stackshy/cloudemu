package servicebus

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// SKU tiers a namespace can use.
// https://learn.microsoft.com/rest/api/servicebus/controlplane-stable/namespaces/create-or-update
const (
	tierBasic    = "Basic"
	tierStandard = "Standard"
	tierPremium  = "Premium"
)

// provisioningSucceeded is the terminal state of a namespace and its
// operations, which finish before the reply is sent.
const provisioningSucceeded = "Succeeded"

const (
	defaultMinimumTLS     = "1.2"
	publicAccessEnabled   = "Enabled"
	defaultPremiumUnits   = 1
	defaultPremiumParts   = 1
	standardMaxMessageKB  = 256
	premiumMinMessageKB   = 1024
	premiumMaxMessageKB   = 102400
	bytesPerKB            = 1024
	tierErrorCode         = "BadRequest"
	sbResourceMgrHelpLink = " To know more visit https://aka.ms/sbResourceMgrExceptions."
)

// basicMaxTTL is the default and longest message TTL on the Basic tier.
const basicMaxTTL = "P14D"

// invalidNamespaceMsg explains the namespace naming rules.
const invalidNamespaceMsg = "The specified service namespace is invalid. The name must be 6 to 50 characters long, " +
	"contain only letters, numbers and hyphens, start with a letter, end with a letter or number, " +
	"and not end with -sb or -mgmt."

const (
	minNamespaceName = 6
	maxNamespaceName = 50
)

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

// namespaceSettings are the writable namespace properties beyond SKU and tags.
type namespaceSettings struct {
	MinimumTLSVersion          string `json:"minimumTlsVersion,omitempty"`
	PublicNetworkAccess        string `json:"publicNetworkAccess,omitempty"`
	DisableLocalAuth           *bool  `json:"disableLocalAuth,omitempty"`
	ZoneRedundant              *bool  `json:"zoneRedundant,omitempty"`
	PremiumMessagingPartitions *int   `json:"premiumMessagingPartitions,omitempty"`
}

// merge overlays the fields set in patch onto s.
func (s *namespaceSettings) merge(patch *namespaceSettings) {
	if patch == nil {
		return
	}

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
}

// resolveNamespace validates a namespace's SKU and settings and fills the
// service defaults, returning the stored forms. A bad value yields a 400 the
// caller writes as is.
func resolveNamespace(in *sbSKU, settings namespaceSettings) (sbSKU, namespaceSettings, error) {
	sku, err := resolveSKU(in)
	if err != nil {
		return sbSKU{}, namespaceSettings{}, err
	}

	if settings.MinimumTLSVersion == "" {
		settings.MinimumTLSVersion = defaultMinimumTLS
	}

	if !slices.Contains([]string{"1.0", "1.1", "1.2"}, settings.MinimumTLSVersion) {
		return sbSKU{}, namespaceSettings{}, badRequest(
			"The value '%s' is not valid for minimumTlsVersion. Allowed values are 1.0, 1.1 and 1.2.", settings.MinimumTLSVersion)
	}

	access, ok := canonical(settings.PublicNetworkAccess, publicAccessEnabled, "Enabled", "Disabled", "SecuredByPerimeter")
	if !ok {
		return sbSKU{}, namespaceSettings{}, badRequest(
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

	if err := resolvePartitions(sku.Name, &settings); err != nil {
		return sbSKU{}, namespaceSettings{}, err
	}

	return sku, settings, nil
}

// resolveSKU checks the SKU name and capacity. Capacity (messaging units)
// applies only to Premium, where it is 1, 2, 4, 8 or 16. The name decides the
// tier: a read-modify-write client such as az changes the name and sends the
// old tier back.
func resolveSKU(in *sbSKU) (sbSKU, error) {
	if in == nil {
		in = &sbSKU{}
	}

	name, ok := canonical(in.Name, tierStandard, tierBasic, tierStandard, tierPremium)
	if !ok {
		return sbSKU{}, badRequest("The SKU name '%s' is invalid. Allowed values are Basic, Standard and Premium.", in.Name)
	}

	if _, ok := canonical(in.Tier, name, tierBasic, tierStandard, tierPremium); !ok {
		return sbSKU{}, badRequest("The SKU tier '%s' is invalid. Allowed values are Basic, Standard and Premium.", in.Tier)
	}

	out := sbSKU{Name: name, Tier: name}

	if name != tierPremium {
		return out, nil
	}

	units := defaultPremiumUnits
	if in.Capacity != nil && *in.Capacity != 0 {
		units = *in.Capacity
	}

	if !slices.Contains([]int{1, 2, 4, 8, 16}, units) {
		return sbSKU{}, badRequest("The capacity %d is invalid for the Premium SKU. Allowed values are 1, 2, 4, 8 and 16.", units)
	}

	out.Capacity = &units

	return out, nil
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
func resolvePartitions(tier string, s *namespaceSettings) error {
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

// checkQueueTier enforces the queue properties a tier does not support: Basic
// has no sessions, duplicate detection or auto-forwarding, and only Premium
// takes maxMessageSizeInKilobytes. It also fills the tier's reported maximum
// message size.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-premium-messaging
func checkQueueTier(ns *namespaceState, p *queueProperties) error {
	if ns.SKU.Name == tierBasic {
		for _, f := range []struct {
			prop string
			set  bool
		}{
			{"RequiresSession", p.RequiresSession},
			{"RequiresDuplicateDetection", p.RequiresDuplicateDetection},
			{"ForwardTo", p.ForwardTo != ""},
			{"ForwardDeadLetteredMessagesTo", p.ForwardDeadLetteredTo != ""},
		} {
			if f.set {
				return tierError("The property '%s' cannot be set when creating a Queue because the namespace '%s' is using '%s' tier.",
					f.prop, ns.Name, tierBasic)
			}
		}
	}

	if err := resolveBasicTTL(ns, &p.DefaultMessageTimeToLive); err != nil {
		return err
	}

	kb, err := resolveMaxMessageSize(ns, p.MaxMessageSizeInKilobytes)
	if err != nil {
		return err
	}

	p.MaxMessageSizeInKilobytes = kb

	return nil
}

// resolveBasicTTL applies the Basic tier's message expiration, which is 14 days
// by default and at most. Other tiers have no limit.
// https://learn.microsoft.com/azure/service-bus-messaging/message-expiration
func resolveBasicTTL(ns *namespaceState, ttl *string) error {
	if ns.SKU.Name != tierBasic {
		return nil
	}

	if *ttl == "" {
		*ttl = basicMaxTTL
		return nil
	}

	if secs := ttlSecondsFromISO(*ttl); secs == 0 || secs > ttlSecondsFromISO(basicMaxTTL) {
		return badRequest("The value '%s' is not valid for defaultMessageTimeToLive: the maximum on the '%s' tier is 14 days.",
			*ttl, tierBasic)
	}

	return nil
}

// checkTopicTier rejects topics on a Basic namespace and resolves the topic's
// maximum message size.
func checkTopicTier(ns *namespaceState, p *topicProperties) error {
	if ns.SKU.Name == tierBasic {
		return tierError("Cannot operate on type Topic because the namespace '%s' is using '%s' tier.", ns.Name, tierBasic)
	}

	kb, err := resolveMaxMessageSize(ns, p.MaxMessageSizeInKilobytes)
	if err != nil {
		return err
	}

	p.MaxMessageSizeInKilobytes = kb

	return nil
}

// resolveMaxMessageSize returns the entity's maximum message size in KB: a
// Premium entity takes 1024 to 102400 (default 1024); Basic and Standard are
// fixed at 256 and reject any other value.
func resolveMaxMessageSize(ns *namespaceState, kb int64) (int64, error) {
	if ns.SKU.Name != tierPremium {
		if kb != 0 && kb != standardMaxMessageKB {
			return 0, tierError("The property 'MaxMessageSizeInKilobytes' is supported only on the Premium tier. Namespace '%s' is using '%s' tier.",
				ns.Name, ns.SKU.Name)
		}

		return standardMaxMessageKB, nil
	}

	if kb == 0 {
		return premiumMinMessageKB, nil
	}

	if kb < premiumMinMessageKB || kb > premiumMaxMessageKB {
		return 0, tierError("The value %d for 'MaxMessageSizeInKilobytes' is out of range. It must be between %d and %d.",
			kb, premiumMinMessageKB, premiumMaxMessageKB)
	}

	return kb, nil
}

// httpMessageLimit is the largest message body in bytes an entity accepts over
// HTTP: its configured maximum, capped at 1 MB because larger messages need
// AMQP. An entity restored from an older snapshot has no stored size.
// https://learn.microsoft.com/azure/service-bus-messaging/service-bus-quotas
func httpMessageLimit(kb int64) int64 {
	if kb == 0 {
		kb = standardMaxMessageKB
	}

	return min(kb, premiumMinMessageKB) * bytesPerKB
}

// requestError is a 400 a validation step returns for the handler to write.
type requestError struct{ msg string }

func (e *requestError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &requestError{msg: fmt.Sprintf(format, args...)}
}

// tierError is a 400 in the Service Bus resource-manager message form.
func tierError(format string, args ...any) error {
	return &requestError{msg: "SubCode=40000. " + fmt.Sprintf(format, args...) + sbResourceMgrHelpLink}
}

// writeRequestError writes a validation error as a 400 BadRequest.
func writeRequestError(w http.ResponseWriter, err error) {
	azurearm.WriteError(w, http.StatusBadRequest, tierErrorCode, err.Error())
}

func ptrOf[T any](v T) *T { return &v }
