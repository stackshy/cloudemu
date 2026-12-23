package servicequotas

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/features/quota"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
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
	maxDesiredValue   = 10000000000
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

// constraint is one modeled constraint a request member fails, or "" when it
// passes.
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

	return &apiError{
		typ: "ValidationException",
		msg: fmt.Sprintf("%d validation %s detected: %s", len(failed), noun, strings.Join(failed, "; ")),
	}
}

// text checks a required string against a length limit and a pattern.
func text(field, value string, maxLen int, pattern *regexp.Regexp) constraint {
	c := constraint{field: field, value: "'" + value + "'"}

	switch {
	case value == "":
		c.failure = failEmpty
	case len(value) > maxLen:
		c.failure = fmt.Sprintf("Member must have length less than or equal to %d", maxLen)
	case !pattern.MatchString(value):
		c.failure = "Member must satisfy regular expression pattern: " + pattern.String()
	}

	return c
}

// optional skips the check when the member was not sent.
func optional(c constraint) constraint {
	if c.value == "''" {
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
	c := constraint{field: field, value: "'" + value + "'"}
	if value == "" {
		return c
	}

	for _, a := range allowed {
		if value == a {
			return c
		}
	}

	c.failure = "Member must satisfy enum value set: [" + strings.Join(allowed, ", ") + "]"

	return c
}

func level(field, v string) constraint {
	return oneOf(field, v, quota.LevelAccount, quota.LevelResource, quota.LevelAll)
}

func requestStatus(v string) constraint {
	return oneOf("status", v, quota.StatusPending, quota.StatusCaseOpened, quota.StatusApproved, quota.StatusDenied,
		quota.StatusCaseClosed, quota.StatusNotApproved, quota.StatusInvalidRequest)
}

func desiredValue(v *float64) constraint {
	c := constraint{field: "desiredValue", value: null}

	if v == nil {
		c.failure = failNull

		return c
	}

	c.value = fmt.Sprintf("'%v'", *v)

	switch {
	case *v < 0:
		c.failure = "Member must have value greater than or equal to 0"
	case *v > maxDesiredValue:
		c.failure = fmt.Sprintf("Member must have value less than or equal to %d", int64(maxDesiredValue))
	}

	return c
}

// pageInput is the paging part of every List request.
type pageInput struct {
	MaxResults *int   `json:"MaxResults"`
	NextToken  string `json:"NextToken"`
}

func (p *pageInput) constraint() constraint {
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

// page cuts the requested page out of items and converts it to wire shape. A
// token this handler did not issue is an InvalidPaginationTokenException.
func page[T, W any](items []T, in *pageInput, convert func(*T) W) (out []W, next string, err error) {
	size := maxPageSize
	if in.MaxResults != nil {
		size = *in.MaxResults
	}

	p, err := pagination.Paginate(items, in.NextToken, size)
	if err != nil {
		return nil, "", &apiError{typ: "InvalidPaginationTokenException", msg: "The pagination token is not valid."}
	}

	out = make([]W, 0, len(p.Items))
	for i := range p.Items {
		out = append(out, convert(&p.Items[i]))
	}

	return out, p.NextPageToken, nil
}
