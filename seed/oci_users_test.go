package seed_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/seed"
)

// newSigningKey returns a new RSA key and the PEM of its public half.
func newSigningKey(t *testing.T) (key *rsa.PrivateKey, public string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	require.NoError(t, err)

	return key, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

// TestOCIUserSignsWithASeededKey: the key id of an OCI config file (tenancy,
// user, fingerprint) names the seeded key.
func TestOCIUserSignsWithASeededKey(t *testing.T) {
	const userID = "ocid1.user.oc1..aaaaaaaaseeded"

	key, public := newSigningKey(t)

	raw, err := json.Marshal(map[string]any{"ociUsers": []map[string]any{{
		"id": userID, "name": "terraform",
		"apiKeys": []string{public},
	}}})
	require.NoError(t, err)

	f, err := seed.Load(raw)
	require.NoError(t, err)

	p := cloudemu.NewOCI()
	target := seed.Target{OCIUsers: p.Identity.Mock}
	require.NoError(t, seed.Apply(t.Context(), f, target))

	keys, err := p.Identity.ListAPIKeys(t.Context(), userID)
	require.NoError(t, err)
	require.Len(t, keys, 1)

	pub, ok := p.Identity.SigningKey(t.Context(), p.TenancyOCID+"/"+userID+"/"+keys[0].Fingerprint)
	require.True(t, ok)
	assert.True(t, key.PublicKey.Equal(pub))

	require.Error(t, seed.Apply(t.Context(), f, target), "the user exists")
	require.NoError(t, seed.Apply(t.Context(), f, target, seed.IgnoreExisting()))
}

// TestOCIUserKeyAddedLater: a key added to the fixtures after the user was made
// is uploaded, with and without an OCID in the fixtures.
func TestOCIUserKeyAddedLater(t *testing.T) {
	for _, id := range []string{"ocid1.user.oc1..aaaaaaaaseeded", ""} {
		p := cloudemu.NewOCI()
		target := seed.Target{OCIUsers: p.Identity.Mock}
		_, first := newSigningKey(t)
		_, second := newSigningKey(t)

		for _, keys := range [][]string{{first}, {first, second}} {
			f := seed.Fixtures{OCIUsers: []seed.OCIUser{{ID: id, Name: "a", APIKeys: keys}}}
			require.NoError(t, seed.Apply(t.Context(), f, target, seed.IgnoreExisting()))
		}

		users, err := p.Identity.ListOCIUsers(t.Context(), "")
		require.NoError(t, err)
		require.Len(t, users, 1)

		keys, err := p.Identity.ListAPIKeys(t.Context(), users[0].ID)
		require.NoError(t, err)
		assert.Len(t, keys, 2)
	}
}

// TestOCIUserCompartment: without a compartment in the target, a user lives in
// the one its provider was built with.
func TestOCIUserCompartment(t *testing.T) {
	const own, given = "ocid1.compartment.oc1..own", "ocid1.compartment.oc1..given"

	for _, tc := range []struct{ target, want string }{{"", own}, {given, given}} {
		p := cloudemu.NewOCI(config.WithCompartmentID(own))
		f := seed.Fixtures{OCIUsers: []seed.OCIUser{{Name: "a"}}}

		for _, d := range []seed.OCIUsers{p.Identity, cloudemu.NewOCI(config.WithCompartmentID(own)).Identity.Mock} {
			require.NoError(t, seed.Apply(t.Context(), f, seed.Target{OCIUsers: d, OCICompartment: tc.target}))

			users, err := d.ListOCIUsers(t.Context(), "")
			require.NoError(t, err)
			require.Len(t, users, 1)
			assert.Equal(t, tc.want, users[0].CompartmentID)
		}
	}
}

func TestOCIUserFixtureErrors(t *testing.T) {
	users := seed.Fixtures{OCIUsers: []seed.OCIUser{{Name: "a"}}}
	require.Error(t, seed.Apply(t.Context(), users, seed.Target{}), "no driver")

	target := seed.Target{OCIUsers: cloudemu.NewOCI().Identity.Mock}
	require.Error(t, seed.Apply(t.Context(), seed.Fixtures{OCIUsers: []seed.OCIUser{{}}}, target), "no name")
	require.Error(t, seed.Apply(t.Context(), seed.Fixtures{OCIUsers: []seed.OCIUser{{Name: "a", APIKeys: []string{"no key"}}}}, target))
}
