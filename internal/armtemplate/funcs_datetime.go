package armtemplate

import (
	"strconv"
	"strings"
	"time"
)

const (
	isoDateTimeFormat = "2006-01-02T15:04:05Z"
	dateTimeSpaceUTC  = "2006-01-02 15:04:05Z"
	dateTimeISO       = "2006-01-02T15:04:05"
)

func addDateTime(t map[string]fn) {
	t["datetimeadd"] = eager("dateTimeAdd", pair, triple, fnDateTimeAdd)
	t["datetimetoepoch"] = eager("dateTimeToEpoch", 1, 1, fnDateTimeToEpoch)
	t["datetimefromepoch"] = eager("dateTimeFromEpoch", 1, 1, fnDateTimeFromEpoch)
}

func fnDateTimeAdd(_ *Context, a []any) (any, error) {
	base, err := parseTimestamp(toStr(a[0]))
	if err != nil {
		return nil, fnError("dateTimeAdd", "the base value is not a valid ISO 8601 timestamp")
	}

	dur, err := parseISO8601Duration(toStr(a[1]))
	if err != nil {
		return nil, fnError("dateTimeAdd", err.Error())
	}

	result := base.AddDate(dur.years, dur.months, dur.days).Add(dur.clock)

	layout := isoDateTimeFormat
	if len(a) == triple {
		layout = dateTimeFormatLayout(toStr(a[pair]))
	}

	return result.Format(layout), nil
}

func fnDateTimeToEpoch(_ *Context, a []any) (any, error) {
	ts, err := parseTimestamp(toStr(a[0]))
	if err != nil {
		return nil, fnError("dateTimeToEpoch", "the value is not a valid ISO 8601 timestamp")
	}

	return ts.UTC().Unix(), nil
}

func fnDateTimeFromEpoch(_ *Context, a []any) (any, error) {
	sec, err := toInt("dateTimeFromEpoch", a[0])
	if err != nil {
		return nil, err
	}

	return time.Unix(sec, 0).UTC().Format(isoDateTimeFormat), nil
}

func parseTimestamp(s string) (time.Time, error) {
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05Z07:00",
		dateTimeSpaceUTC,
		dateTimeISO,
		time.DateTime,
		time.DateOnly,
	} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t, nil
		}
	}

	return time.Time{}, invalid("invalid timestamp")
}

func dateTimeFormatLayout(spec string) string {
	switch spec {
	case "o", "O":
		return time.RFC3339Nano
	case "u":
		return dateTimeSpaceUTC
	case "s":
		return dateTimeISO
	case "d":
		return "01/02/2006"
	default:
		return dotnetLayout(spec)
	}
}

type isoDuration struct {
	years  int
	months int
	days   int
	clock  time.Duration
}

func parseISO8601Duration(raw string) (isoDuration, error) {
	sign := 1
	s := strings.TrimSpace(raw)

	if strings.HasPrefix(s, "-") {
		sign = -1
		s = s[1:]
	} else {
		s = strings.TrimPrefix(s, "+")
	}

	if !strings.HasPrefix(s, "P") || len(s) == 1 {
		return isoDuration{}, invalid("the duration is not valid ISO 8601")
	}

	datePart, timePart, hasTime := strings.Cut(s[1:], "T")
	if hasTime && timePart == "" {
		return isoDuration{}, invalid("the duration has an empty time section")
	}

	dur, err := parseDurationDate(datePart)
	if err != nil {
		return isoDuration{}, err
	}

	clock, err := parseDurationTime(timePart)
	if err != nil {
		return isoDuration{}, err
	}

	dur.years *= sign
	dur.months *= sign
	dur.days *= sign
	dur.clock = time.Duration(sign) * clock

	return dur, nil
}

func parseDurationDate(s string) (isoDuration, error) {
	var dur isoDuration

	for s != "" {
		val, unit, rest, err := readDurationPart(s)
		if err != nil {
			return isoDuration{}, err
		}

		n, err := strconv.Atoi(val)
		if err != nil {
			return isoDuration{}, invalid("the duration is not valid ISO 8601")
		}

		switch unit {
		case 'Y':
			dur.years += n
		case 'M':
			dur.months += n
		case 'W':
			dur.days += n * daysPerWeek
		case 'D':
			dur.days += n
		default:
			return isoDuration{}, invalid("the duration has an unsupported date unit")
		}

		s = rest
	}

	return dur, nil
}

const daysPerWeek = 7

func parseDurationTime(s string) (time.Duration, error) {
	var total time.Duration

	for s != "" {
		val, unit, rest, err := readDurationPart(s)
		if err != nil {
			return 0, err
		}

		d, err := timeUnitDuration(val, unit)
		if err != nil {
			return 0, err
		}

		total += d
		s = rest
	}

	return total, nil
}

func timeUnitDuration(val string, unit byte) (time.Duration, error) {
	if unit == 'S' {
		secs, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return 0, invalid("the duration seconds are not valid")
		}

		return time.Duration(secs * float64(time.Second)), nil
	}

	n, err := strconv.Atoi(val)
	if err != nil {
		return 0, invalid("the duration is not valid ISO 8601")
	}

	switch unit {
	case 'H':
		return time.Duration(n) * time.Hour, nil
	case 'M':
		return time.Duration(n) * time.Minute, nil
	default:
		return 0, invalid("the duration has an unsupported time unit")
	}
}

func readDurationPart(s string) (val string, unit byte, rest string, err error) {
	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}

	if i == 0 || i >= len(s) {
		return "", 0, "", invalid("the duration is not valid ISO 8601")
	}

	return s[:i], s[i], s[i+1:], nil
}
