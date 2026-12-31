package virtualmachines

import (
	"context"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validTestKey is a real OpenSSH authorized_keys line (ed25519), used where a
// test needs key material Azure would accept.
const validTestKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILLQzj6zPrPl44uI8cOTzRFrek7E8SUa9+Dd9cM8MxKv updated@cloudemu"

func TestGeneralizeInstance(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	insts, err := m.RunInstances(ctx, driver.InstanceConfig{ImageID: "img", InstanceType: "Standard_D2s_v3"}, 1)
	require.NoError(t, err)

	id := insts[0].ID

	// A running VM cannot be generalized: Azure requires it to be stopped or
	// deallocated first.
	require.Error(t, m.GeneralizeInstance(ctx, id), "generalize should reject a running VM")

	// Deallocate, then generalize succeeds.
	require.NoError(t, m.Deallocate(ctx, id))
	require.NoError(t, m.GeneralizeInstance(ctx, id))

	got, err := m.DescribeInstances(ctx, []string{id}, nil)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.True(t, got[0].Generalized, "instance should be generalized")

	// Idempotent.
	require.NoError(t, m.GeneralizeInstance(ctx, id))

	// Missing instance.
	assert.Error(t, m.GeneralizeInstance(ctx, "vm-missing"))
}

func TestGrantAndRevokeDiskAccess(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	vol, err := m.CreateVolume(ctx, driver.VolumeConfig{Size: 64})
	require.NoError(t, err)

	sas, err := m.GrantDiskAccess(ctx, vol.ID, "Read", 300)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(sas, "https://"), "SAS should be an https URI: %s", sas)
	assert.Contains(t, sas, "sp=r")
	assert.Contains(t, sas, "se=")
	assert.Contains(t, sas, "st=")

	// Write access grants read+write.
	wsas, err := m.GrantDiskAccess(ctx, vol.ID, "Write", 60)
	require.NoError(t, err)
	assert.Contains(t, wsas, "sp=rw")

	require.NoError(t, m.RevokeDiskAccess(ctx, vol.ID))

	// Missing disk.
	_, err = m.GrantDiskAccess(ctx, "disk-missing", "Read", 300)
	assert.Error(t, err)
	assert.Error(t, m.RevokeDiskAccess(ctx, "disk-missing"))
}

func TestUpdateKeyPair(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "k1", Tags: map[string]string{"env": "test"}})
	require.NoError(t, err)

	newKey := validTestKey
	updated, err := m.UpdateKeyPair(ctx, "k1", &newKey, map[string]string{"team": "infra"})
	require.NoError(t, err)
	assert.Equal(t, newKey, updated.PublicKey)
	assert.Equal(t, "infra", updated.Tags["team"])
	_, hadEnv := updated.Tags["env"]
	assert.False(t, hadEnv, "replaced tags should not retain env")

	// Nil publicKey leaves the key material unchanged.
	again, err := m.UpdateKeyPair(ctx, "k1", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, newKey, again.PublicKey)

	// Missing key.
	_, err = m.UpdateKeyPair(ctx, "missing", &newKey, nil)
	assert.Error(t, err)
}

// publicKeyTagName mirrors the tag the ARM sshPublicKeys wire handler records
// the public key under; CreateKeyPair receives the key through it.
const publicKeyTagName = "cloudemu:publicKey"

// TestValidateSSHPublicKey pins the single-line rule: ssh.ParseAuthorizedKey
// reads a whole authorized_keys file (skipping junk lines, stopping at the
// first key), so a value is one key only when, past trailing newlines, it is
// a single line that parses with no options and no remainder. An empty value
// (no key material supplied) stays allowed.
func TestValidateSSHPublicKey(t *testing.T) {
	cases := []struct {
		name      string
		publicKey string
		wantErr   bool
	}{
		{"empty", "", false},
		{"valid single line", validTestKey, false},
		{"valid with trailing newline", validTestKey + "\n", false},
		{"junk line before key", "hello\n" + validTestKey, true},
		{"two keys", validTestKey + "\n" + validTestKey, true},
		{"key after blank lines", validTestKey + "\n\n" + validTestKey, true},
		{"leading newline", "\n" + validTestKey, true},
		{"only newline", "\n", true},
		{"authorized_keys options", "restrict,pty " + validTestKey, true},
		{"not a key", "hello", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSSHPublicKey(tc.publicKey)
			if tc.wantErr && !cerrors.IsInvalidArgument(err) {
				t.Errorf("validateSSHPublicKey(%q) = %v, want InvalidArgument", tc.publicKey, err)
			}

			if !tc.wantErr && err != nil {
				t.Errorf("validateSSHPublicKey(%q) = %v, want nil", tc.publicKey, err)
			}
		})
	}
}

// TestCreateKeyPairRejectsInvalidPublicKey proves a create whose public key
// (carried in the wire tag) is not a valid SSH public key is refused with
// InvalidArgument and stores nothing, while a valid key — or none at all —
// is accepted.
func TestCreateKeyPairRejectsInvalidPublicKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateKeyPair(ctx, driver.KeyPairConfig{
		Name: "bad",
		Tags: map[string]string{publicKeyTagName: "hello"},
	})
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v, want InvalidArgument", err)

	_, err = m.GetKeyPairScoped(ctx, "", "", "bad")
	assert.True(t, cerrors.IsNotFound(err), "refused create stored a key: %v", err)

	_, err = m.CreateKeyPair(ctx, driver.KeyPairConfig{
		Name: "good",
		Tags: map[string]string{publicKeyTagName: validTestKey},
	})
	require.NoError(t, err)

	// No public key at all keeps working (the provider mints its own).
	_, err = m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "nokey"})
	require.NoError(t, err)
}

// TestUpdateKeyPairRejectsInvalidPublicKey proves an update with a key that
// is not a valid SSH public key is refused with InvalidArgument and leaves
// the stored key material and tags untouched.
func TestUpdateKeyPairRejectsInvalidPublicKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "k1", Tags: map[string]string{"env": "test"}})
	require.NoError(t, err)

	before, err := m.GetKeyPairScoped(ctx, "", "", "k1")
	require.NoError(t, err)

	bad := "hello"
	_, err = m.UpdateKeyPair(ctx, "k1", &bad, map[string]string{"team": "infra"})
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v, want InvalidArgument", err)

	after, err := m.GetKeyPairScoped(ctx, "", "", "k1")
	require.NoError(t, err)
	assert.Equal(t, before.PublicKey, after.PublicKey)
	assert.Equal(t, "test", after.Tags["env"])

	_, hadTeam := after.Tags["team"]
	assert.False(t, hadTeam, "refused update changed the tags")
}
