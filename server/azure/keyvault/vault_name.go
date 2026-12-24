package keyvault

import "regexp"

// vaultNamePattern is a Key Vault name: 3-24 characters of letters, digits and
// hyphens, starting with a letter and ending with a letter or digit.
var vaultNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]{1,22}[a-zA-Z0-9]$`)

// validVaultName reports whether name follows the Key Vault naming rules,
// including the ban on consecutive hyphens.
func validVaultName(name string) bool {
	return vaultNamePattern.MatchString(name) && !consecutiveHyphens(name)
}

func consecutiveHyphens(name string) bool {
	for i := 1; i < len(name); i++ {
		if name[i] == '-' && name[i-1] == '-' {
			return true
		}
	}

	return false
}
