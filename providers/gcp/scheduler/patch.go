package scheduler

import (
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/scheduler/driver"
)

// Update-mask paths of a Job, in their JSON spelling.
const (
	maskAll = "*"

	pathName            = "name"
	pathDescription     = "description"
	pathSchedule        = "schedule"
	pathTimeZone        = "timeZone"
	pathAttemptDeadline = "attemptDeadline"
	pathRetryConfig     = "retryConfig"
	pathHTTPTarget      = "httpTarget"
	pathPubsubTarget    = "pubsubTarget"
	pathAppEngineTarget = "appEngineHttpTarget"

	// Subfields the HTTP and App Engine targets share.
	pathHTTPMethod = "httpMethod"
	pathHeaders    = "headers"
	pathBody       = "body"

	// Subfield the OAuth and OIDC tokens share.
	pathServiceAccountEmail = "serviceAccountEmail"

	// Output-only nested field; accepted as a no-op before allocating messages.
	pathAppEngineRoutingHost = pathAppEngineTarget + ".appEngineRouting.host"
)

// applyMask copies the fields of job named in mask from patch, and leaves every
// other field untouched. An empty mask or "*" replaces every field. A path that
// names no Job field is INVALID_ARGUMENT. On an error job may be partly
// patched, so the caller passes a copy.
func applyMask(job, patch *driver.Job, mask []string) error {
	for _, path := range expandMask(mask) {
		camel, ok := camelPath(path)
		if !ok || !applyPath(job, patch, camel) {
			return cerrors.Newf(cerrors.InvalidArgument, "updateMask path %q is not a Job field", path)
		}
	}

	return nil
}

// expandMask returns the paths mask stands for: every updatable field when it
// is empty or contains "*".
func expandMask(mask []string) []string {
	if len(mask) != 0 && !slices.Contains(mask, maskAll) {
		return mask
	}

	return []string{
		pathDescription, pathSchedule, pathTimeZone, pathAttemptDeadline, pathRetryConfig,
		pathHTTPTarget, pathPubsubTarget, pathAppEngineTarget,
	}
}

// maskHas reports whether mask names the scalar field path.
func maskHas(mask []string, path string) bool {
	return slices.ContainsFunc(expandMask(mask), func(p string) bool {
		camel, ok := camelPath(p)
		return ok && camel == path
	})
}

// maskHasTarget reports whether mask names a target or a field inside one.
func maskHasTarget(mask []string) bool {
	return slices.ContainsFunc(expandMask(mask), func(p string) bool {
		camel, ok := camelPath(p)
		if !ok {
			return false
		}

		head, _, _ := strings.Cut(camel, ".")
		return head == pathHTTPTarget || head == pathPubsubTarget || head == pathAppEngineTarget
	})
}

// camelPath converts a snake_case mask path (the proto spelling) to the
// camelCase JSON spelling, so both are accepted. It reports false when any
// dot-segment or underscore-separated component is empty.
func camelPath(path string) (string, bool) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", false
	}

	segs := strings.Split(trimmed, ".")
	for i, seg := range segs {
		words := strings.Split(seg, "_")
		for j, w := range words {
			if w == "" {
				return "", false
			}

			if j > 0 {
				words[j] = strings.ToUpper(w[:1]) + w[1:]
			}
		}

		segs[i] = strings.Join(words, "")
	}

	return strings.Join(segs, "."), true
}

// applyPath copies the field at path from patch to job. It reports false when a
// Job has no such field.
func applyPath(job, patch *driver.Job, path string) bool {
	if path == pathAppEngineRoutingHost {
		return true
	}

	head, sub, nested := strings.Cut(path, ".")

	switch head {
	case pathRetryConfig:
		return applyMessage(&job.RetryConfig, patch.RetryConfig, sub, nested, applyRetryField)
	case pathHTTPTarget:
		return applyMessage(&job.HTTPTarget, patch.HTTPTarget, sub, nested, applyHTTPField)
	case pathPubsubTarget:
		return applyMessage(&job.PubsubTarget, patch.PubsubTarget, sub, nested, applyPubsubField)
	case pathAppEngineTarget:
		return applyMessage(&job.AppEngineHTTPTarget, patch.AppEngineHTTPTarget, sub, nested, applyAppEngineField)
	default:
		return applyScalar(job, patch, path)
	}
}

// applyMessage copies the message src to dst: the whole message, or only its
// field sub when the path is nested. A nil src clears that field, and a message
// neither side has stays unset.
func applyMessage[T any](dst **T, src *T, sub string, nested bool, applyField func(dst, src *T, path string) bool) bool {
	if !nested {
		*dst = src
		return true
	}

	unset := *dst == nil && src == nil

	if src == nil {
		src = new(T)
	}

	if *dst == nil {
		*dst = new(T)
	}

	ok := applyField(*dst, src, sub)

	if unset {
		*dst = nil
	}

	return ok
}

// applyScalar copies a scalar Job field. The fields a client cannot set are
// valid paths that change nothing: a service must ignore output-only fields in
// an update mask (https://google.aip.dev/203).
func applyScalar(job, patch *driver.Job, path string) bool {
	switch path {
	case pathDescription:
		job.Description = patch.Description
	case pathSchedule:
		job.Schedule = patch.Schedule
	case pathTimeZone:
		job.TimeZone = patch.TimeZone
	case pathAttemptDeadline:
		job.AttemptDeadline = patch.AttemptDeadline
	case pathName, "state", "scheduleTime", "lastAttemptTime", "userUpdateTime", "satisfiesPzs",
		"status", "status.code", "status.message", "status.details":
	default:
		return false
	}

	return true
}

func applyRetryField(dst, src *driver.RetryConfig, path string) bool {
	switch path {
	case "retryCount":
		dst.RetryCount = src.RetryCount
	case "maxRetryDuration":
		dst.MaxRetryDuration = src.MaxRetryDuration
	case "minBackoffDuration":
		dst.MinBackoffDuration = src.MinBackoffDuration
	case "maxBackoffDuration":
		dst.MaxBackoffDuration = src.MaxBackoffDuration
	case "maxDoublings":
		dst.MaxDoublings = src.MaxDoublings
	default:
		return false
	}

	return true
}

func applyHTTPField(dst, src *driver.HTTPTarget, path string) bool {
	switch path {
	case "uri":
		dst.URI = src.URI
	case pathHTTPMethod:
		dst.HTTPMethod = src.HTTPMethod
	case pathHeaders:
		dst.Headers = src.Headers
	case pathBody:
		dst.Body = src.Body
	default:
		return applyTokenField(dst, src, path)
	}

	return true
}

// applyTokenField copies the oauthToken or oidcToken of an HTTP target. The two
// are a oneof, so setting one drops the other. A token with every subfield
// cleared is dropped too: gcloud's --clear-auth-token masks each subfield.
func applyTokenField(dst, src *driver.HTTPTarget, path string) bool {
	head, sub, nested := strings.Cut(path, ".")

	var ok bool

	switch head {
	case "oauthToken":
		ok = applyMessage(&dst.OAuthToken, src.OAuthToken, sub, nested, applyOAuthField)

		if src.OAuthToken != nil {
			dst.OidcToken = nil
		}
	case "oidcToken":
		ok = applyMessage(&dst.OidcToken, src.OidcToken, sub, nested, applyOidcField)

		if src.OidcToken != nil {
			dst.OAuthToken = nil
		}
	}

	if dst.OAuthToken != nil && *dst.OAuthToken == (driver.OAuthToken{}) {
		dst.OAuthToken = nil
	}

	if dst.OidcToken != nil && *dst.OidcToken == (driver.OidcToken{}) {
		dst.OidcToken = nil
	}

	return ok
}

func applyOAuthField(dst, src *driver.OAuthToken, path string) bool {
	switch path {
	case pathServiceAccountEmail:
		dst.ServiceAccountEmail = src.ServiceAccountEmail
	case "scope":
		dst.Scope = src.Scope
	default:
		return false
	}

	return true
}

func applyOidcField(dst, src *driver.OidcToken, path string) bool {
	switch path {
	case pathServiceAccountEmail:
		dst.ServiceAccountEmail = src.ServiceAccountEmail
	case "audience":
		dst.Audience = src.Audience
	default:
		return false
	}

	return true
}

func applyPubsubField(dst, src *driver.PubsubTarget, path string) bool {
	switch path {
	case "topicName":
		dst.TopicName = src.TopicName
	case "data":
		dst.Data = src.Data
	case "attributes":
		dst.Attributes = src.Attributes
	default:
		return false
	}

	return true
}

func applyAppEngineField(dst, src *driver.AppEngineHTTPTarget, path string) bool {
	head, sub, nested := strings.Cut(path, ".")
	if head == "appEngineRouting" {
		return applyMessage(&dst.AppEngineRouting, src.AppEngineRouting, sub, nested, applyRoutingField)
	}

	switch path {
	case pathHTTPMethod:
		dst.HTTPMethod = src.HTTPMethod
	case "relativeUri":
		dst.RelativeURI = src.RelativeURI
	case pathHeaders:
		dst.Headers = src.Headers
	case pathBody:
		dst.Body = src.Body
	default:
		return false
	}

	return true
}

func applyRoutingField(dst, src *driver.AppEngineRouting, path string) bool {
	switch path {
	case "service":
		dst.Service = src.Service
	case "version":
		dst.Version = src.Version
	case "instance":
		dst.Instance = src.Instance
	default:
		return false
	}

	return true
}
