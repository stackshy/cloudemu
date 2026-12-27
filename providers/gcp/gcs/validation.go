package gcs

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/gcp/resourceiam"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// maxBucketLabels is the most labels one bucket accepts.
const maxBucketLabels = 64

// The label rules of https://cloud.google.com/storage/docs/tags-and-labels:
// at most 63 lowercase or international letters, digits, underscores and
// dashes; a key is not empty and starts with a letter.
var (
	labelKeyPattern   = regexp.MustCompile(`^[\p{Ll}\p{Lo}][\p{Ll}\p{Lo}\p{N}_-]{0,62}$`)
	labelValuePattern = regexp.MustCompile(`^[\p{Ll}\p{Lo}\p{N}_-]{0,63}$`)
)

// validateLabels checks a bucket's complete label set.
func validateLabels(labels map[string]string) error {
	if len(labels) > maxBucketLabels {
		return cerrors.Newf(cerrors.InvalidArgument,
			"A bucket can have at most %d labels, got %d.", maxBucketLabels, len(labels))
	}

	for _, k := range slices.Sorted(maps.Keys(labels)) {
		if !labelKeyPattern.MatchString(k) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid label key %q: a key must start with a lowercase letter "+
				"and contain at most 63 lowercase letters, digits, underscores or dashes.", k)
		}

		if v := labels[k]; !labelValuePattern.MatchString(v) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid value %q for label %q: a value can contain "+
				"at most 63 lowercase letters, digits, underscores or dashes.", v, k)
		}
	}

	return nil
}

// validateStorageClass checks the storage class a write asks for; empty selects
// the bucket's default. The names are those of
// https://cloud.google.com/storage/docs/storage-classes, legacy ones included,
// in any case: Google's own examples send "nearline".
func validateStorageClass(class string) error {
	switch strings.ToUpper(class) {
	case "", gcsDefaultStorageClass, "NEARLINE", "COLDLINE", "ARCHIVE", "RAPID",
		"MULTI_REGIONAL", "REGIONAL", "DURABLE_REDUCED_AVAILABILITY":
		return nil
	default:
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid storage class: '%s'", class)
	}
}

// ValidateStorageClassGCS checks the default storage class of a bucket request
// before any of the request is applied.
func (*Mock) ValidateStorageClassGCS(class string) error {
	return validateStorageClass(class)
}

// zoneSuffixPattern is what follows the region in a zone code: "-A", or "-AI1A"
// for an AI zone.
var zoneSuffixPattern = regexp.MustCompile(`-(?:AI\d+)?[A-Z]$`)

// validateLocation checks a bucket's upper case location code; empty selects
// the default. The codes are those of
// https://cloud.google.com/storage/docs/locations.
func validateLocation(code string) error {
	if code == "" || isMultiRegionCode(code) || isRegionCode(zoneSuffixPattern.ReplaceAllString(code, "")) {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "The specified location constraint is not valid: '%s'", code)
}

// isMultiRegionCode reports whether code names a multi-region, a predefined
// dual-region or the area of a configurable dual-region.
func isMultiRegionCode(code string) bool {
	switch code {
	case "ASIA", "EU", "US",
		"ASIA1", "EUR4", "EUR5", "EUR7", "EUR8", "NAM4",
		"AU", "CA", "DE", "IN", "IT":
		return true
	default:
		return false
	}
}

func isRegionCode(code string) bool {
	switch code {
	case "AFRICA-SOUTH1",
		"ASIA-EAST1", "ASIA-EAST2", "ASIA-NORTHEAST1", "ASIA-NORTHEAST2", "ASIA-NORTHEAST3",
		"ASIA-SOUTH1", "ASIA-SOUTH2", "ASIA-SOUTHEAST1", "ASIA-SOUTHEAST2", "ASIA-SOUTHEAST3",
		"AUSTRALIA-SOUTHEAST1", "AUSTRALIA-SOUTHEAST2",
		"EUROPE-CENTRAL2", "EUROPE-NORTH1", "EUROPE-NORTH2", "EUROPE-SOUTHWEST1",
		"EUROPE-WEST1", "EUROPE-WEST2", "EUROPE-WEST3", "EUROPE-WEST4", "EUROPE-WEST6",
		"EUROPE-WEST8", "EUROPE-WEST9", "EUROPE-WEST10", "EUROPE-WEST12",
		"ME-CENTRAL1", "ME-CENTRAL2", "ME-WEST1",
		"NORTHAMERICA-NORTHEAST1", "NORTHAMERICA-NORTHEAST2", "NORTHAMERICA-SOUTH1",
		"SOUTHAMERICA-EAST1", "SOUTHAMERICA-WEST1",
		"US-CENTRAL1", "US-EAST1", "US-EAST4", "US-EAST5", "US-SOUTH1",
		"US-WEST1", "US-WEST2", "US-WEST3", "US-WEST4":
		return true
	default:
		return false
	}
}

// iamRolePattern matches a predefined or basic role and a custom role of a
// project or organization, the role names of
// https://cloud.google.com/iam/docs/roles-overview.
var iamRolePattern = regexp.MustCompile(`^(?:(?:projects|organizations)/[^/\s]+/)?roles/[A-Za-z0-9_.]+$`)

// validateIAMBindings checks the role and members of every binding in a bucket
// IAM policy document.
func validateIAMBindings(policyJSON []byte) error {
	var policy struct {
		Bindings []struct {
			Role    string   `json:"role"`
			Members []string `json:"members"`
		} `json:"bindings"`
	}

	if err := json.Unmarshal(policyJSON, &policy); err != nil {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid IAM policy document: %v", err)
	}

	for _, b := range policy.Bindings {
		if !iamRolePattern.MatchString(b.Role) {
			return cerrors.Newf(cerrors.InvalidArgument, "Invalid role '%s': a role has the form roles/ROLE, "+
				"projects/PROJECT_ID/roles/ROLE or organizations/ORG_ID/roles/ROLE.", b.Role)
		}

		if err := resourceiam.CheckMembers(b.Members); err != nil {
			return err
		}
	}

	return nil
}

const (
	// defaultPolicyVersion is the IAM policy version of a request that names none.
	defaultPolicyVersion = 1
	// conditionalPolicyVersion is the first IAM policy version with conditions.
	conditionalPolicyVersion = 3
)

// validateIAMPolicy checks a new bucket IAM policy document, its version first,
// and returns the version it is stored with.
func validateIAMPolicy(policyJSON []byte) (int, error) {
	var policy struct {
		Version int `json:"version"`
	}

	if err := json.Unmarshal(policyJSON, &policy); err != nil {
		return 0, cerrors.Newf(cerrors.InvalidArgument, "invalid IAM policy document: %v", err)
	}

	version := policy.Version
	if version == 0 {
		version = defaultPolicyVersion
	}

	if version < conditionalPolicyVersion && hasIAMConditions(policyJSON) {
		return 0, cerrors.Newf(cerrors.InvalidArgument,
			"The policy version is %d, but bindings with a condition need version %d or greater.",
			version, conditionalPolicyVersion)
	}

	return version, validateIAMBindings(policyJSON)
}

// hasIAMConditions reports whether any binding of a policy document has a
// condition.
func hasIAMConditions(raw []byte) bool {
	var policy struct {
		Bindings []struct {
			Condition *json.RawMessage `json:"condition"`
		} `json:"bindings"`
	}

	if json.Unmarshal(raw, &policy) != nil {
		return false
	}

	for _, b := range policy.Bindings {
		if b.Condition != nil {
			return true
		}
	}

	return false
}

const (
	// maxObjectNameBytes is the longest object name, in UTF-8 bytes.
	maxObjectNameBytes = 1024
	// acmeChallengePrefix is the one name prefix GCS reserves.
	acmeChallengePrefix = ".well-known/acme-challenge/"
)

// validateObjectName applies the naming rules of
// https://cloud.google.com/storage/docs/objects#naming to a new object's name.
func validateObjectName(name string) error {
	var reason string

	switch {
	case name == "" || len(name) > maxObjectNameBytes:
		reason = "a name must be 1 to 1024 bytes long"
	case !utf8.ValidString(name):
		reason = "a name must be valid UTF-8"
	case name == "." || name == "..":
		reason = "a name cannot be '.' or '..'"
	case strings.ContainsAny(name, "\r\n"):
		reason = "a name cannot contain carriage return or line feed characters"
	case strings.HasPrefix(name, acmeChallengePrefix):
		reason = "a name cannot start with '" + acmeChallengePrefix + "'"
	default:
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "Invalid object name: %q: %s.", name, reason)
}

// validateNewObject checks the name and storage class of an object write; nil
// attrs name no storage class.
func validateNewObject(key string, attrs *driver.GCSObjectAttrs) error {
	if err := validateObjectName(key); err != nil {
		return err
	}

	if attrs == nil {
		return nil
	}

	return validateStorageClass(attrs.StorageClass)
}

// verifyChecksums rejects an upload whose declared MD5 or CRC32C does not match
// the received bytes.
func verifyChecksums(data []byte, wantMD5, wantCRC32C string) error {
	if wantMD5 == "" && wantCRC32C == "" {
		return nil
	}

	gotMD5, gotCRC := checksums(data)

	if wantMD5 != "" && wantMD5 != gotMD5 {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Provided MD5 hash %q doesn't match calculated MD5 hash %q.", wantMD5, gotMD5)
	}

	if wantCRC32C != "" && wantCRC32C != gotCRC {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Provided CRC32C %q doesn't match calculated CRC32C %q.", wantCRC32C, gotCRC)
	}

	return nil
}

// CheckUploadChunkGCS checks a resumable upload chunk against its Content-Range
// and the bytes the upload already holds.
func (*Mock) CheckUploadChunkGCS(_ context.Context, chunk *driver.GCSUploadChunk) error {
	if want := chunk.End - chunk.Start + 1; chunk.Size != want {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid request. There were %d byte(s) in the request body. "+
			"There should have been %d byte(s) according to the Content-Range header %q.", chunk.Size, want, chunk.ContentRange)
	}

	if chunk.Total >= 0 && chunk.Held > chunk.Total {
		if chunk.ContentRange == "" {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid request. The upload already holds %d byte(s), more than the %d byte(s) of the object in the request body.",
				chunk.Held, chunk.Total)
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request. The upload already holds %d byte(s), more than Content-Range %q declares.",
			chunk.Held, chunk.ContentRange)
	}

	return nil
}

// VerifyCustomerKeyGCS checks the key hash supplied to read an object's data
// against the one the object was written with.
func (*Mock) VerifyCustomerKeyGCS(objectSHA256, suppliedSHA256 string) error {
	var reason, message string

	switch {
	case objectSHA256 == suppliedSHA256:
		return nil
	case suppliedSHA256 == "":
		reason = "resourceIsEncryptedWithCustomerEncryptionKey"
		message = "The target object is encrypted by a customer-supplied encryption key."
	case objectSHA256 == "":
		reason = "resourceNotEncryptedWithCustomerEncryptionKey"
		message = "The target object is not encrypted by a customer-supplied encryption key."
	default:
		reason = "customerEncryptionKeyIsIncorrect"
		message = "The provided encryption key is incorrect."
	}

	return &driver.GCSAPIError{
		Status: http.StatusBadRequest, Reason: reason, Message: message,
		Cause: cerrors.New(cerrors.InvalidArgument, message),
	}
}
