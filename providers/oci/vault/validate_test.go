package vault

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

func ptr[T any](v T) *T { return &v }

func errOf[T any](_ T, err error) error { return err }

// The library refuses what the API refuses, with the same message.
func TestInvalidInput(t *testing.T) {
	m := newTestMock()
	ctx := t.Context()

	const noTags = "definedTags is not emulated: CloudEmu models no tag namespaces, use freeformTags"

	secret := &driver.OCISecretSpec{CompartmentID: "c", Content: []byte("v"), ContentType: "TEXT"}

	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{"vault with defined tags", errOf(m.CreateVault(ctx, &driver.OCIVaultSpec{Unsupported: []string{"definedTags"}})), noTags},
		{"vault from a file", errOf(m.UpdateVault(ctx, "v", driver.OCIVaultUpdate{Unsupported: []string{"restoreFromFile"}})),
			"restoreFromFile is not emulated"},
		{"vault without a compartment", errOf(m.CreateVault(ctx, &driver.OCIVaultSpec{DisplayName: "v"})), "compartmentId is required"},
		{"key with a state", errOf(m.CreateKey(ctx, &driver.OCIKeySpec{Unsupported: []string{"desiredState"}})), "desiredState is not emulated"},
		{"key without a compartment", errOf(m.CreateKey(ctx, &driver.OCIKeySpec{Shape: aesShape})), "compartmentId is required"},
		{"key without a shape", errOf(m.CreateKey(ctx, &driver.OCIKeySpec{CompartmentID: "c"})), "keyShape is required"},
		{"new shape for a key", errOf(m.UpdateKey(ctx, "k", driver.OCIVaultUpdate{KeyShape: &driver.OCIKeyShape{}})),
			"keyShape cannot be changed after a key is created"},
		{"secret with rules", errOf(m.CreateOCISecret(ctx, &driver.OCISecretSpec{Unsupported: []string{"secretRules"}})),
			"secretRules is not emulated"},
		{"secret without a compartment", errOf(m.CreateOCISecret(ctx, &driver.OCISecretSpec{})), "compartmentId is required"},
		{"secret without content", errOf(m.CreateOCISecret(ctx, &driver.OCISecretSpec{CompartmentID: "c"})), "secretContent is required"},
		{"secret in plain text", errOf(m.CreateOCISecret(ctx, secret)),
			"secretContent.contentType TEXT is not supported; only BASE64 is"},
		{"new key for a secret", errOf(m.UpdateOCISecret(ctx, "s", &driver.OCISecretUpdate{KeyID: "k"})), "keyId cannot be changed on update"},
		{"move of a vault to nowhere", errOf(m.ChangeVaultCompartment(ctx, "v", "", "")), "compartmentId is required"},
		{"move of a key to nowhere", errOf(m.ChangeKeyCompartment(ctx, "k", "", "")), "compartmentId is required"},
		{"move of a secret to nowhere", errOf(m.ChangeSecretCompartment(ctx, "s", "", "")), "compartmentId is required"},
		{"encrypt without a key", errOf(m.Encrypt(ctx, &driver.OCIEncryptInput{})), "keyId is required"},
		{"encrypt nothing", errOf(m.Encrypt(ctx, &driver.OCIEncryptInput{KeyID: "k"})), "plaintext is required"},
		{"decrypt nothing", errOf(m.Decrypt(ctx, &driver.OCIDecryptInput{KeyID: "k"})), "ciphertext is required"},
		{"data key without a shape", errOf(m.GenerateDataKey(ctx, &driver.OCIDataKeyInput{KeyID: "k"})), "keyShape is required"},
		{"data key without a choice", errOf(m.GenerateDataKey(ctx, &driver.OCIDataKeyInput{KeyID: "k", Shape: aesShape})),
			"includePlaintextKey is required"},
		{"sign without an algorithm", errOf(m.Sign(ctx, &driver.OCISignInput{KeyID: "k"})), "signingAlgorithm is required"},
		{"sign nothing", errOf(m.Sign(ctx, &driver.OCISignInput{KeyID: "k", Algorithm: "a"})), "message is required"},
		{"verify without a version", errOf(m.Verify(ctx, &driver.OCISignInput{KeyID: "k", Algorithm: "a", Message: []byte("m")}, nil)),
			"keyVersionId is required"},
		{"verify without a signature", errOf(m.Verify(ctx, &driver.OCISignInput{
			KeyID: "k", KeyVersionID: "1", Algorithm: "a", Message: []byte("m"),
		}, nil)), "signature is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, cerrors.InvalidArgument, cerrors.GetCode(tt.err))
			assert.Equal(t, tt.want, cerrors.Message(tt.err))
		})
	}
}

// The plaintext of a data key goes out only to a caller that asked for it.
func TestDataKeyWithoutPlaintext(t *testing.T) {
	m := newTestMock()
	_, keyID := newVaultAndKey(t, m, testCompartment)

	dk, err := m.GenerateDataKey(t.Context(), &driver.OCIDataKeyInput{KeyID: keyID, Shape: aesShape, IncludePlaintext: ptr(false)})
	require.NoError(t, err)
	assert.Nil(t, dk.Plaintext)
	assert.NotEmpty(t, dk.Ciphertext)
}
