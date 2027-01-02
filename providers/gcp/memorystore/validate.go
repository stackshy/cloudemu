package memorystore

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/cache/driver"
)

// Limits of resource labels.
const (
	maxLabels      = 64
	maxLabelLength = 63
)

// reservedTagPrefix marks the tags cloudemu keeps settings in. They are not
// labels.
const reservedTagPrefix = "cloudemu:"

// instanceIDPattern is the form of an instance id: 1-40 lowercase letters,
// numbers and hyphens, a letter first and a letter or number last.
var instanceIDPattern = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)

// checkInstanceID checks the id in a name, which is a short id or a full name.
func checkInstanceID(name string) error {
	if id, _ := splitName(name); !instanceIDPattern.MatchString(id) {
		return errors.Newf(errors.InvalidArgument, "invalid instance id %q: it must be 1-40 lowercase letters, "+
			"numbers or hyphens, start with a letter and end with a letter or number", id)
	}

	return nil
}

// checkRequest checks the settings of a create beyond its sizing. spec is nil
// for an engine other than Redis.
func checkRequest(spec *driver.RedisSpec, tags map[string]string, tier string) error {
	if err := checkLabels(tags, nil); err != nil {
		return err
	}

	if err := placeZones(tags, tier); err != nil {
		return err
	}

	if spec == nil {
		return nil
	}

	if err := checkModes(spec); err != nil {
		return err
	}

	return checkKey(spec.CustomerManagedKey, tags[driver.RedisLocationTag])
}

// checkModes checks the connect mode and the transit encryption mode of a create
// and drops their unspecified values, which select the default.
func checkModes(spec *driver.RedisSpec) error {
	for _, m := range []struct {
		field, unspecified string
		value              *string
		allowed            []string
	}{
		{"connectMode", "CONNECT_MODE_UNSPECIFIED", &spec.ConnectMode, []string{defaultConnectMode, privateServiceAccess}},
		{
			"transitEncryptionMode", "TRANSIT_ENCRYPTION_MODE_UNSPECIFIED", &spec.TransitEncryptionMode,
			[]string{transitServerAuthentication, transitDisabled},
		},
	} {
		if *m.value == m.unspecified {
			*m.value = ""
		}

		if *m.value != "" && !slices.Contains(m.allowed, *m.value) {
			return errors.Newf(errors.InvalidArgument, "invalid %s %q: must be %s", m.field, *m.value, strings.Join(m.allowed, " or "))
		}
	}

	return nil
}

// checkKey checks the customer managed key of a create: a KMS key name in the
// region of the instance.
func checkKey(key, region string) error {
	if key == "" {
		return nil
	}

	parts := strings.Split(key, "/")
	if len(parts) != 8 || parts[0] != "projects" || parts[2] != "locations" || parts[4] != "keyRings" ||
		parts[6] != "cryptoKeys" || slices.Contains(parts, "") {
		return errors.Newf(errors.InvalidArgument,
			"invalid customerManagedKey %q: must be projects/*/locations/*/keyRings/*/cryptoKeys/*", key)
	}

	if region != "" && parts[3] != region {
		return errors.Newf(errors.InvalidArgument,
			"customerManagedKey %q must be in the region of the instance, %s", key, region)
	}

	return nil
}

// placeZones checks locationId and alternativeLocationId, which tags hold, and
// moves an unnamed primary zone away from a requested alternative.
func placeZones(tags map[string]string, tier string) error {
	region := tags[driver.RedisLocationTag]
	primary, alternative := tags[driver.RedisZoneTag], tags[driver.RedisAlternativeZoneTag]

	if err := checkZone("locationId", primary, region); err != nil {
		return err
	}

	if err := checkZone("alternativeLocationId", alternative, region); err != nil {
		return err
	}

	switch {
	case alternative == "":
		return nil
	case tier != tierStandardHA:
		return errors.Newf(errors.InvalidArgument, "alternativeLocationId applies to the %s tier only", tierStandardHA)
	case alternative == primary:
		return errors.New(errors.InvalidArgument, "alternativeLocationId must differ from locationId")
	case primary == "" && region != "" && alternative == region+"-a":
		tags[driver.RedisZoneTag] = region + "-b"
	}

	return nil
}

// checkZone checks that zone, when one is named, belongs to region.
func checkZone(field, zone, region string) error {
	if zone == "" || region == "" || zoneOf(zone, region) {
		return nil
	}

	return errors.Newf(errors.InvalidArgument, "%s %q is not a zone of region %s", field, zone, region)
}

// zoneOf reports whether zone is a zone of region, such as us-central1-a.
func zoneOf(zone, region string) bool {
	letter, ok := strings.CutPrefix(zone, region+"-")

	return ok && len(letter) == 1 && letter >= "a" && letter <= "z"
}

// checkLabels checks the labels in tags that old does not already hold.
func checkLabels(tags, old map[string]string) error {
	count, changed := 0, false

	for _, key := range slices.Sorted(maps.Keys(tags)) {
		if strings.HasPrefix(key, reservedTagPrefix) {
			continue
		}

		count++

		value := tags[key]
		if was, ok := old[key]; ok && was == value {
			continue
		}

		changed = true

		if !labelKey(key) {
			return errors.Newf(errors.InvalidArgument, "invalid label key %q: it must be 1-%d lowercase letters, "+
				"numbers, underscores or dashes and start with a letter", key, maxLabelLength)
		}

		if !labelText(value) {
			return errors.Newf(errors.InvalidArgument, "invalid value %q of label %q: it must be at most %d "+
				"lowercase letters, numbers, underscores or dashes", value, key, maxLabelLength)
		}
	}

	if changed && count > maxLabels {
		return errors.Newf(errors.InvalidArgument, "an instance can have at most %d labels", maxLabels)
	}

	return nil
}

func labelKey(key string) bool {
	first, _ := utf8.DecodeRuneInString(key)

	return labelLetter(first) && labelText(key)
}

// labelText reports whether s holds only what a label key or value can.
func labelText(s string) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxLabelLength && !strings.ContainsFunc(s, func(r rune) bool {
		return !labelLetter(r) && !unicode.IsNumber(r) && r != '_' && r != '-'
	})
}

// labelLetter takes lowercase letters and the letters of scripts without case.
func labelLetter(r rune) bool {
	return unicode.IsLower(r) || unicode.In(r, unicode.Lo, unicode.Lm)
}
