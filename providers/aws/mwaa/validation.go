package mwaa

import (
	"encoding/json"
	"regexp"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/mwaa/driver"
)

// environmentSubnets is the fixed number of subnets of an environment.
const environmentSubnets = 2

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

	return validateNetwork(in.Config[fieldNetworkConfiguration])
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
