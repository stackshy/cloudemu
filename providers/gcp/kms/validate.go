package kms

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/kms/driver"
)

const (
	defaultAlgorithm       = "GOOGLE_SYMMETRIC_ENCRYPTION"
	defaultProtectionLevel = "SOFTWARE"
	// defaultDestroyScheduledDuration is how long a destroyed version of a key
	// can still be restored: 30 days.
	defaultDestroyScheduledDuration = "2592000s"
	// maxPayloadBytes is the cap on the plaintext and on the additional data.
	maxPayloadBytes = 64 * 1024

	// Limits from https://cloud.google.com/kms/docs/reference/rest/v1/projects.locations.keyRings.cryptoKeys,
	// https://cloud.google.com/kms/docs/create-key and https://cloud.google.com/kms/docs/creating-managing-labels.
	minRotationPeriod = 24 * time.Hour
	maxRotationPeriod = 876000 * time.Hour
	// minDestroyDuration does not apply to import-only keys, whose minimum is 0.
	minDestroyDuration = 24 * time.Hour
	maxDestroyDuration = 120 * 24 * time.Hour
	maxLabels          = 64
)

var (
	idPattern         = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,63}$`)
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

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
func resolveKeyConfig(in *driver.GCPKeyConfig, now time.Time) (*driver.GCPKeyConfig, error) {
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

	if err := checkLabels(cfg.Labels); err != nil {
		return nil, err
	}

	if err := checkDurations(&cfg); err != nil {
		return nil, err
	}

	return &cfg, checkNextRotationTime(cfg.NextRotationTime, now)
}

func checkLabels(labels map[string]string) error {
	if len(labels) > maxLabels {
		return invalid("a CryptoKey can have at most %d labels, got %d", maxLabels, len(labels))
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyPattern.MatchString(k) {
			return invalid("invalid label key %q: it must be 1-63 lowercase letters, digits, underscores or dashes "+
				"and start with a letter", k)
		}

		if !labelValuePattern.MatchString(labels[k]) {
			return invalid("invalid value %q for label %q: it must be at most 63 lowercase letters, digits, "+
				"underscores or dashes", labels[k], k)
		}
	}

	return nil
}

func checkDurations(cfg *driver.GCPKeyConfig) error {
	if err := checkDestroyDuration(cfg.DestroyScheduledDuration, cfg.ImportOnly); err != nil {
		return err
	}

	return checkRotation(cfg.Purpose, cfg.RotationPeriod, cfg.NextRotationTime)
}

func checkDestroyDuration(d string, importOnly bool) error {
	if d == "" {
		return nil
	}

	low := minDestroyDuration
	if importOnly {
		low = 0
	}

	return checkDurationRange("destroyScheduledDuration", d, low, maxDestroyDuration)
}

// checkRotation checks a rotation schedule against the key's purpose, apart
// from the parts of nextRotationTime that depend on the current time.
func checkRotation(purpose, period, next string) error {
	if purpose != driver.GCPPurposeEncryptDecrypt {
		if period != "" {
			return invalid("rotationPeriod must be omitted for keys with purpose %s", purpose)
		}

		if next != "" {
			return invalid("nextRotationTime must be omitted for keys with purpose %s", purpose)
		}
	}

	if period == "" {
		return nil
	}

	return checkDurationRange("rotationPeriod", period, minRotationPeriod, maxRotationPeriod)
}

func checkDurationRange(field, value string, low, high time.Duration) error {
	d, ok := driver.ParseGCPDuration(value)
	if !ok || d < low || d > high {
		return invalid("invalid %s %q: it must be a duration in seconds between %.0fs and %.0fs",
			field, value, low.Seconds(), high.Seconds())
	}

	return nil
}

func checkNextRotationTime(next string, now time.Time) error {
	if next == "" {
		return nil
	}

	t, err := time.Parse(time.RFC3339Nano, next)
	if err != nil {
		return invalid("invalid nextRotationTime %q: it must be an RFC 3339 timestamp", next)
	}

	if !t.After(now) {
		return invalid("invalid nextRotationTime %q: it must be in the future", next)
	}

	return nil
}

func checkKeyPatch(p *driver.GCPKeyPatch, now time.Time) error {
	if a := p.Algorithm; a != nil && (given(driver.GCPAlgorithms, *a) == "" || !known(driver.GCPAlgorithms, *a)) {
		return cerrors.New(cerrors.InvalidArgument, "invalid versionTemplate.algorithm")
	}

	if l := p.ProtectionLevel; l != nil && !known(driver.GCPProtectionLevels, *l) {
		return cerrors.New(cerrors.InvalidArgument, "invalid versionTemplate.protectionLevel")
	}

	if p.Labels != nil {
		if err := checkLabels(*p.Labels); err != nil {
			return err
		}
	}

	return checkPatchRotation(p, now)
}

func checkPatchRotation(p *driver.GCPKeyPatch, now time.Time) error {
	if p.RotationPeriod != nil && *p.RotationPeriod != "" {
		if err := checkDurationRange("rotationPeriod", *p.RotationPeriod, minRotationPeriod, maxRotationPeriod); err != nil {
			return err
		}
	}

	if p.NextRotationTime != nil {
		return checkNextRotationTime(*p.NextRotationTime, now)
	}

	return nil
}

func checkPayload(field string, b []byte) error {
	if len(b) > maxPayloadBytes {
		return cerrors.Newf(cerrors.InvalidArgument, "%s exceeds the %d-byte limit", field, maxPayloadBytes)
	}

	return nil
}
