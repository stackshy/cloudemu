// Package kms provides an in-memory mock implementation of AWS KMS.
package kms

import (
	"crypto"
	"crypto/rsa"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

// Compile-time check that Mock implements driver.KMS.
var _ driver.KMS = (*Mock)(nil)

const (
	defaultPendingWindowDays = 30
	minPendingWindowDays     = 7
	maxPendingWindowDays     = 30
	hoursPerDay              = 24
)

// keyData is the full server-side state of a key: its public metadata plus the
// secret material and settings never exposed in KeyMetadata. A stored key is
// never edited in place: writers go through mutateKey, which edits a clone.
type keyData struct {
	meta driver.KeyMetadata
	tags map[string]string

	// materials holds the raw symmetric/HMAC key bytes, one entry per rotation
	// version (index == version). Encrypt always uses the newest version and
	// embeds it in the ciphertext blob; Decrypt selects the exact version the
	// blob names, so ciphertext created before a rotation still decrypts.
	// Asymmetric keys keep their parsed private key in privKey instead.
	materials [][]byte
	// privKey is replaced whole, never edited.
	privKey crypto.PrivateKey //clonegen:share

	// policies maps a policy name (only "default") to its policy document.
	policies map[string]string

	// Rotation state.
	rotationEnabled    bool
	rotationPeriodDays int32
	rotations          []driver.RotationEvent
	onDemandCount      int

	// Import state (EXTERNAL-origin keys): the wrapping key pair and token
	// minted by GetParametersForImport, used to unwrap ImportKeyMaterial until
	// importExpiresAt.
	importWrappingKey *rsa.PrivateKey //clonegen:share
	importToken       []byte
	importExpiresAt   time.Time
}

// currentMaterial returns the newest symmetric/HMAC key version, or nil when
// the key has no material (e.g. an unimported EXTERNAL key).
func (kd *keyData) currentMaterial() []byte {
	if len(kd.materials) == 0 {
		return nil
	}

	return kd.materials[len(kd.materials)-1]
}

// aliasData is the stored form of an alias.
type aliasData struct {
	name        string
	arn         string
	targetKeyID string
	created     time.Time
	updated     time.Time
}

// Mock is an in-memory implementation of AWS KMS.
type Mock struct {
	keys            *memstore.Store[*keyData]
	aliases         *memstore.Store[*aliasData]
	grants          *memstore.Store[*driver.Grant]
	customKeyStores *memstore.Store[*driver.CustomKeyStore]
	opts            *config.Options

	// cksMu serializes custom key store mutations (name/cluster/proxy
	// uniqueness, connection-state transitions) and the placement of new keys
	// into a store, so a check-then-act can't race.
	cksMu sync.Mutex

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new KMS mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:  writes,
		keys:    memstore.New[*keyData](counted),
		aliases: memstore.New[*aliasData](counted),
		grants:  memstore.New[*driver.Grant](counted),
		opts:    opts,

		customKeyStores: memstore.New[*driver.CustomKeyStore](counted),
	}
}

// newKeyID returns a UUID-shaped key identifier. It is derived from the shared
// id counter, so it is unique and deterministic under a fake clock/reset.
// Multi-Region keys use real KMS's "mrk-" convention: the same UUID with its
// dashes removed and an "mrk-" prefix, so callers that branch on the prefix
// (a common real-world pattern for detecting multi-Region keys) see it.
func newKeyID(multiRegion bool) string {
	n := idgen.GenerateID("")
	id := fmt.Sprintf("%s-0000-4000-8000-%012s", n, n)

	if multiRegion {
		return "mrk-" + strings.ReplaceAll(id, "-", "")
	}

	return id
}

func (m *Mock) keyARN(keyID string) string {
	return idgen.AWSARN("kms", m.opts.Region, m.opts.AccountID, "key/"+keyID)
}

func (m *Mock) aliasARN(name string) string {
	return idgen.AWSARN("kms", m.opts.Region, m.opts.AccountID, name)
}

// arnRegion returns the region field of a KMS ARN
// (arn:aws:kms:<region>:<account>:key/<id>), or fallback when the ARN is
// malformed. A key's stored ARN is the source of truth for its region.
func arnRegion(arn, fallback string) string {
	const regionField, minFields = 3, 6

	parts := strings.Split(arn, ":")
	if len(parts) < minFields || parts[regionField] == "" {
		return fallback
	}

	return parts[regionField]
}

func (m *Mock) now() time.Time {
	return m.opts.Clock.Now().UTC()
}

// resolveKeyID turns any accepted key reference (key ID, key ARN, alias name
// ("alias/foo"), or alias ARN) into the underlying key ID.
func (m *Mock) resolveKeyID(ref string) (string, error) {
	switch {
	case strings.HasPrefix(ref, "arn:"):
		// arn:aws:kms:region:acct:key/<id> or .../alias/<name>
		idx := strings.Index(ref, ":key/")
		if idx >= 0 {
			return ref[idx+len(":key/"):], nil
		}

		aidx := strings.Index(ref, ":alias/")
		if aidx >= 0 {
			return m.aliasTarget("alias/" + ref[aidx+len(":alias/"):])
		}

		return "", errors.Newf(errors.InvalidArgument, "unrecognized key ARN %q", ref)
	case strings.HasPrefix(ref, "alias/"):
		return m.aliasTarget(ref)
	default:
		return ref, nil
	}
}

func (m *Mock) aliasTarget(name string) (string, error) {
	a, ok := m.aliases.Get(name)
	if !ok {
		return "", errors.Newf(errors.NotFound, "alias %q not found", name)
	}

	return a.targetKeyID, nil
}

// getKey resolves a reference and returns the live key, erroring if it is
// missing.
func (m *Mock) getKey(ref string) (*keyData, error) {
	id, err := m.resolveKeyID(ref)
	if err != nil {
		return nil, err
	}

	kd, ok := m.keys.Get(id)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "key %q not found", ref)
	}

	return kd, nil
}
