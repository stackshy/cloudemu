package servicequotas

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/servicequotas/driver"
)

// Input limits from the Service Quotas API reference.
const (
	maxServiceCodeLen = 63
	maxQuotaCodeLen   = 128
	maxRegionLen      = 64
	maxRequestIDLen   = 128
	maxARNLen         = 1011
	maxTagKeyLen      = 128
	maxTagValueLen    = 256
	maxPageSize       = 100
	maxDesiredValue   = 10_000_000_000
)

// Constraint failures more than one member reports.
const (
	null      = "null" // how a missing member is shown
	failNull  = "Member must not be null"
	failEmpty = "Member must have length greater than or equal to 1"
)

var (
	codePattern      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9-]*$`)
	requestIDPattern = regexp.MustCompile(`^[0-9a-zA-Z][a-zA-Z0-9-]*$`)
	arnPattern       = regexp.MustCompile(`^arn:aws(-\w+)*:.*:.+:\d{12}:.+$`)
)

// constraint is one modeled constraint a request member fails; failure is ""
// when it passes.
type constraint struct {
	field, value, failure string
}

// validate returns the ValidationException AWS answers when request members
// break their modeled constraints, listing every failure.
func validate(checks ...constraint) error {
	var failed []string

	for _, c := range checks {
		if c.failure != "" {
			failed = append(failed, fmt.Sprintf("Value %s at '%s' failed to satisfy constraint: %s", c.value, c.field, c.failure))
		}
	}

	if len(failed) == 0 {
		return nil
	}

	noun := "errors"
	if len(failed) == 1 {
		noun = "error"
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, driver.ReasonValidation,
		"%d validation %s detected: %s", len(failed), noun, strings.Join(failed, "; "))
}

// orZero returns in, or a zero value when a Go caller passes nil.
func orZero[T any](in *T) *T {
	if in == nil {
		return new(T)
	}

	return in
}

// text checks a required string against a length limit and a pattern.
func text(field, value string, maxLen int, pattern *regexp.Regexp) constraint {
	c := constraint{field: field, value: quoted(value)}

	switch {
	case value == "":
		c.failure = failEmpty
	case len(value) > maxLen:
		c.failure = tooLong(maxLen)
	case !pattern.MatchString(value):
		c.failure = "Member must satisfy regular expression pattern: " + pattern.String()
	}

	return c
}

func quoted(value string) string { return "'" + value + "'" }

func tooLong(maxLen int) string {
	return fmt.Sprintf("Member must have length less than or equal to %d", maxLen)
}

// optional skips the check of a member that was not sent.
func optional(c constraint) constraint {
	if c.value == quoted("") {
		c.failure = ""
	}

	return c
}

func serviceCode(v string) constraint { return text("serviceCode", v, maxServiceCodeLen, codePattern) }
func quotaCode(v string) constraint   { return text("quotaCode", v, maxQuotaCodeLen, codePattern) }
func awsRegion(v string) constraint   { return text("awsRegion", v, maxRegionLen, codePattern) }
func resourceARN(v string) constraint { return text("resourceARN", v, maxARNLen, arnPattern) }

func requestID(v string) constraint {
	return text("requestId", v, maxRequestIDLen, requestIDPattern)
}

// oneOf checks an optional enum member.
func oneOf(field, value string, allowed ...string) constraint {
	c := constraint{field: field, value: quoted(value)}

	if value != "" && !slices.Contains(allowed, value) {
		c.failure = "Member must satisfy enum value set: [" + strings.Join(allowed, ", ") + "]"
	}

	return c
}

func level(field, v string) constraint {
	return oneOf(field, v, driver.LevelAccount, driver.LevelResource, driver.LevelAll)
}

func requestStatus(v driver.Status) constraint {
	statuses := slices.Concat([]driver.Status{driver.StatusPending, driver.StatusCaseOpened}, finalStatuses())
	allowed := make([]string, 0, len(statuses))

	for _, s := range statuses {
		allowed = append(allowed, string(s))
	}

	return oneOf("status", string(v), allowed...)
}

func desiredValue(v *float64) constraint {
	c := constraint{field: "desiredValue", value: null}

	if v == nil {
		c.failure = failNull

		return c
	}

	c.value = fmt.Sprintf("'%v'", *v)

	switch {
	case *v > maxDesiredValue:
		c.failure = fmt.Sprintf("Member must have value less than or equal to %d", int64(maxDesiredValue))
	case !(*v >= 0): // also not a number
		c.failure = "Member must have value greater than or equal to 0"
	}

	return c
}

func tagKey(i int, key string) constraint {
	c := constraint{field: fmt.Sprintf("%s.%d.member.key", memberTags, i+1), value: quoted(key)}

	switch {
	case key == "":
		c.failure = failEmpty
	case utf8.RuneCountInString(key) > maxTagKeyLen:
		c.failure = tooLong(maxTagKeyLen)
	}

	return c
}

func tagValue(i int, value *string) constraint {
	c := constraint{field: fmt.Sprintf("%s.%d.member.value", memberTags, i+1), value: null}

	if value == nil {
		c.failure = failNull

		return c
	}

	c.value = quoted(*value)

	if utf8.RuneCountInString(*value) > maxTagValueLen {
		c.failure = tooLong(maxTagValueLen)
	}

	return c
}

func pageSize(p *driver.Page) constraint {
	c := constraint{field: "maxResults"}

	if p.MaxResults == nil {
		return c
	}

	c.value = fmt.Sprintf("'%d'", *p.MaxResults)

	switch {
	case *p.MaxResults < 1:
		c.failure = "Member must have value greater than or equal to 1"
	case *p.MaxResults > maxPageSize:
		c.failure = fmt.Sprintf("Member must have value less than or equal to %d", maxPageSize)
	}

	return c
}

// pageOf returns the page p selects of items, in the order cmp gives the
// positions; position returns the one of an index of items.
func pageOf[T any](
	items []T, position func(i int) []string, cmp func(a, b []string) int, p *driver.Page,
) (page []T, next string, err error) {
	size := maxPageSize
	if p.MaxResults != nil {
		size = *p.MaxResults
	}

	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}

	picked, next, err := pagination.SortedPage(order, position, cmp, p.NextToken, size)
	if err != nil {
		return nil, "", cerrors.NewReason(cerrors.InvalidArgument, driver.ReasonInvalidPageToken, "The pagination token is not valid.")
	}

	page = make([]T, 0, len(picked))
	for _, i := range picked {
		page = append(page, items[i])
	}

	return page, next, nil
}
