package cloudtasks

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	"github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	maxDispatchesPerSecondLimit  = 500
	maxConcurrentDispatchesLimit = 5000
	maxQueueIDLen                = 100
	maxTaskIDLen                 = 500
)

var (
	queueIDRe  = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	taskIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	durationRe = regexp.MustCompile(`^-?\d+(\.\d{1,9})?s$`)
)

func invalid(format string, args ...any) error {
	return cerrors.Newf(cerrors.InvalidArgument, format, args...)
}

// newQueueName is the full name of the queue cfg creates. The name a client
// sends must be under the parent it creates the queue in.
func (m *Mock) newQueueName(cfg *driver.QueueConfig) (string, error) {
	id := cfg.Name[strings.LastIndex(cfg.Name, "/")+1:]
	if id == "" {
		return "", gcperr.Invalid("queue name is required")
	}

	name := cfg.Name

	if cfg.Parent != "" {
		name = cfg.Parent + "/queues/" + id
		if strings.Contains(cfg.Name, "/") && cfg.Name != name && scope.ByProjectID(cfg.Name, m.projectID) != name {
			return "", invalid("Queue name %s must be under the parent %s", cfg.Name, cfg.Parent)
		}
	}

	return name, validateQueueID(name)
}

// validateQueueID checks the trailing queue id of a full queue name.
func validateQueueID(name string) error {
	id := name[strings.LastIndex(name, "/")+1:]
	if id == "" || len(id) > maxQueueIDLen || !queueIDRe.MatchString(id) {
		return invalid("Queue ID %q must contain only letters, numbers and hyphens and be at most %d characters",
			id, maxQueueIDLen)
	}

	return nil
}

// parseDuration parses a proto Duration string ("10s", "0.100s") into seconds.
func parseDuration(s string) (float64, bool) {
	if !durationRe.MatchString(s) {
		return 0, false
	}

	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "s"), 64)
	if err != nil || math.IsNaN(v) {
		return 0, false
	}

	return v, true
}

// validateQueue checks a fully-defaulted queue's rate limits, retry config and
// logging config against the documented Cloud Tasks limits.
func validateQueue(q *driver.Queue) error {
	if rl := q.RateLimits; rl != nil {
		if rl.MaxDispatchesPerSecond < 0 || rl.MaxDispatchesPerSecond > maxDispatchesPerSecondLimit {
			return invalid("Queue rate limit max_dispatches_per_second must be between 0 and %d", maxDispatchesPerSecondLimit)
		}

		if rl.MaxConcurrentDispatches < 0 || rl.MaxConcurrentDispatches > maxConcurrentDispatchesLimit {
			return invalid("Queue rate limit max_concurrent_dispatches must be between 0 and %d", maxConcurrentDispatchesLimit)
		}
	}

	if q.StackdriverLoggingConfig != nil {
		if r := q.StackdriverLoggingConfig.SamplingRatio; r < 0 || r > 1 {
			return invalid("Queue stackdriver_logging_config.sampling_ratio must be between 0 and 1")
		}
	}

	return validateRetry(q.RetryConfig)
}

func validateRetry(rc *driver.RetryConfig) error {
	if rc == nil {
		return nil
	}

	if rc.MaxAttempts < -1 {
		return invalid("Queue retry config max_attempts must be -1 (unlimited) or non-negative")
	}

	if rc.MaxDoublings < 0 {
		return invalid("Queue retry config max_doublings must be non-negative")
	}

	return validateRetryDurations(rc)
}

func validateRetryDurations(rc *driver.RetryConfig) error {
	retryDur, ok1 := parseDuration(rc.MaxRetryDuration)
	minB, ok2 := parseDuration(rc.MinBackoff)
	maxB, ok3 := parseDuration(rc.MaxBackoff)

	if !ok1 || !ok2 || !ok3 || retryDur < 0 || minB < 0 || maxB < 0 {
		return invalid("Queue retry config durations must be valid non-negative durations such as \"10s\"")
	}

	if minB > maxB {
		return invalid("Queue retry config min_backoff must not exceed max_backoff")
	}

	return nil
}
