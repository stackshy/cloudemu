package vault

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	_ "crypto/sha256" // registers SHA-224 and SHA-256
	_ "crypto/sha512" // registers SHA-384 and SHA-512

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/ocierr"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Message types: whether a message to sign is the message itself or its digest.
const (
	MessageTypeRaw    = "RAW"
	MessageTypeDigest = "DIGEST"
)

// maxMessageBytes is the largest raw message Sign and Verify take; a longer one
// is passed as its digest.
const maxMessageBytes = 4096

// signingAlgorithm is how one signing algorithm hashes and pads.
type signingAlgorithm struct {
	keyAlgorithm string
	hash         crypto.Hash
	pss          bool
}

//nolint:gochecknoglobals // a lookup table, read-only after init.
var signingAlgorithms = map[string]signingAlgorithm{
	"SHA_224_RSA_PKCS_PSS":   {AlgorithmRSA, crypto.SHA224, true},
	"SHA_256_RSA_PKCS_PSS":   {AlgorithmRSA, crypto.SHA256, true},
	"SHA_384_RSA_PKCS_PSS":   {AlgorithmRSA, crypto.SHA384, true},
	"SHA_512_RSA_PKCS_PSS":   {AlgorithmRSA, crypto.SHA512, true},
	"SHA_224_RSA_PKCS1_V1_5": {AlgorithmRSA, crypto.SHA224, false},
	"SHA_256_RSA_PKCS1_V1_5": {AlgorithmRSA, crypto.SHA256, false},
	"SHA_384_RSA_PKCS1_V1_5": {AlgorithmRSA, crypto.SHA384, false},
	"SHA_512_RSA_PKCS1_V1_5": {AlgorithmRSA, crypto.SHA512, false},
	"ECDSA_SHA_256":          {AlgorithmECDSA, crypto.SHA256, false},
	"ECDSA_SHA_384":          {AlgorithmECDSA, crypto.SHA384, false},
	"ECDSA_SHA_512":          {AlgorithmECDSA, crypto.SHA512, false},
}

// Sign signs a message with the private key of an RSA or ECDSA key version. An
// ECDSA signature is ASN.1 DER.
func (m *Mock) Sign(_ context.Context, in *driver.OCISignInput) (*driver.OCISignedData, error) {
	if err := m.checkSignInput(in); err != nil {
		return nil, err
	}

	op, err := m.prepareSigning(in)
	if err != nil {
		return nil, err
	}

	signature, err := op.sign()
	if err != nil {
		return nil, cerrors.Newf(cerrors.InvalidArgument, "sign with key %s: %v", in.KeyID, err)
	}

	return &driver.OCISignedData{
		Signature: signature, KeyID: op.key.keyID, KeyVersionID: op.key.versionID, Algorithm: in.Algorithm,
	}, nil
}

// Verify reports whether signature is one the key version made for the message.
func (m *Mock) Verify(_ context.Context, in *driver.OCISignInput, signature []byte) (bool, error) {
	if err := m.checkSignInput(in); err != nil {
		return false, err
	}

	if in.KeyVersionID == "" {
		return false, required("keyVersionId")
	}

	if signature == nil {
		return false, required("signature")
	}

	op, err := m.prepareSigning(in)
	if err != nil {
		return false, err
	}

	return op.verify(signature), nil
}

// signing is a digest ready to be signed or verified.
type signing struct {
	key       *cryptoKey
	private   any
	algorithm signingAlgorithm
	digest    []byte
}

// prepareSigning checks a request against the key it names and hashes the
// message unless it is a digest already.
func (m *Mock) prepareSigning(in *driver.OCISignInput) (*signing, error) {
	algorithm, ok := signingAlgorithms[in.Algorithm]
	if !ok {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"signingAlgorithm %q is not one OCI Vault supports", in.Algorithm)
	}

	digest, err := digestOf(in, algorithm.hash)
	if err != nil {
		return nil, err
	}

	ck, err := m.cryptoKeyFor(in.KeyID, in.KeyVersionID)
	if err != nil {
		return nil, err
	}

	err = ck.requireAlgorithm(in.Algorithm, algorithm.keyAlgorithm)
	if err != nil {
		return nil, err
	}

	private, err := ck.privateKey()
	if err != nil {
		return nil, err
	}

	return &signing{key: ck, private: private, algorithm: algorithm, digest: digest}, nil
}

func digestOf(in *driver.OCISignInput, h crypto.Hash) ([]byte, error) {
	switch in.MessageType {
	case "", MessageTypeRaw:
		if len(in.Message) > maxMessageBytes {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"message is over %d bytes; pass its digest with messageType %s", maxMessageBytes, MessageTypeDigest)
		}

		d := h.New()
		d.Write(in.Message)

		return d.Sum(nil), nil
	case MessageTypeDigest:
		if len(in.Message) != h.Size() {
			return nil, cerrors.Newf(cerrors.InvalidArgument,
				"message is %d bytes, not the %d of a digest for %s", len(in.Message), h.Size(), in.Algorithm)
		}

		return in.Message, nil
	default:
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"messageType %q is not one of %s, %s", in.MessageType, MessageTypeRaw, MessageTypeDigest)
	}
}

func (s *signing) sign() ([]byte, error) {
	switch key := s.private.(type) {
	case *rsa.PrivateKey:
		if s.algorithm.pss {
			return rsa.SignPSS(rand.Reader, key, s.algorithm.hash, s.digest, pssOptions())
		}

		return rsa.SignPKCS1v15(rand.Reader, key, s.algorithm.hash, s.digest)
	case *ecdsa.PrivateKey:
		return ecdsa.SignASN1(rand.Reader, key, s.digest)
	default:
		return nil, cerrors.Newf(cerrors.Internal, "unexpected key type %T", key)
	}
}

func (s *signing) verify(signature []byte) bool {
	switch key := s.private.(type) {
	case *rsa.PrivateKey:
		if s.algorithm.pss {
			return rsa.VerifyPSS(&key.PublicKey, s.algorithm.hash, s.digest, signature, pssOptions()) == nil
		}

		return rsa.VerifyPKCS1v15(&key.PublicKey, s.algorithm.hash, s.digest, signature) == nil
	case *ecdsa.PrivateKey:
		return ecdsa.VerifyASN1(&key.PublicKey, s.digest, signature)
	default:
		return false
	}
}

func pssOptions() *rsa.PSSOptions {
	return &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}
}

// checkSignInput checks the fields Sign and Verify share.
func (m *Mock) checkSignInput(in *driver.OCISignInput) error {
	if err := m.checkKeyNamed(in.KeyID, in.OCICryptoEndpoint); err != nil {
		return err
	}

	if err := ocierr.Required("signingAlgorithm", in.Algorithm); err != nil {
		return err
	}

	if in.Message == nil {
		return required("message")
	}

	return nil
}
