package keyvault

import (
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
)

// objectNamePattern is the Key Vault rule for secret, key and certificate
// names: 1-127 characters, alphanumerics and dashes only.
var objectNamePattern = regexp.MustCompile(`^[0-9a-zA-Z-]{1,127}$`)

// vaultNamePattern is the vault naming rule: 3-24 characters, alphanumerics
// and dashes, starting with a letter and ending with a letter or digit.
var vaultNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{1,22}[a-zA-Z0-9]$`)

// validateObjectName rejects a secret, key or certificate name Key Vault would
// refuse. Real Key Vault answers 400 BadParameter with this message.
func validateObjectName(name string) error {
	if !objectNamePattern.MatchString(name) {
		return errors.Newf(errors.InvalidArgument, "The request URI contains an invalid name: %s", name)
	}

	return nil
}

// validVaultName reports whether name satisfies the vault naming rule,
// including the ban on consecutive dashes.
func validVaultName(name string) bool {
	return vaultNamePattern.MatchString(name) && !strings.Contains(name, "--")
}
