package iam

import (
	"encoding/json"
	"math"
	"strconv"

	iamdriver "github.com/stackshy/cloudemu/v2/services/iam/driver"
)

// The enum values the handler names only to read or render them.
const (
	stageBeta       = "BETA"
	stageGA         = "GA"
	stageDeprecated = "DEPRECATED"
	stageEAP        = "EAP"

	keyAlgUnspecified         = "KEY_ALG_UNSPECIFIED"
	privateKeyTypeUnspecified = "TYPE_UNSPECIFIED"
)

// The enum fields of the request bodies. A field holds the name of its value,
// whether the body gave the name or the number. A number the enum does not
// define is kept in decimal form, for the check of the field to refuse.
// https://protobuf.dev/programming-guides/json/
type (
	roleStage      string
	roleView       string
	keyAlgorithm   string
	privateKeyType string
)

// UnmarshalJSON decodes a google.iam.admin.v1.Role.RoleLaunchStage.
func (s *roleStage) UnmarshalJSON(raw []byte) error {
	return decodeEnum(raw, (*string)(s), map[int32]string{
		0: stageAlpha, 1: stageBeta, 2: stageGA, 4: stageDeprecated, 5: stageDisabled, 6: stageEAP,
	})
}

// UnmarshalJSON decodes a google.iam.admin.v1.RoleView.
func (v *roleView) UnmarshalJSON(raw []byte) error {
	return decodeEnum(raw, (*string)(v), map[int32]string{0: "BASIC", 1: "FULL"})
}

// UnmarshalJSON decodes a google.iam.admin.v1.ServiceAccountKeyAlgorithm.
func (a *keyAlgorithm) UnmarshalJSON(raw []byte) error {
	return decodeEnum(raw, (*string)(a), map[int32]string{0: keyAlgUnspecified, 1: iamdriver.GCPKeyAlgRSA1024, 2: iamdriver.GCPKeyAlgRSA2048})
}

// UnmarshalJSON decodes a google.iam.admin.v1.ServiceAccountPrivateKeyType.
func (k *privateKeyType) UnmarshalJSON(raw []byte) error {
	return decodeEnum(raw, (*string)(k), map[int32]string{
		0: privateKeyTypeUnspecified, 1: privateKeyTypePKCS12, 2: iamdriver.GCPKeyFileJSON,
	})
}

// decodeEnum stores the enum value raw in dst by name. names maps the numbers
// of the enum to their names.
func decodeEnum(raw []byte, dst *string, names map[int32]string) error {
	number, err := strconv.ParseFloat(string(raw), 64)
	if err != nil {
		return json.Unmarshal(raw, dst)
	}

	// A whole number may be written with a fraction or an exponent, like 2.0.
	if number == math.Trunc(number) && number >= math.MinInt32 && number <= math.MaxInt32 {
		raw = strconv.AppendInt(nil, int64(number), decimalBase)
	}

	var n int32
	if err := json.Unmarshal(raw, &n); err != nil {
		return err
	}

	name, ok := names[n]
	if !ok {
		name = string(raw)
	}

	*dst = name

	return nil
}
