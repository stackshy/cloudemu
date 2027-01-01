package sns

import (
	"context"
	"encoding/json"
	"maps"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awspolicy"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

// mutableSubAttributes is the set of subscription attributes a caller may set via
// SetSubscriptionAttributes. Real SNS rejects unknown attribute names.
var mutableSubAttributes = map[string]struct{}{ //nolint:gochecknoglobals // static lookup table
	"DeliveryPolicy":      {},
	"FilterPolicy":        {},
	"FilterPolicyScope":   {},
	"RawMessageDelivery":  {},
	"RedrivePolicy":       {},
	"SubscriptionRoleArn": {},
}

// findSubscription locates a subscription by its ARN across every topic and
// returns its owning topic plus a copy of the subscription.
func (m *Mock) findSubscription(subscriptionARN string) (*topicData, driver.SubscriptionInfo, bool) {
	for _, td := range m.topics.All() {
		if sub, ok := td.subscriptions.Get(subscriptionARN); ok {
			return td, sub, true
		}
	}

	return nil, driver.SubscriptionInfo{}, false
}

// GetSubscription returns a copy of the subscription identified by its ARN.
func (m *Mock) GetSubscription(_ context.Context, subscriptionARN string) (*driver.SubscriptionInfo, error) {
	_, sub, ok := m.findSubscription(subscriptionARN)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "subscription %q not found", subscriptionARN)
	}

	result := sub

	return &result, nil
}

// SetSubscriptionAttribute sets a single subscription attribute to value,
// mirroring SNS SetSubscriptionAttributes (one attribute per call).
func (m *Mock) SetSubscriptionAttribute(_ context.Context, subscriptionARN, name, value string) error {
	if _, ok := mutableSubAttributes[name]; !ok {
		return errors.Newf(errors.InvalidArgument, "AttributeName %q is not a valid subscription attribute", name)
	}

	removes := value == ""

	if name == "FilterPolicy" {
		var err error
		if removes, err = validateFilterPolicy(value); err != nil {
			return err
		}
	}

	td, _, ok := m.findSubscription(subscriptionARN)
	if !ok {
		return errors.Newf(errors.NotFound, "subscription %q not found", subscriptionARN)
	}

	td.subscriptions.Update(subscriptionARN, func(sub driver.SubscriptionInfo) driver.SubscriptionInfo {
		attrs := maps.Clone(sub.Attributes)
		if attrs == nil {
			attrs = make(map[string]string, 1)
		}

		if removes {
			delete(attrs, name)
		} else {
			attrs[name] = value
		}

		sub.Attributes = attrs

		return sub
	})

	return nil
}

// validateFilterPolicy checks that value is either empty or a JSON object, as
// SNS requires for FilterPolicy. It reports whether the value clears the policy:
// an empty string or an empty JSON object removes the subscription's filter.
func validateFilterPolicy(value string) (bool, error) {
	if strings.TrimSpace(value) == "" {
		return true, nil
	}

	var policy map[string]any
	if err := json.Unmarshal([]byte(value), &policy); err != nil || policy == nil {
		return false, errors.New(errors.InvalidArgument,
			"Invalid parameter: FilterPolicy Reason: Filter policy must be a valid JSON object")
	}

	return len(policy) == 0, nil
}

// subscriptionAttributes returns a copy of attrs ready to store on a
// subscription. A FilterPolicy that clears the filter is dropped; any other
// FilterPolicy must be a valid JSON object.
func subscriptionAttributes(attrs map[string]string) (map[string]string, error) {
	out := maps.Clone(attrs)
	if out == nil {
		out = map[string]string{}
	}

	raw, ok := out["FilterPolicy"]
	if !ok {
		return out, nil
	}

	removes, err := validateFilterPolicy(raw)
	if err != nil {
		return nil, err
	}

	if removes {
		delete(out, "FilterPolicy")
	}

	return out, nil
}

// ConfirmSubscription confirms a pending subscription on the topic. The token
// must match the pending subscription's confirmation token. It returns the
// confirmed subscription's ARN.
func (m *Mock) ConfirmSubscription(_ context.Context, topicID, token string) (*driver.SubscriptionInfo, error) {
	if token == "" {
		return nil, errors.New(errors.InvalidArgument, "confirmation token is required")
	}

	td, ok := m.topics.Get(topicID)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "topic %q not found", topicID)
	}

	for _, sub := range td.subscriptions.All() {
		if sub.Status != statusPending || sub.ConfirmationToken != token {
			continue
		}

		sub.Status = statusConfirmed
		sub.ConfirmationToken = ""
		td.subscriptions.Set(sub.ID, sub)

		result := sub

		return &result, nil
	}

	return nil, errors.New(errors.InvalidArgument, "Invalid token")
}

// AddTopicPermission adds an Allow statement (Sid=label) granting the given
// accounts the given SNS actions on the topic, mutating the stored policy.
func (m *Mock) AddTopicPermission(_ context.Context, topicID, label string, accountIDs, actions []string) error {
	return m.editTopicPolicy(topicID, func(td *topicData) (*awspolicy.Document, error) {
		doc, err := topicPolicyDoc(td)
		if err != nil {
			return nil, errors.Newf(errors.InvalidArgument, "topic policy is not valid JSON: %v", err)
		}

		doc.Statement = append(doc.Statement, awspolicy.Statement{
			Sid:       label,
			Effect:    "Allow",
			Principal: awspolicy.AccountRootPrincipals(accountIDs),
			Action:    awspolicy.QualifyActions("SNS:", actions),
			Resource:  td.info.ResourceID,
		})

		return doc, nil
	})
}

// RemoveTopicPermission removes the statement whose Sid equals label.
func (m *Mock) RemoveTopicPermission(_ context.Context, topicID, label string) error {
	return m.editTopicPolicy(topicID, func(td *topicData) (*awspolicy.Document, error) {
		if td.info.Policy == "" {
			return nil, nil
		}

		doc, err := awspolicy.Decode(td.info.Policy)
		if err != nil {
			return nil, errors.Newf(errors.InvalidArgument, "topic policy is not valid JSON: %v", err)
		}

		doc.Remove(label)

		return doc, nil
	})
}

// editTopicPolicy stores the policy document edit returns for the topic; a
// nil document leaves the policy as it is.
func (m *Mock) editTopicPolicy(topicID string, edit func(*topicData) (*awspolicy.Document, error)) error {
	found, err := m.topics.Mutate(topicID, func(p **topicData) error {
		doc, err := edit(*p)
		if err != nil || doc == nil {
			return err
		}

		encoded, err := doc.Encode()
		if err != nil {
			return errors.Newf(errors.Internal, "encode policy: %v", err)
		}

		(*p).info.Policy = encoded

		return nil
	})
	if !found {
		return errors.Newf(errors.NotFound, "topic %q not found", topicID)
	}

	return err
}

// topicPolicyDoc returns the topic's stored policy as a decoded document, or a
// fresh default document (matching the SNS-seeded default) when none is stored.
func topicPolicyDoc(td *topicData) (*awspolicy.Document, error) {
	if td.info.Policy != "" {
		return awspolicy.Decode(td.info.Policy)
	}

	return awspolicy.NewDefault("__default_policy_ID"), nil
}
