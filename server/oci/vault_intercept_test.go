package oci_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/oracle/oci-go-sdk/v65/common"
	"github.com/oracle/oci-go-sdk/v65/keymanagement"
	"github.com/oracle/oci-go-sdk/v65/secrets"
	ocivault "github.com/oracle/oci-go-sdk/v65/vault"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// callLog keeps the operation of every vault call it sees; a create also looks
// its compartment up on the identity service.
type callLog struct {
	mu  sync.Mutex
	ops []string
}

func (l *callLog) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	if c.Native == "vault" {
		l.mu.Lock()
		l.ops = append(l.ops, c.Operation)
		l.mu.Unlock()
	}

	return next(ctx)
}

func (l *callLog) take() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := l.ops
	l.ops = nil

	return out
}

// TestVaultSDKRunsTheInterceptorChain sends a read and a write of the vault,
// key, crypto and secret surfaces through the real SDK: each request is one
// call on the provider's interceptor chain, on the shared address and on a
// vault's own host, and a chaos outage of the service fails it.
func TestVaultSDKRunsTheInterceptorChain(t *testing.T) {
	for _, domain := range []string{"", "kms.localhost"} {
		t.Run("domain="+domain, func(t *testing.T) {
			log, engine := &callLog{}, chaos.New(config.RealClock{})
			d := ociserver.DriversFrom(ociprovider.New(config.WithInterceptors(log, engine)))
			d.KMSEndpointDomain = domain

			ts := httptest.NewServer(ociserver.New(d))
			t.Cleanup(ts.Close)

			requests := vaultSDKRequests(t, ts)

			log.take()

			for _, r := range requests {
				require.NoError(t, r.send(), r.op)
				assert.Equal(t, []string{r.op}, log.take(), "driver calls of one %s request", r.op)
			}

			outage := engine.Apply(chaos.Only(chaos.Filter{Cloud: "oci", Native: "vault"}, chaos.ServiceOutage("", time.Hour)))

			for _, r := range requests {
				t.Run(r.op, func(t *testing.T) {
					requireSDKStatus(t, r.send(), http.StatusServiceUnavailable, "ServiceUnavailable")
				})
			}

			outage.Stop()
			require.NoError(t, requests[0].send())
		})
	}
}

// sdkRequest is one SDK call and the driver operation that serves it.
type sdkRequest struct {
	op   string
	send func() error
}

// vaultSDKRequests creates a vault, a key and a secret, and returns a read and
// a write of each surface on them.
func vaultSDKRequests(t *testing.T, ts *httptest.Server) []sdkRequest {
	t.Helper()

	ctx, cp := context.Background(), sdkConfig(t)
	once := common.RequestMetadata{RetryPolicy: &noRetry}
	compartment := common.String(config.DefaultTenancyOCID)
	content := common.String(base64.StdEncoding.EncodeToString([]byte("hunter2")))

	vault := createSDKVault(t, cp, ts.URL)

	kmsVaults, err := keymanagement.NewKmsVaultClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	kmsVaults.Host = ts.URL

	kms := sdkKMSClient(t, cp, vault)
	kms.HTTPClient = loopbackClient(ts)

	crypto := sdkCryptoClient(t, cp, vault)
	crypto.HTTPClient = loopbackClient(ts)

	key, err := createSDKKey(t, kms)
	require.NoError(t, err)

	sealed, err := crypto.Encrypt(ctx, keymanagement.EncryptRequest{
		EncryptDataDetails: keymanagement.EncryptDataDetails{KeyId: key.Id, Plaintext: content},
	})
	require.NoError(t, err)

	vaults, err := ocivault.NewVaultsClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	vaults.Host = ts.URL

	secret, err := vaults.CreateSecret(ctx, ocivault.CreateSecretRequest{
		CreateSecretDetails: ocivault.CreateSecretDetails{
			CompartmentId: compartment, SecretName: common.String("db-password"), VaultId: vault.Id, KeyId: key.Id,
			SecretContent: ocivault.Base64SecretContentDetails{Content: content},
		},
	})
	require.NoError(t, err)

	bundles, err := secrets.NewSecretsClientWithConfigurationProvider(cp)
	require.NoError(t, err)

	bundles.Host = ts.URL

	return []sdkRequest{
		{"GetVault", func() error {
			_, err := kmsVaults.GetVault(ctx, keymanagement.GetVaultRequest{VaultId: vault.Id, RequestMetadata: once})
			return err
		}},
		{"UpdateVault", func() error {
			_, err := kmsVaults.UpdateVault(ctx, keymanagement.UpdateVaultRequest{
				VaultId: vault.Id, RequestMetadata: once,
				UpdateVaultDetails: keymanagement.UpdateVaultDetails{DisplayName: common.String("renamed")},
			})

			return err
		}},
		{"GetKey", func() error {
			_, err := kms.GetKey(ctx, keymanagement.GetKeyRequest{KeyId: key.Id, RequestMetadata: once})
			return err
		}},
		{"CreateKey", func() error {
			_, err := createSDKKey(t, kms)
			return err
		}},
		{"Encrypt", func() error {
			_, err := crypto.Encrypt(ctx, keymanagement.EncryptRequest{
				EncryptDataDetails: keymanagement.EncryptDataDetails{KeyId: key.Id, Plaintext: content}, RequestMetadata: once,
			})

			return err
		}},
		{"Decrypt", func() error {
			_, err := crypto.Decrypt(ctx, keymanagement.DecryptRequest{
				DecryptDataDetails: keymanagement.DecryptDataDetails{KeyId: key.Id, Ciphertext: sealed.Ciphertext}, RequestMetadata: once,
			})

			return err
		}},
		{"GetOCISecret", func() error {
			_, err := vaults.GetSecret(ctx, ocivault.GetSecretRequest{SecretId: secret.Id, RequestMetadata: once})
			return err
		}},
		{"UpdateOCISecret", func() error {
			_, err := vaults.UpdateSecret(ctx, ocivault.UpdateSecretRequest{
				SecretId: secret.Id, RequestMetadata: once,
				UpdateSecretDetails: ocivault.UpdateSecretDetails{Description: common.String("renamed")},
			})

			return err
		}},
		{"GetSecretBundle", func() error {
			_, err := bundles.GetSecretBundle(ctx, secrets.GetSecretBundleRequest{SecretId: secret.Id, RequestMetadata: once})
			return err
		}},
	}
}
