package sns

import (
	"context"
	"encoding/json"

	"github.com/stackshy/cloudemu/v2/errors"
)

// dataProtectionPolicyDoc is the part of a data protection policy SNS requires.
type dataProtectionPolicyDoc struct {
	Name      string            `json:"Name"`
	Version   string            `json:"Version"`
	Statement []json.RawMessage `json:"Statement"`
}

// PutDataProtectionPolicy stores the topic's data protection policy, replacing
// any earlier one. As in SNS the policy must be a JSON document with a Name,
// Version and at least one Statement; an empty string clears the policy.
func (m *Mock) PutDataProtectionPolicy(_ context.Context, topicID, policy string) error {
	if !m.topics.Has(topicID) {
		return errors.Newf(errors.NotFound, "topic %q not found", topicID)
	}

	// An empty policy clears it; Terraform's delete of the policy resource sends this.
	if policy == "" {
		m.setDataProtectionPolicy(topicID, "")

		return nil
	}

	var doc dataProtectionPolicyDoc
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: DataProtectionPolicy Reason: policy is not valid JSON")
	}

	if doc.Name == "" || doc.Version == "" || len(doc.Statement) == 0 {
		return errors.New(errors.InvalidArgument,
			"Invalid parameter: DataProtectionPolicy Reason: Name, Version and Statement are required")
	}

	m.setDataProtectionPolicy(topicID, policy)

	return nil
}

// setDataProtectionPolicy stores policy on the topic.
func (m *Mock) setDataProtectionPolicy(topicID, policy string) {
	_, _ = m.topics.Mutate(topicID, func(p **topicData) error {
		(*p).info.DataProtectionPolicy = policy

		return nil
	})
}

// GetDataProtectionPolicy returns the topic's data protection policy, or "" when
// none has been set.
func (m *Mock) GetDataProtectionPolicy(_ context.Context, topicID string) (string, error) {
	td, ok := m.topics.Get(topicID)
	if !ok {
		return "", errors.Newf(errors.NotFound, "topic %q not found", topicID)
	}

	return td.info.DataProtectionPolicy, nil
}
