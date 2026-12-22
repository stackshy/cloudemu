package vault

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Curves an ECDSA key can name.
const (
	CurveP256 = "NIST_P256"
	CurveP384 = "NIST_P384"
	CurveP521 = "NIST_P521"
)

// RSA modulus sizes in bits, and the AES and ECDSA key lengths in bytes. Each modulus
// is passed to rsa.GenerateKey as a constant, so none is ever below 2048 bits.
const (
	rsaBits2048 = 2048
	rsaBits3072 = 3072
	rsaBits4096 = 4096
	bitsPerByte = 8

	lengthAES128 = 16
	lengthAES192 = 24
	lengthAES256 = 32

	lengthP256 = 32
	lengthP384 = 48
	lengthP521 = 66
)

// curveOfLength names the one curve each ECDSA key length belongs to.
//
//nolint:gochecknoglobals // a lookup table, read-only after init.
var curveOfLength = map[int]string{
	lengthP256: CurveP256,
	lengthP384: CurveP384,
	lengthP521: CurveP521,
}

// newMaterial generates the key a version of the given shape holds: raw bytes
// for AES, PKCS#8 DER for RSA and ECDSA. RSA generation is slow, so callers do
// not hold mu.
func newMaterial(shape KeyShape) ([]byte, error) {
	var (
		priv crypto.PrivateKey
		err  error
	)

	switch shape.Algorithm {
	case AlgorithmRSA:
		priv, err = newRSAKey(shape.Length)
	case AlgorithmECDSA:
		priv, err = newECDSAKey(shape.Length)
	default:
		return newAESKey(shape.Length), nil
	}

	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "generate %s key: %v", shape.Algorithm, err)
	}

	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "marshal %s key: %v", shape.Algorithm, err)
	}

	return der, nil
}

func newRSAKey(length int) (*rsa.PrivateKey, error) {
	switch length * bitsPerByte {
	case rsaBits4096:
		return rsa.GenerateKey(rand.Reader, rsaBits4096)
	case rsaBits3072:
		return rsa.GenerateKey(rand.Reader, rsaBits3072)
	default:
		return rsa.GenerateKey(rand.Reader, rsaBits2048)
	}
}

// newECDSAKey picks the curve by key length, which CreateKey and Restore keep
// in step with the key's curveId.
func newECDSAKey(length int) (*ecdsa.PrivateKey, error) {
	switch length {
	case lengthP521:
		return ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
	case lengthP384:
		return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	default:
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
}

// newAESKey generates an AES key. Each size is a constant, so a length taken
// from a request never sizes an allocation.
func newAESKey(length int) []byte {
	switch length {
	case lengthAES128:
		return randomBytes(lengthAES128)
	case lengthAES192:
		return randomBytes(lengthAES192)
	default:
		return randomBytes(lengthAES256)
	}
}

// randomBytes returns n random bytes. crypto/rand.Read never returns an error.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	return b
}

// cryptoKey is one key version, resolved for a crypto operation. Its material
// is never modified once set, so it is used without holding mu.
type cryptoKey struct {
	keyID     string
	versionID string
	shape     KeyShape
	material  []byte
	rotated   bool // the key has more than one version
}

// cryptoKeyFor resolves the version of a key a crypto operation runs under, the
// current one when versionID is empty.
func (m *Mock) cryptoKeyFor(keyID, versionID string) (*cryptoKey, error) {
	m.mu.RLock()
	ck, err := m.usableKeyLocked(keyID, versionID)
	m.mu.RUnlock()

	if err != nil || ck.material != nil {
		return ck, err
	}

	// The version came from a snapshot taken before versions held material.
	material, err := newMaterial(ck.shape)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	kv, err := m.keyVersionLocked(keyID, ck.versionID)
	if err != nil {
		return nil, err
	}

	if kv.Material == nil {
		kv.Material = material
	}

	ck.material = kv.Material

	return ck, nil
}

// usableKeyLocked checks that a key, its vault and the version asked for can
// all be used for crypto.
func (m *Mock) usableKeyLocked(keyID, versionID string) (*cryptoKey, error) {
	k, err := m.requireEnabledKeyLocked(keyID)
	if err != nil {
		return nil, err
	}

	// A key can leave PENDING_DELETION while its vault has not.
	err = m.requireActiveVaultLocked(k.VaultID)
	if err != nil {
		return nil, err
	}

	if versionID == "" {
		versionID = k.CurrentVersion
	}

	kv, err := m.keyVersionLocked(keyID, versionID)
	if err != nil {
		return nil, err
	}

	if kv.TimeOfDeletion != "" {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "key version %s is %s", versionID, StatePendingDeletion)
	}

	return &cryptoKey{
		keyID: keyID, versionID: versionID, shape: k.Shape, material: kv.Material, rotated: m.rotatedLocked(keyID),
	}, nil
}

// rotatedLocked reports whether a key has more than one version.
func (m *Mock) rotatedLocked(keyID string) bool {
	versions := 0

	for _, kv := range m.keyVersions.All() {
		if kv.KeyID == keyID {
			versions++
		}
	}

	return versions > 1
}

// fixCurvesLocked corrects the curve of ECDSA keys from a snapshot taken before
// CreateKey checked it, so a key reports the curve its length gives it.
func (m *Mock) fixCurvesLocked() {
	for _, k := range m.keys.All() {
		if curve, ok := curveOfLength[k.Shape.Length]; ok && k.Shape.Algorithm == AlgorithmECDSA {
			k.Shape.CurveID = curve
		}
	}
}

// requireAlgorithm checks that the key is one of the algorithms an operation
// accepts.
func (ck *cryptoKey) requireAlgorithm(operation, want string) error {
	if ck.shape.Algorithm != want {
		return cerrors.Newf(cerrors.InvalidArgument,
			"%s needs an %s key, and key %s is %s", operation, want, ck.keyID, ck.shape.Algorithm)
	}

	return nil
}

// privateKey parses the material of an RSA or ECDSA version.
func (ck *cryptoKey) privateKey() (any, error) {
	priv, err := x509.ParsePKCS8PrivateKey(ck.material)
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "parse key version %s: %v", ck.versionID, err)
	}

	return priv, nil
}

func (ck *cryptoKey) rsaKey() (*rsa.PrivateKey, error) {
	priv, err := ck.privateKey()
	if err != nil {
		return nil, err
	}

	key, ok := priv.(*rsa.PrivateKey)
	if !ok {
		return nil, cerrors.Newf(cerrors.Internal, "key version %s holds no RSA key", ck.versionID)
	}

	return key, nil
}
