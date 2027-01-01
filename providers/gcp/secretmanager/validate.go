package secretmanager

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// Limits from https://cloud.google.com/secret-manager/docs/reference/rest/v1/projects.secrets
// and .../SecretPayload.
const (
	maxSecretIDLen       = 255
	maxPayloadBytes      = 64 * 1024
	maxLabels            = 64
	maxLabelBytes        = 128
	maxAnnotationBytes   = 16 * 1024
	maxTopics            = 10
	maxAliases           = 50
	minRotationPeriod    = 3600 * time.Second
	maxRotationPeriod    = 3153600000 * time.Second
	minRotationLead      = 300 * time.Second
	minVersionDestroyTTL = 24 * time.Hour
	maxVersionDestroyTTL = 1000 * 24 * time.Hour
)

// latestAlias is the reserved alias of the most recently created version.
// newAlias is reserved too. Neither may be assigned, in any letter case:
// https://cloud.google.com/secret-manager/docs/assign-alias-to-secret-version
const (
	latestAlias = "latest"
	newAlias    = "new"
)

const (
	labelKeyExpr   = `^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`
	labelValueExpr = `^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`
	annotationExpr = `^[a-zA-Z0-9]([a-zA-Z0-9_.-]{0,61}[a-zA-Z0-9])?$`
	aliasExpr      = `^[a-zA-Z][a-zA-Z0-9_-]{0,62}$`
	topicExpr      = `^projects/[^/]+/topics/[^/]+$`
	durationExpr   = `^[0-9]+(\.[0-9]{1,9})?s$`
	kmsKeyExpr     = `^projects/[^/]+/locations/([^/]+)/keyRings/[^/]+/cryptoKeys/[^/]+$`
)

func matches(expr, s string) bool {
	return regexp.MustCompile(expr).MatchString(s)
}

func invalid(format string, args ...any) error {
	return errors.Newf(errors.InvalidArgument, format, args...)
}

// validSecretID reports whether id is a legal Secret Manager secret id:
// 1-255 characters from [A-Za-z0-9_-].
func validSecretID(id string) bool {
	return len(id) <= maxSecretIDLen && matches(`^[a-zA-Z0-9_-]+$`, id)
}

func checkPayload(value []byte) error {
	if len(value) == 0 {
		return invalid("payload data is required")
	}

	if len(value) > maxPayloadBytes {
		return invalid("payload data must be no larger than %d bytes, got %d", maxPayloadBytes, len(value))
	}

	return nil
}

// parseProtoDuration parses a google.protobuf.Duration in its JSON form ("3600s").
func parseProtoDuration(s string) (time.Duration, error) {
	if !matches(durationExpr, s) {
		return 0, invalid("invalid duration %q: use seconds with an \"s\" suffix", s)
	}

	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, invalid("invalid duration %q", s)
	}

	return d, nil
}

// resolveExpiry derives the expireTime from a ttl relative to now, or checks an
// explicit expireTime. The two are a oneof.
func resolveExpiry(now time.Time, ttl, expireTime string) (string, error) {
	switch {
	case ttl != "" && expireTime != "":
		return "", invalid("only one of ttl and expireTime may be set")
	case ttl != "":
		d, err := parseProtoDuration(ttl)
		if err != nil {
			return "", err
		}

		if d <= 0 {
			return "", invalid("ttl must be positive")
		}

		return now.Add(d).Format(time.RFC3339Nano), nil
	case expireTime != "":
		t, err := time.Parse(time.RFC3339Nano, expireTime)
		if err != nil || !t.After(now) {
			return "", invalid("expireTime %q must be an RFC 3339 time in the future", expireTime)
		}
	}

	return expireTime, nil
}

// validateMetadata checks the fields common to create and patch. A restored
// secret may have legacy aliases, so check them only when supplied.
func validateMetadata(info *driver.SecretInfo, setAliases bool) error {
	checks := []func(*driver.SecretInfo) error{
		checkLabels, checkAnnotations, checkTopics, checkReplication, checkDestroyTTL,
	}

	if setAliases {
		checks = append(checks, checkAliases)
	}

	for _, check := range checks {
		if err := check(info); err != nil {
			return err
		}
	}

	return nil
}

func checkLabels(info *driver.SecretInfo) error {
	if len(info.Tags) > maxLabels {
		return invalid("a secret can have at most %d labels", maxLabels)
	}

	for k, v := range info.Tags {
		if !matches(labelKeyExpr, k) || len(k) > maxLabelBytes {
			return invalid("invalid label key %q", k)
		}

		if !matches(labelValueExpr, v) || len(v) > maxLabelBytes || !utf8.ValidString(v) {
			return invalid("invalid label value %q for key %q", v, k)
		}
	}

	return nil
}

func checkAnnotations(info *driver.SecretInfo) error {
	size := 0

	for k, v := range info.Annotations {
		if !matches(annotationExpr, k) {
			return invalid("invalid annotation key %q", k)
		}

		size += len(k) + len(v)
	}

	if size >= maxAnnotationBytes {
		return invalid("annotations must be less than %d bytes in total", maxAnnotationBytes)
	}

	return nil
}

func checkTopics(info *driver.SecretInfo) error {
	if len(info.Topics) > maxTopics {
		return invalid("a secret can have at most %d topics", maxTopics)
	}

	for _, t := range info.Topics {
		if !matches(topicExpr, t) {
			return invalid("invalid topic %q: want projects/*/topics/*", t)
		}
	}

	return nil
}

func checkAliases(info *driver.SecretInfo) error {
	if len(info.VersionAliases) > maxAliases {
		return invalid("a secret can have at most %d version aliases", maxAliases)
	}

	for alias, version := range info.VersionAliases {
		if !matches(aliasExpr, alias) {
			return invalid("invalid version alias %q", alias)
		}

		if strings.EqualFold(alias, latestAlias) || strings.EqualFold(alias, newAlias) {
			return invalid("invalid version alias %q: %q and %q are reserved", alias, latestAlias, newAlias)
		}

		// Versions are looked up by the plain decimal form, so "01" and "+1" name none.
		if n, err := strconv.ParseInt(version, 10, 64); err != nil || n < 1 || strconv.FormatInt(n, 10) != version {
			return invalid("version alias %q must point to a version number, got %q", alias, version)
		}
	}

	return nil
}

func checkDestroyTTL(info *driver.SecretInfo) error {
	if info.VersionDestroyTTL == "" {
		return nil
	}

	d, err := parseProtoDuration(info.VersionDestroyTTL)
	if err != nil {
		return err
	}

	if d < minVersionDestroyTTL || d > maxVersionDestroyTTL {
		return invalid("versionDestroyTtl must be between 1 and 1000 days")
	}

	return nil
}

// checkReplicationKind checks that a policy is one of automatic and user managed,
// the latter with a replica. No policy at all is automatic.
// https://cloud.google.com/secret-manager/docs/reference/rest/v1/projects.secrets#Replication
func checkReplicationKind(r *driver.GCPReplication) error {
	switch {
	case r == nil || r.Automatic || len(r.UserManaged) > 0:
		return nil
	case r.UserManaged == nil:
		return gcperr.Invalid("replication must specify automatic or userManaged")
	default:
		return gcperr.Invalid("userManaged replication requires at least one replica")
	}
}

// checkReplication validates the replica list and CMEK keys. An automatic
// policy takes a global key, a replica takes a key in its own location.
func checkReplication(info *driver.SecretInfo) error {
	rep := info.Replication
	if rep == nil {
		return nil
	}

	if err := checkKeyLocation(rep.AutomaticKMSKeyName, "global"); err != nil {
		return err
	}

	seen := make([]string, 0, len(rep.UserManaged))

	for _, r := range rep.UserManaged {
		if strings.TrimSpace(r.Location) == "" || slices.Contains(seen, r.Location) {
			return invalid("userManaged replicas need distinct, non-empty locations")
		}

		seen = append(seen, r.Location)

		if err := checkKeyLocation(r.KMSKeyName, r.Location); err != nil {
			return err
		}
	}

	return nil
}

// checkSecretKey validates the CMEK key set on the secret itself. Only regional
// secrets take one, and it must be in the secret's location:
// https://cloud.google.com/secret-manager/docs/reference/rest/v1/projects.secrets
func checkSecretKey(scope, key string) error {
	if key == "" {
		return nil
	}

	_, location := splitScope(scope)
	if location == "" {
		return invalid("customerManagedEncryption applies only to regional secrets: " +
			"set the key of a global secret in its replication policy")
	}

	return checkKeyLocation(key, location)
}

func checkKeyLocation(key, location string) error {
	if key == "" {
		return nil
	}

	m := regexp.MustCompile(kmsKeyExpr).FindStringSubmatch(key)
	if len(m) < 2 || m[1] != location {
		return invalid("kmsKeyName %q must be a crypto key in location %q", key, location)
	}

	return nil
}

// validateRotation checks a rotation policy being set at time now.
func validateRotation(now time.Time, rot *driver.GCPRotation, topics []string) error {
	if rot == nil {
		return nil
	}

	if err := validateRotationPeriod(rot, topics); err != nil {
		return err
	}

	return checkNextRotation(now, rot.NextRotationTime)
}

// validateRotationPeriod checks the parts of a policy that do not depend on time.
func validateRotationPeriod(rot *driver.GCPRotation, topics []string) error {
	if len(topics) == 0 {
		return invalid("topics must be set to configure rotation")
	}

	if rot.RotationPeriod == "" {
		return nil
	}

	d, err := parseProtoDuration(rot.RotationPeriod)
	if err != nil {
		return err
	}

	if d < minRotationPeriod || d > maxRotationPeriod {
		return invalid("rotationPeriod must be between 3600s and 3153600000s")
	}

	if rot.NextRotationTime == "" {
		return invalid("nextRotationTime must be set when rotationPeriod is set")
	}

	return nil
}

func checkNextRotation(now time.Time, next string) error {
	if next == "" {
		return nil
	}

	t, err := time.Parse(time.RFC3339Nano, next)
	if err != nil || t.Before(now.Add(minRotationLead)) || t.After(now.Add(maxRotationPeriod)) {
		return invalid("nextRotationTime must be an RFC 3339 time at least 300s and at most 100 years from now")
	}

	return nil
}

// patchableFields are the secret fields secrets.patch may change, as a JSON or a
// proto name. Only the listed message subfields are patchable. Map entries
// and list elements cannot be addressed by an update mask.
func patchableFields() []string {
	return []string{
		"labels", "annotations", "topics", "rotation", "ttl", "expireTime", "expire_time", "versionAliases",
		"version_aliases", "versionDestroyTtl", "version_destroy_ttl", "customerManagedEncryption", "customer_managed_encryption",
		"customerManagedEncryption.kmsKeyName", "customer_managed_encryption.kms_key_name",
		"rotation.rotationPeriod", "rotation.rotation_period", "rotation.nextRotationTime", "rotation.next_rotation_time",
	}
}

// CheckSecretMask implements driver.GCPSecrets.
func (*Mock) CheckSecretMask(_ context.Context, mask string) error {
	const reason = "invalidArgument"

	if strings.TrimSpace(mask) == "" {
		return errors.NewReason(errors.InvalidArgument, reason, "update mask is required")
	}

	for _, f := range strings.Split(mask, ",") {
		f = strings.TrimSpace(f)
		if !slices.Contains(patchableFields(), f) {
			return errors.NewReason(errors.InvalidArgument, reason, "invalid update mask: field \""+f+"\" cannot be updated")
		}
	}

	return nil
}
