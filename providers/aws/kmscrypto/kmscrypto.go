// Package kmscrypto routes Secrets Manager and SSM SecureString values through
// real KMS envelope encryption so their at-rest form is genuine ciphertext and
// their KMS-failure paths are real: a disabled or deleted key makes a read fail
// as it does in AWS.
//
// Encrypt asks KMS for a data key (wrapped under the addressed KMS key), seals
// the value locally with AES-256-GCM under that data key, and returns a
// self-describing blob carrying the wrapped key. Decrypt unwraps the data key
// back through KMS, the step that surfaces a disabled/deleted key, then opens
// the AES-GCM ciphertext. KMS's own crypto (providers/aws/kms) is used as-is and
// never modified.
package kmscrypto

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"strings"
	"sync"

	"github.com/stackshy/cloudemu/v2/errors"
	kmsdriver "github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// Envelope blob layout: magic(1) | wrappedKeyLen(uint32 BE) | wrappedKey |
// nonce(12) | AES-256-GCM ciphertext. The wrapped key is a KMS ciphertext blob
// that names its own key, so Decrypt needs no key id from the caller.
const (
	blobMagic  = 0x01
	nonceSize  = 12
	headerSize = 5 // magic(1) + wrappedKeyLen(4)

	// reservedAliasPrefix marks the AWS-managed aliases KMS won't let callers create.
	reservedAliasPrefix = "alias/aws/"
)

// KMS is the slice of the KMS backend this package needs. The KMS mock
// (*kms.Mock) satisfies it; a data key is minted per value and unwrapped on
// read, and a reserved AWS-managed alias is backed by a key created on demand.
type KMS interface {
	DescribeKey(ctx context.Context, keyID string) (*kmsdriver.KeyMetadata, error)
	CreateKey(ctx context.Context, in kmsdriver.CreateKeyInput) (*kmsdriver.KeyMetadata, error)
	GenerateDataKey(ctx context.Context, in kmsdriver.GenerateDataKeyInput) (*kmsdriver.GenerateDataKeyOutput, error)
	Decrypt(ctx context.Context, in kmsdriver.DecryptInput) (*kmsdriver.DecryptOutput, error)
}

// Envelope encrypts and decrypts secret values through a KMS backend.
type Envelope struct {
	kms KMS

	mu sync.Mutex
	// managed maps a reserved AWS-managed alias (alias/aws/ssm,
	// alias/aws/secretsmanager, ...) to the key created on demand for it, so
	// every value under one alias shares a single key.
	managed map[string]*managedKey
}

// managedKey is the key behind one reserved alias. ready is closed when the
// CreateKey call that makes it returned; id and err are set before that.
type managedKey struct {
	ready chan struct{}
	id    string
	err   error
}

// New wraps a KMS backend as an Envelope encryptor.
func New(k KMS) *Envelope {
	return &Envelope{kms: k, managed: make(map[string]*managedKey)}
}

// DescribeKey passes through to KMS so a caller can validate that an explicit
// KmsKeyId names a real key before adopting it.
func (e *Envelope) DescribeKey(ctx context.Context, keyID string) (*kmsdriver.KeyMetadata, error) {
	return e.kms.DescribeKey(ctx, keyID)
}

// resolveKeyID turns a key reference (key id, ARN, or alias) into a usable key
// id. A reference KMS already resolves is used directly. A reserved AWS-managed
// alias (alias/aws/ssm, alias/aws/secretsmanager, ...) can't be created by
// callers, so it gets a customer-managed key created and cached on demand. Any
// other reference that KMS can't resolve is NotFound, and no key is created.
func (e *Envelope) resolveKeyID(ctx context.Context, keyRef string) (string, error) {
	md, err := e.kms.DescribeKey(ctx, keyRef)
	if err == nil {
		return md.KeyID, nil
	}

	alias, ok := ReservedAlias(keyRef)
	if !ok {
		return "", errors.Newf(errors.NotFound, "key %q not found", keyRef)
	}

	return e.managedKeyID(ctx, alias)
}

// managedKeyID returns the key behind a reserved alias, and creates it when
// there is none or KMS no longer has it. KMS is called without mu; a second
// caller waits for the one that creates the key instead of making another.
func (e *Envelope) managedKeyID(ctx context.Context, alias string) (string, error) {
	for {
		k, create := e.claimManagedKey(alias)
		if create {
			md, err := e.kms.CreateKey(ctx, kmsdriver.CreateKeyInput{Description: "cloudemu managed key for " + alias})
			if err != nil {
				k.err = err
				e.dropManagedKey(alias, k)
			} else {
				k.id = md.KeyID
			}

			close(k.ready)

			return k.id, k.err
		}

		<-k.ready

		if k.err != nil {
			return "", k.err
		}

		if _, err := e.kms.DescribeKey(ctx, k.id); err == nil {
			return k.id, nil
		}

		e.dropManagedKey(alias, k)
	}
}

// claimManagedKey returns the entry of alias; create tells the caller to make
// its key.
func (e *Envelope) claimManagedKey(alias string) (key *managedKey, create bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if k := e.managed[alias]; k != nil {
		return k, false
	}

	key = &managedKey{ready: make(chan struct{})}
	e.managed[alias] = key

	return key, true
}

// dropManagedKey forgets k, unless another caller replaced it already.
func (e *Envelope) dropManagedKey(alias string, k *managedKey) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.managed[alias] == k {
		delete(e.managed, alias)
	}
}

// Encrypt seals plaintext under the key named by keyRef and returns the envelope
// blob. keyRef must be non-empty (callers pass an explicit KmsKeyId or their
// service's default managed alias).
func (e *Envelope) Encrypt(ctx context.Context, keyRef string, plaintext []byte) ([]byte, error) {
	keyID, err := e.resolveKeyID(ctx, keyRef)
	if err != nil {
		return nil, err
	}

	dk, err := e.kms.GenerateDataKey(ctx, kmsdriver.GenerateDataKeyInput{KeyID: keyID, KeySpec: kmsdriver.DataKeyAES256})
	if err != nil {
		return nil, err
	}

	defer wipe(dk.Plaintext)

	aead, err := gcm(dk.Plaintext)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, nonceSize)
	if _, rerr := rand.Read(nonce); rerr != nil {
		return nil, errors.Newf(errors.Internal, "nonce: %v", rerr)
	}

	sealed := aead.Seal(nil, nonce, plaintext, nil)

	out := make([]byte, 0, headerSize+len(dk.CiphertextBlob)+len(nonce)+len(sealed))
	out = append(out, blobMagic)
	//nolint:gosec // a KMS ciphertext blob is a few hundred bytes, never near uint32 max
	out = binary.BigEndian.AppendUint32(out, uint32(len(dk.CiphertextBlob)))
	out = append(out, dk.CiphertextBlob...)
	out = append(out, nonce...)
	out = append(out, sealed...)

	return out, nil
}

// Decrypt opens an envelope blob produced by Encrypt. Unwrapping the data key
// goes back through KMS, so a disabled or deleted key surfaces the KMS error
// here, matching a real Secrets Manager / SSM read against a broken key.
func (e *Envelope) Decrypt(ctx context.Context, blob []byte) ([]byte, error) {
	if len(blob) < headerSize || blob[0] != blobMagic {
		return nil, errInvalidBlob()
	}

	wrappedLen := int(binary.BigEndian.Uint32(blob[1:headerSize]))

	rest := blob[headerSize:]
	if len(rest) < wrappedLen+nonceSize {
		return nil, errInvalidBlob()
	}

	wrapped := rest[:wrappedLen]
	rest = rest[wrappedLen:]
	nonce, sealed := rest[:nonceSize], rest[nonceSize:]

	dec, err := e.kms.Decrypt(ctx, kmsdriver.DecryptInput{CiphertextBlob: wrapped})
	if err != nil {
		return nil, err
	}

	defer wipe(dec.Plaintext)

	aead, err := gcm(dec.Plaintext)
	if err != nil {
		return nil, err
	}

	pt, err := aead.Open(nil, nonce, sealed, nil)
	if err != nil {
		return nil, errInvalidBlob()
	}

	return pt, nil
}

// ReservedAlias reports whether keyRef names an AWS-managed alias, either as
// alias/aws/<name> or as an alias ARN ending in :alias/aws/<name>. It returns
// the alias/aws/<name> form so both forms share one key. Encrypt always
// accepts such a reference, so callers need not check it with DescribeKey.
func ReservedAlias(keyRef string) (string, bool) {
	if strings.HasPrefix(keyRef, reservedAliasPrefix) {
		return keyRef, true
	}

	if strings.HasPrefix(keyRef, "arn:") {
		if i := strings.Index(keyRef, ":"+reservedAliasPrefix); i >= 0 {
			return keyRef[i+1:], true
		}
	}

	return "", false
}

// errInvalidBlob is the error for a malformed, truncated, or tampered blob.
func errInvalidBlob() error {
	return errors.New(errors.InvalidArgument, "invalid encrypted value")
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.Newf(errors.Internal, "aes cipher: %v", err)
	}

	return cipher.NewGCM(block)
}

// wipe zeroes plaintext key material after use.
func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
