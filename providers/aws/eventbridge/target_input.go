package eventbridge

import (
	"encoding/json"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

// maxTargetsPerRule is how many targets EventBridge lets one rule have.
const maxTargetsPerRule = 5

// arnFields is the number of colon-separated fields in an ARN. The last one,
// the resource, may itself hold colons.
const (
	arnFields = 6
	arnScheme = "arn"
)

// validateTargetInputs rejects a PutTargets request in which any target has an
// Arn that is not an ARN, or sets more than one of Input, InputPath and
// InputTransformer. EventBridge treats the three as mutually exclusive and fails
// the whole request, storing no target.
func validateTargetInputs(targets []driver.Target) error {
	for i := range targets {
		t := &targets[i]

		if !isARN(t.ARN) {
			return errors.Newf(errors.InvalidArgument,
				"Parameter %s is not valid. Reason: Provided Arn is not in correct format.", t.ARN)
		}

		set := 0

		for _, v := range []string{t.Input, t.InputPath, t.InputTransformer} {
			if v != "" {
				set++
			}
		}

		if set > 1 {
			return errors.Newf(errors.InvalidArgument,
				"Only one of Input, InputPath, or InputTransformer must be provided for target %s.", t.ID)
		}
	}

	return nil
}

// isARN reports whether s has the arn:partition:service:region:account:resource
// shape. Region and account may be empty, as they are for some services.
func isARN(s string) bool {
	parts := strings.SplitN(s, ":", arnFields)

	return len(parts) == arnFields && parts[0] == arnScheme && parts[1] != "" && parts[2] != "" && parts[5] != ""
}

// checkTargetLimit rejects a PutTargets request that would leave the rule with
// more than maxTargetsPerRule targets. A target whose ID the rule already has,
// or that the request repeats, replaces that target and does not count again.
func checkTargetLimit(existing *memstore.Store[driver.Target], targets []driver.Target) error {
	added := make(map[string]struct{}, len(targets))

	for i := range targets {
		if !existing.Has(targets[i].ID) {
			added[targets[i].ID] = struct{}{}
		}
	}

	if len(added) > 0 && existing.Len()+len(added) > maxTargetsPerRule {
		return errors.New(errors.ResourceExhausted, msgEndpointLimit)
	}

	return nil
}

// targetBody computes the payload EventBridge delivers to a single target given
// the rendered event envelope: its InputTransformer, Input or InputPath, else
// the raw envelope. PutTargets rejects a target with more than one of them, as
// real EventBridge does.
func targetBody(t *driver.Target, envelope []byte, reserved map[string]json.RawMessage) string {
	if t.InputTransformer != "" {
		if body, ok := applyInputTransformer(t.InputTransformer, envelope, reserved); ok {
			return body
		}
	}

	if t.Input != "" {
		return t.Input
	}

	if t.InputPath != "" {
		if sub, ok := extractPath(envelope, t.InputPath); ok {
			return jsonToString(sub)
		}
	}

	return string(envelope)
}

type inputTransformer struct {
	InputPathsMap map[string]string `json:"InputPathsMap"`
	InputTemplate string            `json:"InputTemplate"`
}

// applyInputTransformer substitutes each InputPathsMap variable (extracted from
// the envelope by its JSONPath) and the predefined reserved variables
// (<aws.events.*>, which need no InputPathsMap declaration) into InputTemplate.
// Substitution is quote-context aware, matching EventBridge: a string value is
// auto-quoted when the placeholder is a standalone JSON field value, but inserted
// unquoted when the placeholder already sits inside a quoted string literal
// (AWS's "Including reserved variables in a string" behavior). When the whole
// template is a JSON string literal, the delivered body is its unquoted value.
func applyInputTransformer(raw string, envelope []byte, reserved map[string]json.RawMessage) (string, bool) {
	var it inputTransformer
	if err := json.Unmarshal([]byte(raw), &it); err != nil || it.InputTemplate == "" {
		return "", false
	}

	result := substituteVars(it.InputTemplate, it.InputPathsMap, envelope, reserved)

	trimmed := strings.TrimSpace(it.InputTemplate)
	if strings.HasPrefix(trimmed, "\"") && strings.HasSuffix(trimmed, "\"") {
		var unquoted string
		if err := json.Unmarshal([]byte(result), &unquoted); err == nil {
			return unquoted, true
		}
	}

	return result, true
}

// substituteVars replaces every <name> placeholder in the template in a single
// left-to-right pass that tracks whether the placeholder sits inside a quoted
// JSON string literal. Reserved <aws.events.*> variables take precedence over
// InputPathsMap variables (reserved names cannot be overwritten). A string value
// is emitted unquoted inside a string context and quoted in a standalone JSON
// field context; object/array/number values are emitted as raw JSON, and quotes
// are stripped from them inside a string context (matching EventBridge, which
// removes internal quotes to keep a string valid).
func substituteVars(template string, paths map[string]string, envelope []byte, reserved map[string]json.RawMessage) string {
	var b strings.Builder

	inString := false

	i := 0
	for i < len(template) {
		c := template[i]

		if inString && c == '\\' && i+1 < len(template) {
			b.WriteByte(c)
			b.WriteByte(template[i+1])

			i += 2

			continue
		}

		if c == '"' {
			inString = !inString

			b.WriteByte(c)

			i++

			continue
		}

		if repl, n, ok := matchVar(template[i:], inString, paths, envelope, reserved); ok {
			b.WriteString(repl)

			i += n

			continue
		}

		b.WriteByte(c)

		i++
	}

	return b.String()
}

// matchVar tests whether s begins with a <name> placeholder for a known
// transformer variable. On a match it returns the rendered substitution (given
// the surrounding quote context), the number of bytes the placeholder occupies,
// and true; otherwise the leading byte is not the start of a substitution.
func matchVar(
	s string,
	inString bool,
	paths map[string]string,
	envelope []byte,
	reserved map[string]json.RawMessage,
) (rendered string, consumed int, matched bool) {
	if s == "" || s[0] != '<' {
		return "", 0, false
	}

	end := strings.IndexByte(s, '>')
	if end <= 0 {
		return "", 0, false
	}

	val, ok := resolveVar(s[1:end], paths, envelope, reserved)
	if !ok {
		return "", 0, false
	}

	return renderVar(val, inString), end + 1, true
}

// resolveVar returns the JSON value for a transformer variable name: a reserved
// <aws.events.*> variable if defined, otherwise the InputPathsMap variable
// resolved against the envelope. A declared InputPathsMap variable whose JSONPath
// is missing resolves to null; an unknown name is not a variable at all.
func resolveVar(name string, paths map[string]string, envelope []byte, reserved map[string]json.RawMessage) (json.RawMessage, bool) {
	if val, ok := reserved[name]; ok {
		return val, true
	}

	path, ok := paths[name]
	if !ok {
		return nil, false
	}

	val, ok := extractPath(envelope, path)
	if !ok {
		return json.RawMessage("null"), true
	}

	return val, true
}

// renderVar formats a variable's JSON value for substitution given whether the
// placeholder sits inside a quoted string literal. A JSON string is unquoted
// inside a string context and kept quoted (raw JSON) standalone; any other value
// is emitted as raw JSON, with its quotes stripped inside a string context.
func renderVar(val json.RawMessage, inString bool) string {
	var s string
	if err := json.Unmarshal(val, &s); err == nil {
		if inString {
			return s
		}

		return string(val)
	}

	if inString {
		return strings.ReplaceAll(string(val), "\"", "")
	}

	return string(val)
}

// extractPath resolves a dotted JSONPath (e.g. "$.detail.state") against the
// envelope, returning the selected value as raw JSON. Only the "$"-rooted
// dotted form EventBridge transformers use is supported.
func extractPath(envelope []byte, path string) (json.RawMessage, bool) {
	if path == "" {
		return nil, false
	}

	var cur any
	if err := json.Unmarshal(envelope, &cur); err != nil {
		return nil, false
	}

	segments := strings.Split(strings.TrimPrefix(path, "$"), ".")
	for _, seg := range segments {
		if seg == "" {
			continue
		}

		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}

		cur, ok = obj[seg]
		if !ok {
			return nil, false
		}
	}

	out, err := json.Marshal(cur)
	if err != nil {
		return nil, false
	}

	return out, true
}

// jsonToString renders selected JSON for delivery: a JSON string is delivered as
// its unquoted content; any other value as its compact JSON form.
func jsonToString(val json.RawMessage) string {
	var s string
	if err := json.Unmarshal(val, &s); err == nil {
		return s
	}

	return string(val)
}
