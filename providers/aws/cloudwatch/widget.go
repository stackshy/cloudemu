package cloudwatch

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
)

// The default time range of a GetMetricWidgetImage widget: the last 3 hours.
const (
	defaultWidgetStart = "-PT3H"
	defaultWidgetEnd   = "-PT0H"
)

var widgetDuration = regexp.MustCompile(`^-?P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$`)

// WidgetRange resolves a metric widget's start and end, each an RFC 3339 time
// or an ISO 8601 duration back from now on the provider clock. An empty value
// takes the default; end must be after start.
func (m *Mock) WidgetRange(start, end string) (from, to time.Time, err error) {
	if start == "" {
		start = defaultWidgetStart
	}

	if end == "" {
		end = defaultWidgetEnd
	}

	now := m.opts.Clock.Now().UTC()

	if from, err = parseWidgetTime("start", start, now); err != nil {
		return from, to, err
	}

	if to, err = parseWidgetTime("end", end, now); err != nil {
		return from, to, err
	}

	if !to.After(from) {
		//nolint:revive // the CloudWatch message the client sees
		return from, to, errors.New(errors.InvalidArgument, "The end time must be after the start time.")
	}

	return from, to, nil
}

// parseWidgetTime reads an absolute RFC 3339 time or an ISO 8601 duration
// back from now, written with or without the leading minus.
func parseWidgetTime(name, v string, now time.Time) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC(), nil
	}

	m := widgetDuration.FindStringSubmatch(v)
	if m == nil || v == "P" || strings.HasSuffix(v, "T") {
		return time.Time{}, errors.Newf(errors.InvalidArgument, "The %s value '%s' is not an ISO 8601 time or duration.", name, v)
	}

	unit := []time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second}

	var d time.Duration

	for i, u := range unit {
		if m[i+1] == "" {
			continue
		}

		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return time.Time{}, errors.Newf(errors.InvalidArgument, "The %s value '%s' is not valid.", name, v)
		}

		d += time.Duration(n) * u
	}

	return now.Add(-d), nil
}
