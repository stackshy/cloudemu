package s3

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// postPolicy is the policy document of a browser upload.
// https://docs.aws.amazon.com/AmazonS3/latest/API/sigv4-HTTPPOSTConstructPolicy.html
type postPolicy struct {
	Expiration time.Time         `json:"expiration"`
	Conditions []json.RawMessage `json:"conditions"`
}

// checkPostPolicy checks the fields of a form and the size of its file against
// the base64 policy document. fields has lower case names, the bucket included.
func checkPostPolicy(encoded string, fields map[string]string, size int64, now time.Time) error {
	var p postPolicy

	doc, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || json.Unmarshal(doc, &p) != nil || p.Expiration.IsZero() || p.Conditions == nil {
		return errPolicyDocument("Invalid JSON.")
	}

	if !now.Before(p.Expiration) {
		return errPolicyRefused("Policy expired.")
	}

	named := map[string]bool{}

	for _, raw := range p.Conditions {
		if err := checkPostCondition(raw, fields, size, named); err != nil {
			return err
		}
	}

	for name := range fields {
		if !named[name] && !postFieldExempt(name) {
			return errPolicyRefused("Extra input fields: " + name)
		}
	}

	return nil
}

// postFieldExempt reports whether a field needs no condition in the policy.
func postFieldExempt(name string) bool {
	return name == "x-amz-signature" || name == "policy" || strings.HasPrefix(name, "x-ignore-")
}

// checkPostCondition checks one condition and notes the field it is about in
// named. A condition is {"field": "value"}, ["eq" or "starts-with", "$field",
// "value"] or ["content-length-range", min, max].
func checkPostCondition(raw json.RawMessage, fields map[string]string, size int64, named map[string]bool) error {
	var exact map[string]string
	if json.Unmarshal(raw, &exact) == nil {
		for name, want := range exact {
			name = strings.ToLower(name)
			named[name] = true

			if fields[name] != want {
				return errPolicyCondition(raw)
			}
		}

		return nil
	}

	const parts = 3

	var c []any
	if json.Unmarshal(raw, &c) != nil || len(c) != parts {
		return errPolicyDocument("Invalid Condition.")
	}

	op, _ := c[0].(string)
	if strings.EqualFold(op, "content-length-range") {
		return checkPostSize(c[1], c[2], size)
	}

	field, _ := c[1].(string)
	want, isText := c[2].(string)
	name, isField := strings.CutPrefix(strings.ToLower(field), "$")

	if !isText || !isField {
		return errPolicyDocument("Invalid Condition.")
	}

	named[name] = true

	switch strings.ToLower(op) {
	case "eq":
		if fields[name] != want {
			return errPolicyCondition(raw)
		}
	case "starts-with":
		if !strings.HasPrefix(fields[name], want) {
			return errPolicyCondition(raw)
		}
	default:
		return errPolicyDocument("Invalid Condition.")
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
