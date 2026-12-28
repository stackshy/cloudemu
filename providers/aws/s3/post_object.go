package s3

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

var _ driver.PostPolicyChecker = (*Mock)(nil)

// postPolicy is the policy document of a browser upload.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-HTTPPOSTConstructPolicy.html
type postPolicy struct {
	Expiration time.Time         `json:"expiration"`
	Conditions []json.RawMessage `json:"conditions"`
}

// CheckPostPolicy implements driver.PostPolicyChecker.
func (m *Mock) CheckPostPolicy(_ context.Context, form driver.PostForm) error {
	p, err := parsePostPolicy(form.Policy)
	if err != nil {
		return err
	}

	if !m.opts.Clock.Now().Before(p.Expiration) {
		return errPolicyRefused("Policy expired.")
	}

	named := map[string]bool{}

	for _, raw := range p.Conditions {
		if err := checkPostCondition(raw, &form, named); err != nil {
			return err
		}
	}

	for name := range form.Fields {
		if !named[name] && !postFieldExempt(name) {
			return errPolicyRefused("Extra input fields: " + name)
		}
	}

	return nil
}

func parsePostPolicy(encoded string) (*postPolicy, error) {
	var p postPolicy

	doc, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(doc, &p) != nil || p.Expiration.IsZero() || p.Conditions == nil {
		return nil, errPolicyDocument("Invalid JSON.")
	}

	return &p, nil
}

// postFieldExempt reports whether a field needs no condition in the document.
func postFieldExempt(name string) bool {
	switch name {
	case "x-amz-signature", "awsaccesskeyid", "signature":
		return true
	}

	return strings.HasPrefix(name, "x-ignore-")
}

// checkPostCondition checks one condition and notes the field it is about in
// named. A condition is {"field": "value"}, ["eq" or "starts-with", "$field",
// "value"] or ["content-length-range", min, max].
func checkPostCondition(raw json.RawMessage, form *driver.PostForm, named map[string]bool) error {
	var exact map[string]string
	if json.Unmarshal(raw, &exact) == nil {
		for name, want := range exact {
			name = strings.ToLower(name)
			named[name] = true

			if form.Fields[name] != want {
				return errPolicyCondition(raw)
			}
		}

		return nil
	}

	const parts = 3

	var c []any
	if json.Unmarshal(raw, &c) != nil || len(c) != parts {
		return errPolicyDocument(invalidCondition)
	}

	op, _ := c[0].(string)
	op = strings.ToLower(op)

	if op == "content-length-range" {
		return checkPostSize(c[1], c[2], form.Size)
	}

	field, _ := c[1].(string)
	want, isText := c[2].(string)
	name, isField := strings.CutPrefix(strings.ToLower(field), "$")

	if !isText || !isField {
		return errPolicyDocument(invalidCondition)
	}

	named[name] = true

	return checkPostField(raw, op, form.Fields[name], want)
}

const invalidCondition = "Invalid Condition."

// checkPostField checks the value of a field with the operator of a condition.
func checkPostField(raw json.RawMessage, op, value, want string) error {
	var ok bool

	switch op {
	case "eq":
		ok = value == want
	case "starts-with":
		ok = strings.HasPrefix(value, want)
	default:
		return errPolicyDocument(invalidCondition)
	}

	if !ok {
		return errPolicyCondition(raw)
	}

	return nil
}

// checkPostSize checks the size of the file against a content-length-range.
func checkPostSize(low, high any, size int64) error {
	least, okLow := policyNumber(low)
	most, okHigh := policyNumber(high)

	switch {
	case !okLow || !okHigh:
		return errPolicyDocument("Invalid content-length-range.")
	case size < least:
		return cerrors.NewReason(cerrors.InvalidArgument, "EntityTooSmall", "Your proposed upload is smaller than the minimum allowed size")
	case size > most:
		return cerrors.NewReason(cerrors.InvalidArgument, "EntityTooLarge", "Your proposed upload exceeds the maximum allowed size")
	}

	return nil
}

// policyNumber reads a number, which a policy may have as a string.
func policyNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	}

	return 0, false
}

func errPolicyDocument(why string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, "InvalidPolicyDocument", "Invalid Policy: "+why)
}

func errPolicyRefused(why string) error {
	return cerrors.New(cerrors.PermissionDenied, "Invalid according to Policy: "+why)
}

func errPolicyCondition(raw json.RawMessage) error {
	return errPolicyRefused("Policy Condition failed: " + string(raw))
}
