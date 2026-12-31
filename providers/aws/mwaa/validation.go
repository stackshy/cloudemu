package mwaa

import (
	"encoding/json"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/mwaa/driver"
)

// environmentSubnets is the fixed number of subnets of an environment.
const environmentSubnets = 2

// Worker counts the environment scales between, carried verbatim in Config.
const (
	fieldMinWorkers = "MinWorkers"
	fieldMaxWorkers = "MaxWorkers"
)

var environmentNameRE = regexp.MustCompile(`^[a-zA-Z][0-9a-zA-Z_-]{0,79}$`)

// validateCreate checks the name and the required members of CreateEnvironment.
func validateCreate(in *driver.CreateEnvironmentInput) error {
	if in.Name == "" {
		return validation("Name is required")
	}

	if !environmentNameRE.MatchString(in.Name) {
		return validation("Name must have 1 to 80 characters and match [a-zA-Z][0-9a-zA-Z-_]*")
	}

	for _, field := range []string{fieldExecutionRoleArn, fieldSourceBucketArn} {
		v, err := requiredString(in.Config, field)
		if err != nil {
			return err
		}

		if v == "" {
			return validation("%s must not be empty", field)
		}
	}

	// DagS3Path has a minimum length of 0.
	if _, err := requiredString(in.Config, fieldDagS3Path); err != nil {
		return err
	}

	if err := validateWorkerLimits(in.Config[fieldMinWorkers], in.Config[fieldMaxWorkers]); err != nil {
		return err
	}

	return validateNetwork(in.Config[fieldNetworkConfiguration])
}

// validateWorkerLimits refuses a minimum number of workers above the maximum.
// AWS scales the workers between the two, so the pair has to be ordered; a
// member that is absent or null is unknown, and then the other one is accepted
// as it stands.
func validateWorkerLimits(minRaw, maxRaw json.RawMessage) error {
	minWorkers, minOK := workerLimit(minRaw)
	maxWorkers, maxOK := workerLimit(maxRaw)

	if minOK && maxOK && minWorkers > maxWorkers {
		return validation("%s must not be higher than %s", fieldMinWorkers, fieldMaxWorkers)
	}

	return nil
}

// workerLimit reads a worker count. A member that is absent, null or not a
// number is unknown, which validateWorkerLimits lets through.
func workerLimit(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}

	var v *float64
	if json.Unmarshal(raw, &v) != nil || v == nil {
		return 0, false
	}

	return *v, true
}

// workerLimitField is the member an update supplies, or the stored one when the
// PATCH leaves it out: AWS compares the pair the environment would have after
// the update, and a PATCH may send only one of the two.
func workerLimitField(incoming, stored map[string]json.RawMessage, field string) json.RawMessage {
	if raw := incoming[field]; len(raw) > 0 {
		return raw
	}

	return stored[field]
}

// requiredString reads a string member that must be present and not null.
func requiredString(cfg map[string]json.RawMessage, field string) (string, error) {
	var v *string
	if raw := cfg[field]; len(raw) > 0 && json.Unmarshal(raw, &v) != nil {
		return "", validation("%s must be a string", field)
	}

	if v == nil {
		return "", validation("%s is required", field)
	}

	return *v, nil
}

func validateNetwork(raw json.RawMessage) error {
	var network *struct {
		SubnetIDs []string `json:"SubnetIds"`
	}

	if len(raw) > 0 && json.Unmarshal(raw, &network) != nil {
		return validation("%s is not valid", fieldNetworkConfiguration)
	}

	if network == nil {
		return validation("%s is required", fieldNetworkConfiguration)
	}

	if len(network.SubnetIDs) != environmentSubnets {
		return validation("%s must have exactly %d SubnetIds", fieldNetworkConfiguration, environmentSubnets)
	}

	if slices.Contains(network.SubnetIDs, "") {
		return validation("%s must not have an empty subnet id", fieldNetworkConfiguration)
	}

	return nil
}
