package oci_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/oci"
	"github.com/stackshy/cloudemu/v2/providers/oci/vault"
)

// vaultFault records every driver call and fails the operation it names.
type vaultFault struct {
	seen []string
	fail string
}

func (f *vaultFault) Intercept(ctx context.Context, c *config.Call, next func(context.Context) error) error {
	f.seen = append(f.seen, c.Service+"/"+c.Native+"/"+c.Operation)

	if c.Operation == f.fail {
		return cerrors.New(cerrors.Unavailable, "injected")
	}

	return next(ctx)
}

// TestVaultOperationsRunTheInterceptorChain: a recorder sees, and an injected
// error stops, a read and a write of the vault, key, crypto and secret
// operations of the provider's Vault field.
func TestVaultOperationsRunTheInterceptorChain(t *testing.T) {
	fault := &vaultFault{}
	api := oci.New(config.WithInterceptors(fault)).Vault

	v, err := api.CreateVault(&vault.VaultSpec{DisplayName: "v"})
	require.NoError(t, err)

	k, err := api.CreateKey(&vault.KeySpec{
		VaultID: v.ID, DisplayName: "k", Shape: vault.KeyShape{Algorithm: vault.AlgorithmAES, Length: 32},
	})
	require.NoError(t, err)

	s, err := api.CreateOCISecret(&vault.SecretSpec{VaultID: v.ID, KeyID: k.ID, Name: "s"})
	require.NoError(t, err)

	calls := []struct {
		op   string
		call func() error
	}{
		{"GetVault", func() error { _, err := api.GetVault(v.ID); return err }},
		{"UpdateVault", func() error { _, err := api.UpdateVault(v.ID, vault.Update{}); return err }},
		{"GetKey", func() error { _, err := api.GetKey(k.ID); return err }},
		{"CreateKeyVersion", func() error { _, err := api.CreateKeyVersion(k.ID); return err }},
		{"Encrypt", func() error { _, err := api.Encrypt(&vault.EncryptInput{KeyID: k.ID}); return err }},
		{"GetOCISecret", func() error { _, err := api.GetOCISecret(s.ID); return err }},
		{"UpdateOCISecret", func() error { _, err := api.UpdateOCISecret(s.ID, &vault.SecretUpdate{}); return err }},
		{"GetSecretBundle", func() error { _, err := api.GetSecretBundle(s.ID, vault.BundleSelector{}); return err }},
	}

	for _, tc := range calls {
		t.Run(tc.op, func(t *testing.T) {
			fault.seen, fault.fail = nil, ""

			require.NoError(t, tc.call())
			assert.Equal(t, []string{"secrets/vault/" + tc.op}, fault.seen)

			fault.fail = tc.op
			assert.Equal(t, cerrors.Unavailable, cerrors.GetCode(tc.call()))
		})
	}
}
