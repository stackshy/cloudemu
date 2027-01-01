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

// validTestKeyB is a second valid ed25519 line, for replace transitions.
const validTestKeyB = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINy3X3H0rY6nziWFtSMRfv58ReXKe8wnX2NdCOHeqwz6 other@cloudemu"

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
// first key), so a value is one key only when, past a single trailing line
// ending, it is a single line that parses with no options and no remainder.
// An empty value (no key material supplied) stays allowed.
func TestValidateSSHPublicKey(t *testing.T) {
	cases := []struct {
		name      string
		publicKey string
		wantErr   bool
	}{
		{"empty", "", false},
		{"valid single line", validTestKey, false},
		{"valid with trailing newline", validTestKey + "\n", false},
		{"valid with trailing CRLF", validTestKey + "\r\n", false},
		{"key with blank line after", validTestKey + "\n\n", true},
		{"key with two CRLF", validTestKey + "\r\n\r\n", true},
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

// TestCreateOrUpdateKeyPairScoped pins the scoped PUT operation: it creates
// or replaces in one call, validates the supplied key before mutating (a
// refused call leaves a stored key and its tags exactly as they were), and
// a keyless call stores no key material (a keyless replace drops the
// previously supplied key).
func TestCreateOrUpdateKeyPairScoped(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const (
		sub = "sub-1"
		rg  = "rg-1"
	)

	bad := "hello"

	// Invalid key on a new name: refused, nothing stored.
	_, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "kbad", &bad, map[string]string{"env": "test"})
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err), "got %v, want InvalidArgument", err)

	_, err = m.GetKeyPairScoped(ctx, sub, rg, "kbad")
	assert.True(t, cerrors.IsNotFound(err), "refused create stored a key: %v", err)

	// Create with a valid key: scope and key are recorded in the tags.
	keyA := validTestKey

	created, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyA, map[string]string{"env": "test"})
	require.NoError(t, err)
	assert.Equal(t, validTestKey, created.PublicKey)
	assert.Equal(t, validTestKey, created.Tags[publicKeyTagName])
	assert.Equal(t, "test", created.Tags["env"])
	assert.Equal(t, sub, created.Tags[subTag])
	assert.Equal(t, rg, created.Tags[rgTag])

	before, err := m.GetKeyPairScoped(ctx, sub, rg, "k1")
	require.NoError(t, err)

	// Invalid (and multiline) replaces are refused with the stored key and
	// tags untouched.
	for _, refused := range []string{bad, "hello\n" + validTestKey} {
		_, err = m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &refused, map[string]string{"team": "infra"})
		require.Error(t, err)
		assert.True(t, cerrors.IsInvalidArgument(err), "got %v, want InvalidArgument", err)

		after, gerr := m.GetKeyPairScoped(ctx, sub, rg, "k1")
		require.NoError(t, gerr)
		assert.Equal(t, before.PublicKey, after.PublicKey)
		assert.Equal(t, before.Tags, after.Tags)
	}

	// A valid replace updates the key material and replaces the tags.
	keyB := validTestKeyB

	replaced, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyB, map[string]string{"team": "infra"})
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, replaced.PublicKey)
	assert.Equal(t, validTestKeyB, replaced.Tags[publicKeyTagName])
	assert.Equal(t, "infra", replaced.Tags["team"])

	_, hasEnv := replaced.Tags["env"]
	assert.False(t, hasEnv, "replace must replace tags wholesale: %v", replaced.Tags)

	// A keyless replace drops the supplied key material entirely.
	replaced, err = m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", nil, map[string]string{"team": "x"})
	require.NoError(t, err)

	_, hasKey := replaced.Tags[publicKeyTagName]
	assert.False(t, hasKey, "keyless replace kept the publicKey tag: %v", replaced.Tags)
	assert.Equal(t, "mock-public-key-k1", replaced.PublicKey)
	assert.Equal(t, "x", replaced.Tags["team"])

	// A keyless create works and stores no key material.
	created, err = m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k2", nil, map[string]string{"env": "test"})
	require.NoError(t, err)

	_, hasKey = created.Tags[publicKeyTagName]
	assert.False(t, hasKey, "keyless create stored a publicKey tag: %v", created.Tags)
	assert.Equal(t, "mock-public-key-k2", created.PublicKey)
}

// TestCreateOrUpdateKeyPairScopedStripsCallerScopeTags proves the resolved
// scope is authoritative: a caller-supplied cloudemu:azureSub/azureRG tag
// never relocates the key, so with an empty subscription the key lands in
// the provider's default subscription and stays reachable (and replaceable)
// under the same arguments.
func TestCreateOrUpdateKeyPairScopedStripsCallerScopeTags(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	keyA := validTestKey

	created, err := m.CreateOrUpdateKeyPairScoped(ctx, "", "rg-1", "k1", &keyA, map[string]string{
		subTag: "other-sub",
		rgTag:  "other-rg",
		"env":  "test",
	})
	require.NoError(t, err)
	assert.Equal(t, "test-sub", created.Tags[subTag], "default subscription must win over a caller tag")
	assert.Equal(t, "rg-1", created.Tags[rgTag], "the argument resource group must win over a caller tag")
	assert.Equal(t, validTestKey, created.PublicKey)

	got, err := m.GetKeyPairScoped(ctx, "", "rg-1", "k1")
	require.NoError(t, err)
	assert.Equal(t, validTestKey, got.PublicKey)

	// A repeat call with the same arguments updates in place.
	keyB := validTestKeyB

	again, err := m.CreateOrUpdateKeyPairScoped(ctx, "", "rg-1", "k1", &keyB, nil)
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, again.PublicKey)
	assert.Equal(t, "test-sub", again.Tags[subTag])
}

// TestUpdateKeyPairScopedTagsOnlyCannotRestoreStaleKeyTag pins the tags-only
// PATCH race deterministically: a merged tag set computed earlier (publicKey
// tag A) applied after a PUT installed key B must not resurrect tag A over
// stored key B.
func TestUpdateKeyPairScopedTagsOnlyCannotRestoreStaleKeyTag(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const (
		sub = "sub-1"
		rg  = "rg-1"
	)

	keyA := validTestKey

	_, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyA, map[string]string{"env": "test"})
	require.NoError(t, err)

	// The merged tags a tags-only PATCH computed while key A was current.
	stale := map[string]string{
		"env":            "test",
		publicKeyTagName: validTestKey,
		subTag:           sub,
		rgTag:            rg,
	}

	keyB := validTestKeyB

	_, err = m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyB, map[string]string{"team": "infra"})
	require.NoError(t, err)

	updated, err := m.UpdateKeyPairScoped(ctx, sub, rg, "k1", nil, stale)
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, updated.PublicKey)
	assert.Equal(t, validTestKeyB, updated.Tags[publicKeyTagName], "tags-only update restored a stale publicKey tag")

	got, err := m.GetKeyPairScoped(ctx, sub, rg, "k1")
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, got.PublicKey)
	assert.Equal(t, validTestKeyB, got.Tags[publicKeyTagName])

	// A tags carrying no publicKey tag at all likewise records the stored key.
	updated, err = m.UpdateKeyPairScoped(ctx, sub, rg, "k1", nil, map[string]string{"team": "x"})
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, updated.Tags[publicKeyTagName])
}

// TestUpdateKeyPairScopedNilTagsWithNewKey proves a direct scoped update
// with a new key and nil tags (keep the stored tags) still records the new
// key in the publicKey tag, creating the tag map when the stored key has
// none — otherwise a later GET returns the replaced key's tag.
func TestUpdateKeyPairScopedNilTagsWithNewKey(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const (
		sub = "sub-1"
		rg  = "rg-1"
	)

	keyA := validTestKey

	_, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyA, map[string]string{"env": "test"})
	require.NoError(t, err)

	keyB := validTestKeyB

	updated, err := m.UpdateKeyPairScoped(ctx, sub, rg, "k1", &keyB, nil)
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, updated.PublicKey)
	assert.Equal(t, validTestKeyB, updated.Tags[publicKeyTagName])
	assert.Equal(t, "test", updated.Tags["env"], "nil tags must keep the stored tags")

	got, err := m.GetKeyPairScoped(ctx, sub, rg, "k1")
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, got.Tags[publicKeyTagName])

	// A stored key with no tags at all gains the tag map on such an update.
	_, err = m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "k2"})
	require.NoError(t, err)

	updated, err = m.UpdateKeyPairScoped(ctx, "", "", "k2", &keyB, nil)
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, updated.PublicKey)
	assert.Equal(t, validTestKeyB, updated.Tags[publicKeyTagName])
}

// TestGenerateKeyPairScopedSyncsPublicKeyTag proves a generated key replaces
// the publicKey tag in the same step, in both orders that used to resurrect
// the replaced key on read: PUT with a key then generate, and keyless
// create then a tags-only update then generate.
func TestGenerateKeyPairScopedSyncsPublicKeyTag(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	const (
		sub = "sub-1"
		rg  = "rg-1"
	)

	keyA := validTestKey

	_, err := m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k1", &keyA, map[string]string{"env": "test"})
	require.NoError(t, err)

	generated, err := m.GenerateKeyPairScoped(ctx, sub, rg, "k1")
	require.NoError(t, err)
	require.NotEmpty(t, generated.PublicKey)
	assert.NotEqual(t, validTestKey, generated.PublicKey)

	got, err := m.GetKeyPairScoped(ctx, sub, rg, "k1")
	require.NoError(t, err)
	assert.Equal(t, generated.PublicKey, got.PublicKey)
	assert.Equal(t, generated.PublicKey, got.Tags[publicKeyTagName], "generate left the PUT key in the publicKey tag")

	// Keyless create, then a tags-only update (which records the placeholder
	// the provider minted), then generate: reads must return the generated
	// key, not the placeholder.
	_, err = m.CreateOrUpdateKeyPairScoped(ctx, sub, rg, "k2", nil, map[string]string{"env": "test"})
	require.NoError(t, err)

	_, err = m.UpdateKeyPairScoped(ctx, sub, rg, "k2", nil, map[string]string{"team": "infra"})
	require.NoError(t, err)

	generated, err = m.GenerateKeyPairScoped(ctx, sub, rg, "k2")
	require.NoError(t, err)
	require.NotEmpty(t, generated.PublicKey)
	assert.NotEqual(t, "mock-public-key-k2", generated.PublicKey)

	got, err = m.GetKeyPairScoped(ctx, sub, rg, "k2")
	require.NoError(t, err)
	assert.Equal(t, generated.PublicKey, got.PublicKey)
	assert.Equal(t, generated.PublicKey, got.Tags[publicKeyTagName], "generate left the placeholder in the publicKey tag")
}

// TestUpdateKeyPairAfterGenerateSyncsPublicKeyTag proves the unscoped
// UpdateKeyPair re-derives the publicKey tag from the stored key, like the
// scoped writer: after a generate, readers prefer the tag over PublicKey,
// so an update supplying a new key, a tags-only update, or both must leave
// the tag recording the stored key — not the generated one it still held.
func TestUpdateKeyPairAfterGenerateSyncsPublicKeyTag(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()

	_, err := m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "k1"})
	require.NoError(t, err)

	generated, err := m.GenerateKeyPair(ctx, "k1")
	require.NoError(t, err)
	require.NotEmpty(t, generated.PublicKey)

	keyB := validTestKeyB

	updated, err := m.UpdateKeyPair(ctx, "k1", &keyB, nil)
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, updated.PublicKey)
	assert.Equal(t, validTestKeyB, updated.Tags[publicKeyTagName],
		"update with a new key left the generated key in the publicKey tag")

	got, err := m.GetKeyPairScoped(ctx, "", "", "k1")
	require.NoError(t, err)
	assert.Equal(t, validTestKeyB, got.Tags[publicKeyTagName])

	// A tags-only update after a generate records the generated key, so the
	// replaced tag set cannot drop it.
	_, err = m.CreateKeyPair(ctx, driver.KeyPairConfig{Name: "k2"})
	require.NoError(t, err)

	generated, err = m.GenerateKeyPair(ctx, "k2")
	require.NoError(t, err)
	require.NotEmpty(t, generated.PublicKey)

	updated, err = m.UpdateKeyPair(ctx, "k2", nil, map[string]string{"team": "infra"})
	require.NoError(t, err)
	assert.Equal(t, generated.PublicKey, updated.PublicKey)
	assert.Equal(t, generated.PublicKey, updated.Tags[publicKeyTagName],
		"tags-only update dropped the generated key from the publicKey tag")
	assert.Equal(t, "infra", updated.Tags["team"])

	// A new key together with tags records that key and keeps the tags.
	keyA := validTestKey

	updated, err = m.UpdateKeyPair(ctx, "k1", &keyA, map[string]string{"team": "x"})
	require.NoError(t, err)
	assert.Equal(t, validTestKey, updated.PublicKey)
	assert.Equal(t, validTestKey, updated.Tags[publicKeyTagName])
	assert.Equal(t, "x", updated.Tags["team"])
}
