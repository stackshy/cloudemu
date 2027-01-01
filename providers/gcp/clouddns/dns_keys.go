package clouddns

import (
	"context"
	"crypto/sha1" //nolint:gosec // DS digest type sha1 is part of the DNSSEC protocol, not used for security here
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

const (
	dnssecOn       = "on"
	dnssecTransfer = "transfer"

	keyTypeKSK = "keySigning"
	keyTypeZSK = "zoneSigning"

	defaultAlgorithm = "rsasha256"
	defaultKSKLength = 2048
	defaultZSKLength = 1024

	digestSHA1   = "sha1"
	digestSHA256 = "sha256"
	digestSHA384 = "sha384"

	keyTagFlagsKSK = 257
	keyTagFlagsZSK = 256
	bitsPerByte    = 8
)

// keySpecFor picks the zone's configured key spec of the given type, or the
// Cloud DNS default (rsasha256, 2048-bit KSK / 1024-bit ZSK).
func keySpecFor(cfg *driver.DNSSECConfig, keyType string) driver.DNSKeySpec {
	def := driver.DNSKeySpec{Algorithm: defaultAlgorithm, KeyLength: defaultZSKLength, KeyType: keyType}
	if keyType == keyTypeKSK {
		def.KeyLength = defaultKSKLength
	}

	for _, s := range cfg.DefaultKeySpecs {
		if s.KeyType != keyType {
			continue
		}

		if s.Algorithm != "" {
			def.Algorithm = s.Algorithm
		}

		if s.KeyLength > 0 {
			def.KeyLength = s.KeyLength
		}
	}

	return def
}

// syntheticPublicKey derives a stable base64 key blob of the right length.
func syntheticPublicKey(seed string, bits int) string {
	buf := make([]byte, 0, bits/bitsPerByte)
	sum := sha256.Sum256([]byte(seed))

	for len(buf) < bits/bitsPerByte {
		buf = append(buf, sum[:]...)
		sum = sha256.Sum256(sum[:])
	}

	return base64.StdEncoding.EncodeToString(buf[:bits/bitsPerByte])
}

// keyTagFor derives the RFC 4034 style 16-bit tag from the key material.
func keyTagFor(flags int, pub string) int {
	raw, _ := base64.StdEncoding.DecodeString(pub)
	acc := uint32(flags) //nolint:gosec // flags is a small positive constant

	for i, b := range raw {
		if i&1 == 0 {
			acc += uint32(b) << bitsPerByte
		} else {
			acc += uint32(b)
		}
	}

	acc += (acc >> 16) & 0xFFFF

	return int(acc & 0xFFFF) //nolint:mnd // 16-bit tag
}

func newDigest(t string) hash.Hash {
	switch t {
	case digestSHA1:
		return sha1.New() //nolint:gosec // DS digest type sha1 is protocol-defined
	case digestSHA384:
		return sha512.New384()
	case digestSHA256:
		return sha256.New()
	default:
		return nil
	}
}

func kskDigests(tag int, pub string, types []string) []driver.DNSKeyDigest {
	if len(types) == 0 {
		types = []string{digestSHA256}
	}

	out := make([]driver.DNSKeyDigest, 0, len(types))

	for _, t := range types {
		h := newDigest(t)
		if h == nil {
			continue
		}

		var tagBytes [2]byte

		binary.BigEndian.PutUint16(tagBytes[:], uint16(tag)) //nolint:gosec // tag is masked to 16 bits
		h.Write(tagBytes[:])
		h.Write([]byte(pub))
		out = append(out, driver.DNSKeyDigest{Type: t, Digest: strings.ToUpper(hex.EncodeToString(h.Sum(nil)))})
	}

	return out
}

// ListDNSKeys returns the zone's KSK and ZSK when DNSSEC is on or transfer, and
// nothing for an unsigned zone.
func (m *Mock) ListDNSKeys(_ context.Context, zoneID string, digestTypes []string) ([]driver.DNSKey, error) {
	zone, ok := m.zones.Get(zoneID)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "managed zone %q not found", zoneID)
	}

	cfg := zone.DNSSECConfig
	if cfg == nil || (cfg.State != dnssecOn && cfg.State != dnssecTransfer) {
		return []driver.DNSKey{}, nil
	}

	ksk, zsk := keySpecFor(cfg, keyTypeKSK), keySpecFor(cfg, keyTypeZSK)
	kskPub := syntheticPublicKey(zoneID+"/ksk", ksk.KeyLength)
	zskPub := syntheticPublicKey(zoneID+"/zsk", zsk.KeyLength)
	kskTag := keyTagFor(keyTagFlagsKSK, kskPub)

	return []driver.DNSKey{
		{
			ID: "0", Type: keyTypeKSK, Algorithm: ksk.Algorithm, KeyLength: ksk.KeyLength, KeyTag: kskTag,
			IsActive: true, PublicKey: kskPub, Digests: kskDigests(kskTag, kskPub, digestTypes),
		},
		{
			ID: "1", Type: keyTypeZSK, Algorithm: zsk.Algorithm, KeyLength: zsk.KeyLength,
			KeyTag: keyTagFor(keyTagFlagsZSK, zskPub), IsActive: true, PublicKey: zskPub,
		},
	}, nil
}

// GetDNSKey returns one of the DNSSEC keys of a zone.
func (m *Mock) GetDNSKey(ctx context.Context, zoneID, id string, digestTypes []string) (*driver.DNSKey, error) {
	keys, err := m.ListDNSKeys(ctx, zoneID, digestTypes)
	if err != nil {
		return nil, err
	}

	for i := range keys {
		if keys[i].ID == id {
			return &keys[i], nil
		}
	}

	return nil, cerrors.New(cerrors.NotFound, "The 'parameters.dnsKeyId' resource named '"+id+"' does not exist.")
}
