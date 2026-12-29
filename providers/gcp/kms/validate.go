package kms

import (
	"cmp"
	"regexp"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const (
	defaultAlgorithm       = "GOOGLE_SYMMETRIC_ENCRYPTION"
	defaultProtectionLevel = "SOFTWARE"
	// defaultDestroyScheduledDuration is how long a destroyed version of a key
	// can still be restored.
	defaultDestroyScheduledDuration = "86400s"
	// maxPayloadBytes is the cap on the plaintext and on the additional data.
	maxPayloadBytes = 64 * 1024
)

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,63}$`)

func checkID(field, id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, field+" is required")
	}

	if !idPattern.MatchString(id) {
		return cerrors.New(cerrors.InvalidArgument, field+" must be 1-63 characters of [a-zA-Z0-9_-]")
	}

	return nil
}

// known reports whether names has value. The zero entry of an enum means
// unspecified.
func known(names map[int32]string, value string) bool {
	for _, name := range names {
		if name == value {
			return true
		}
	}

	return false
}

// given is value, or empty when it is the unspecified entry of names.
func given(names map[int32]string, value string) string {
	if value == names[0] {
		return ""
	}

	return value
}

// resolveKeyConfig checks the config of a new key and fills its defaults in a
// copy.
// https://cloud.google.com/kms/docs/reference/rest/v1/projects.locations.keyRings.cryptoKeys
func resolveKeyConfig(in *driver.GCPKeyConfig) (*driver.GCPKeyConfig, error) {
	if err := checkID("cryptoKeyId", in.ID); err != nil {
		return nil, err
	}

	cfg := *in

	if given(driver.GCPPurposes, cfg.Purpose) == "" || !known(driver.GCPPurposes, cfg.Purpose) {
		return nil, cerrors.New(cerrors.InvalidArgument, "purpose is required and must be a valid CryptoKeyPurpose")
	}

	cfg.ProtectionLevel = cmp.Or(given(driver.GCPProtectionLevels, cfg.ProtectionLevel), defaultProtectionLevel)
	if !known(driver.GCPProtectionLevels, cfg.ProtectionLevel) {
		return nil, cerrors.New(cerrors.InvalidArgument, "invalid versionTemplate.protectionLevel")
	}

	cfg.Algorithm = given(driver.GCPAlgorithms, cfg.Algorithm)
	if cfg.Algorithm == "" && cfg.Purpose == driver.GCPPurposeEncryptDecrypt {
		cfg.Algorithm = defaultAlgorithm
	}

	if !known(driver.GCPAlgorithms, cfg.Algorithm) {
		return nil, cerrors.New(cerrors.InvalidArgument, "versionTemplate.algorithm is required and must be a valid algorithm")
	}

	cfg.DestroyScheduledDuration = cmp.Or(cfg.DestroyScheduledDuration, defaultDestroyScheduledDuration)

	return &cfg, checkDurations(&cfg)
}

func checkDurations(cfg *driver.GCPKeyConfig) error {
	if _, ok := driver.ParseGCPDuration(cfg.DestroyScheduledDuration); !ok {
		return cerrors.New(cerrors.InvalidArgument, "invalid destroyScheduledDuration")
	}

	if _, ok := driver.ParseGCPDuration(cfg.RotationPeriod); cfg.RotationPeriod != "" && !ok {
		return cerrors.New(cerrors.InvalidArgument, "invalid rotationPeriod")
	}

	return nil
}

func checkKeyPatch(p *driver.GCPKeyPatch) error {
	if a := p.Algorithm; a != nil && (given(driver.GCPAlgorithms, *a) == "" || !known(driver.GCPAlgorithms, *a)) {
		return cerrors.New(cerrors.InvalidArgument, "invalid versionTemplate.algorithm")
	}

	if l := p.ProtectionLevel; l != nil && !known(driver.GCPProtectionLevels, *l) {
		return cerrors.New(cerrors.InvalidArgument, "invalid versionTemplate.protectionLevel")
	}

	return nil
}

func checkPayload(field string, b []byte) error {
	if len(b) > maxPayloadBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "%s exceeds the %d-byte limit", field, maxPayloadBytes)
	}

	return nil
}
