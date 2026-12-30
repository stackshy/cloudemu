package driver

import "context"

// OCICryptoEndpoint is the crypto endpoint a request came in on: the
// OCIVaultInfo.EndpointLabel of a vault, which serves that vault's keys only.
// Without a label the endpoint serves every key.
type OCICryptoEndpoint struct{ EndpointLabel string }

// OCIEncryptInput is what Encrypt seals. With an AES key, an empty KeyVersionID
// means the current version and an empty Algorithm AES_256_GCM. An RSA key needs
// the Algorithm, and the KeyVersionID once it has been rotated.
type OCIEncryptInput struct {
	KeyID          string
	KeyVersionID   string
	Algorithm      string
	Plaintext      []byte
	AssociatedData map[string]string
	OCICryptoEndpoint
}

// OCIDecryptInput is what Decrypt opens. CloudEmu's ciphertext names its version
// and algorithm; KeyVersionID and Algorithm, when set, must agree with it. OCI's
// RSA ciphertexts carry neither, so an RSA key needs them as OCIEncryptInput
// does.
type OCIDecryptInput struct {
	KeyID          string
	KeyVersionID   string
	Algorithm      string
	Ciphertext     []byte
	AssociatedData map[string]string
	OCICryptoEndpoint
}

// OCIEncryptedData is a ciphertext and what sealed it.
type OCIEncryptedData struct {
	Ciphertext   []byte
	KeyID        string
	KeyVersionID string
	Algorithm    string
}

// OCIDecryptedData is a plaintext and what had sealed it.
type OCIDecryptedData struct {
	Plaintext    []byte
	KeyID        string
	KeyVersionID string
	Algorithm    string
}

// OCIDataKeyInput describes a data encryption key to generate.
type OCIDataKeyInput struct {
	KeyID          string
	Shape          OCIKeyShape
	AssociatedData map[string]string
	// IncludePlaintext asks for the key in the clear as well. It is required.
	IncludePlaintext *bool
	OCICryptoEndpoint
}

// OCIDataKey is a data encryption key, in the clear and sealed under its master
// encryption key.
type OCIDataKey struct {
	Plaintext  []byte
	Ciphertext []byte
}

// OCISignInput is a message, or its digest, to sign. An empty KeyVersionID means
// the key's current version, and an empty MessageType RAW.
type OCISignInput struct {
	KeyID        string
	KeyVersionID string
	Algorithm    string
	MessageType  string
	Message      []byte
	OCICryptoEndpoint
}

// OCISignedData is a signature and what made it.
type OCISignedData struct {
	Signature    []byte
	KeyID        string
	KeyVersionID string
	Algorithm    string
}

// OCICrypto is an optional capability: the crypto endpoint of an OCI vault.
// Plaintexts, ciphertexts, messages and signatures are raw bytes; the wire layer
// handles base64. providers/oci/vault implements it.
type OCICrypto interface {
	Encrypt(ctx context.Context, in *OCIEncryptInput) (*OCIEncryptedData, error)
	Decrypt(ctx context.Context, in *OCIDecryptInput) (*OCIDecryptedData, error)
	GenerateDataKey(ctx context.Context, in *OCIDataKeyInput) (*OCIDataKey, error)
	Sign(ctx context.Context, in *OCISignInput) (*OCISignedData, error)
	// Verify reports whether signature is valid; a mismatch is not an error.
	Verify(ctx context.Context, in *OCISignInput, signature []byte) (bool, error)
}
