package gcs

import (
	"encoding/json"
	"net/url"
)

const (
	paramRequestedPolicyVersion = "optionsRequestedPolicyVersion"

	// defaultPolicyVersion is the IAM policy version of a request that names none.
	defaultPolicyVersion = 1
	// conditionalPolicyVersion is the first IAM policy version with conditions.
	conditionalPolicyVersion = 3
)

// requestedPolicyVersion reads optionsRequestedPolicyVersion.
func requestedPolicyVersion(q url.Values) (int64, error) {
	version, err := queryInt64(q, paramRequestedPolicyVersion)
	if err != nil {
		return 0, err
	}

	if version == nil {
		return defaultPolicyVersion, nil
	}

	return *version, nil
}

// hasIAMConditions reports whether any binding of a policy document has a
// condition.
func hasIAMConditions(raw []byte) bool {
	var policy struct {
		Bindings []struct {
			Condition *json.RawMessage `json:"condition"`
		} `json:"bindings"`
	}

	if json.Unmarshal(raw, &policy) != nil {
		return false
	}

	for _, b := range policy.Bindings {
		if b.Condition != nil {
			return true
		}
	}

	return false
}
