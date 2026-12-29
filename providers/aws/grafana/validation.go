package grafana

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/grafana/driver"
)

// Length limits from the Amazon Managed Grafana API model.
const (
	minConfigurationLen = 2
	maxConfigurationLen = 65536
	maxAPIKeyNameLen    = 100
	maxAccountNameLen   = 128 // service accounts and their tokens
	maxGrafanaTokenLen  = 36
	maxSamlValueLen     = 256
	maxIdpMetadataURL   = 2048
	maxDescriptionLen   = 2048
	maxTags             = 50
	maxTagKeyLen        = 128
	maxTagValueLen      = 256

	// maxLoginValidity is 30 days in minutes, the documented maximum.
	maxLoginValidity = 30 * 24 * 60

	// maxSecondsToLive is the 30 day limit on API keys and tokens.
	maxSecondsToLive = 2592000
)

// workspaceNamePattern is the documented format of a workspace name.
var workspaceNamePattern = regexp.MustCompile(`^[a-zA-Z0-9\-._~]{1,255}$`)

// validateNaming checks the name and description that create and update share. A
// nil value was omitted.
func validateNaming(name, description *string) error {
	if name != nil && !workspaceNamePattern.MatchString(*name) {
		return validation("workspaceName", "workspaceName must match the pattern [a-zA-Z0-9-._~]{1,255}")
	}

	if description == nil {
		return nil
	}

	return validateLength("workspaceDescription", *description, 0, maxDescriptionLen)
}

func validateTags(tags map[string]string) error {
	const field = "tags"

	if len(tags) > maxTags {
		return validation(field, "%s must have at most %d items", field, maxTags)
	}

	for k, v := range tags {
		if err := validateLength(field, k, 1, maxTagKeyLen); err != nil {
			return err
		}

		if err := validateLength(field, v, 0, maxTagValueLen); err != nil {
			return err
		}
	}

	return nil
}

// validateEnum reports whether value is one of the allowed values.
func validateEnum(field, value string, allowed ...string) error {
	if slices.Contains(allowed, value) {
		return nil
	}

	return validation(field, "%s must be one of [%s], got %q", field, strings.Join(allowed, ", "), value)
}

// validateOptionalEnum validates an update field that may be omitted.
func validateOptionalEnum(field string, value *string, allowed ...string) error {
	if value == nil {
		return nil
	}

	return validateEnum(field, *value, allowed...)
}

func validateRole(field, role string) error {
	return validateEnum(field, role, driver.RoleAdmin, driver.RoleEditor, driver.RoleViewer)
}

func validateLength(field, value string, minLen, maxLen int) error {
	if n := utf8.RuneCountInString(value); n < minLen || n > maxLen {
		return validation(field, "%s must be between %d and %d characters long", field, minLen, maxLen)
	}

	return nil
}

func validateSecondsToLive(seconds int32) error {
	if seconds < 1 || seconds > maxSecondsToLive {
		return validation("secondsToLive", "secondsToLive must be between 1 and %d", maxSecondsToLive)
	}

	return nil
}

func validateAuthProviders(providers []string) error {
	const field = "authenticationProviders"

	if len(providers) == 0 {
		return validation(field, "%s is required", field)
	}

	for _, p := range providers {
		if err := validateEnum(field, p, driver.AuthAWSSSO, driver.AuthSAML); err != nil {
			return err
		}
	}

	return nil
}

// validateConfiguration checks a workspace configuration string, which the API
// model types as application/json.
func validateConfiguration(configuration string) error {
	const field = "configuration"

	if err := validateLength(field, configuration, minConfigurationLen, maxConfigurationLen); err != nil {
		return err
	}

	if !json.Valid([]byte(configuration)) {
		return validation(field, "%s must be valid JSON", field)
	}

	return nil
}

func validateSaml(c *driver.SamlConfiguration) error {
	if (c.IdpMetadata.URL == "") == (c.IdpMetadata.XML == "") {
		return validation("samlConfiguration.idpMetadata", "idpMetadata must have exactly one of url and xml")
	}

	if len(c.IdpMetadata.URL) > maxIdpMetadataURL {
		return validation("samlConfiguration.idpMetadata.url", "url must be at most %d characters long", maxIdpMetadataURL)
	}

	if c.LoginValidityDuration < 0 || c.LoginValidityDuration > maxLoginValidity {
		return validation("samlConfiguration.loginValidityDuration",
			"loginValidityDuration must be at most %d minutes", maxLoginValidity)
	}

	a := &c.AssertionAttributes
	for _, v := range []string{a.Email, a.Groups, a.Login, a.Name, a.Org, a.Role} {
		if err := validateLength("samlConfiguration.assertionAttributes", v, 0, maxSamlValueLen); err != nil {
			return err
		}
	}

	if err := validateSamlValues("samlConfiguration.allowedOrganizations", c.AllowedOrganizations); err != nil {
		return err
	}

	if err := validateSamlValues("samlConfiguration.roleValues.admin", c.RoleValues.Admin); err != nil {
		return err
	}

	return validateSamlValues("samlConfiguration.roleValues.editor", c.RoleValues.Editor)
}

func validateSamlValues(field string, values []string) error {
	for _, v := range values {
		if err := validateLength(field, v, 1, maxSamlValueLen); err != nil {
			return err
		}
	}

	return nil
}
