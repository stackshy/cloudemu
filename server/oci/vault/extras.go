package vault

import (
	secretsdriver "github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Extras is everything OCI Vault does that the portable secrets driver's seven
// operations cannot express: the optional OCI capabilities of the secrets
// driver. providers/oci/vault implements them; a driver that does not is
// served 501 for every path this handler claims.
type Extras interface {
	secretsdriver.OCIVaults
	secretsdriver.OCIKeys
	secretsdriver.OCIKeyEndpoints
	secretsdriver.OCICrypto
	secretsdriver.OCISecrets
}
