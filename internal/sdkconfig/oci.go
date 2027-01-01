package sdkconfig

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"

	"github.com/oracle/oci-go-sdk/v65/common"

	"github.com/stackshy/cloudemu/v2/config"
)

const (
	ociUser        = "ocid1.user.oc1..sdk"
	ociRegion      = "us-ashburn-1"
	ociFingerprint = "aa:bb"
	ociKeyBits     = 2048
)

// OCI returns an oci-go-sdk configuration provider for the emulator's default
// tenancy, signed with a throwaway RSA key made for this call. The emulator
// does not verify request signatures. Set the client's Host to the OCI
// listener.
func OCI() (common.ConfigurationProvider, error) {
	key, err := rsa.GenerateKey(rand.Reader, ociKeyBits)
	if err != nil {
		return nil, fmt.Errorf("sdkconfig: generate OCI signing key: %w", err)
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	return common.NewRawConfigurationProvider(config.DefaultTenancyOCID, ociUser, ociRegion, ociFingerprint, string(keyPEM), nil), nil
}
