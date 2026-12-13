// Package apigwcommon holds the helpers API Gateway REST (v1) and HTTP/WebSocket
// (v2) share: JWT claim decoding, scope matching, stage-variable expansion,
// Lambda integration URI parsing and IAM-style glob matching.
package apigwcommon

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// JWTClaims decodes the payload of a JWT without verifying its signature (the
// emulator has no issuer signing keys).
func JWTClaims(token string) (map[string]any, bool) {
	const parts = 3

	segs := strings.Split(token, ".")
	if len(segs) != parts {
		return nil, false
	}

	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(segs[1], "="))
	if err != nil {
		return nil, false
	}

	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, false
	}

	return claims, true
}

// ClaimStrings renders claims as the string map a proxy event carries: strings
// verbatim, everything else as its JSON text.
func ClaimStrings(claims map[string]any) map[string]string {
	out := make(map[string]string, len(claims))

	for k, v := range claims {
		if s, ok := v.(string); ok {
			out[k] = s
			continue
		}

		b, _ := json.Marshal(v)
		out[k] = string(b)
	}

	return out
}

// TokenScopes returns the scopes a token carries: the space-separated "scope"
// claim, or the "scp" claim (string or array).
func TokenScopes(claims map[string]any) []string {
	if s, ok := claims["scope"].(string); ok {
		return strings.Fields(s)
	}

	switch v := claims["scp"].(type) {
	case string:
		return strings.Fields(v)
	case []any:
		out := make([]string, 0, len(v))

		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}

		return out
	}

	return nil
}

// HasScope reports whether the token carries at least one of want.
func HasScope(claims map[string]any, want []string) bool {
	have := TokenScopes(claims)

	for _, w := range want {
		for _, h := range have {
			if h == w {
				return true
			}
		}
	}

	return false
}

// ExpandStageVariables substitutes ${stageVariables.name} in s. When a variable
// is not defined it returns that variable's name as missing.
func ExpandStageVariables(s string, vars map[string]string) (out, missing string) {
	const open = "${stageVariables."

	var b strings.Builder

	for {
		i := strings.Index(s, open)
		if i < 0 {
			b.WriteString(s)

			return b.String(), missing
		}

		end := strings.IndexByte(s[i:], '}')
		if end < 0 {
			b.WriteString(s)

			return b.String(), missing
		}

		b.WriteString(s[:i])

		name := s[i+len(open) : i+end]
		if v, ok := vars[name]; ok {
			b.WriteString(v)
		} else if missing == "" {
			missing = name
		}

		s = s[i+end+1:]
	}
}

// ExtractLambdaTarget pulls the Lambda function ARN (or name) out of an
// integration URI of the form
// arn:aws:apigateway:<region>:lambda:path/2015-03-31/functions/<function-arn>/invocations.
// A URI without those markers is returned unchanged.
func ExtractLambdaTarget(uri string) string {
	const (
		marker = "/functions/"
		suffix = "/invocations"
	)

	i := strings.Index(uri, marker)
	if i < 0 {
		return uri
	}

	rest := uri[i+len(marker):]
	if j := strings.Index(rest, suffix); j >= 0 {
		return rest[:j]
	}

	return rest
}

// Glob matches s against a pattern where "*" is any run and "?" any one
// character.
func Glob(pattern, s string) bool {
	re := "^" + strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern)) + "$"

	ok, err := regexp.MatchString(re, s)

	return err == nil && ok
}
