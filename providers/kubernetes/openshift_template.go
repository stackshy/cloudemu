package kubernetes

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// `oc process` server-side: POST a Template to
// /apis/template.openshift.io/v1/namespaces/<ns>/processedtemplates and get the
// Template back with every parameter resolved (provided value, else a value
// generated from its `generate`/`from` expression) and every ${PARAM} /
// ${{PARAM}} reference in the objects substituted. It does NOT create the
// objects — that is what a client then pipes into `oc apply`. This matches the
// real processedtemplates endpoint's contract.

// processedTemplateTarget returns the namespace a processedtemplates POST
// targets, or ok=false when the path is not that endpoint.
func processedTemplateTarget(path string) (namespace string, ok bool) {
	const marker = "/apis/template.openshift.io/v1/namespaces/"
	if !strings.HasPrefix(path, marker) || !strings.HasSuffix(path, "/processedtemplates") {
		return "", false
	}

	rest := strings.TrimSuffix(strings.TrimPrefix(path, marker), "/processedtemplates")
	if rest == "" || strings.Contains(rest, "/") {
		return "", false
	}

	return rest, true
}

// serveProcessedTemplate resolves a Template's parameters and substitutes them
// into its objects, returning the processed Template.
func (*ClusterState) serveProcessedTemplate(w http.ResponseWriter, r *http.Request) {
	var tmpl map[string]any
	if err := json.NewDecoder(r.Body).Decode(&tmpl); err != nil {
		k8sstatus.WriteBadRequest(w, "openshift: processedtemplate: invalid body: "+err.Error())

		return
	}

	values, missing := resolveTemplateParameters(tmpl)
	if missing != nil {
		writeMissingParameter(w, tmpl, missing)

		return
	}

	if objs, ok := tmpl["objects"].([]any); ok {
		substituted, err := substituteTemplateObjects(objs, values)
		if err != nil {
			k8sstatus.WriteBadRequest(w, "openshift: processedtemplate: "+err.Error())

			return
		}

		stampTemplateLabels(tmpl, substituted)

		tmpl["objects"] = substituted
	}

	tmpl["apiVersion"] = apiGroupOSTemplate + "/v1"
	tmpl["kind"] = "Template"

	k8sstatus.WriteJSON(w, http.StatusOK, tmpl)
}

// resolveTemplateParameters fills each parameter's value in place (using the
// provided value, else generating one from its expression) and returns the
// name->value map used for substitution. A parameter marked required that ends
// up with no value is collected as missing, with its index.
func resolveTemplateParameters(tmpl map[string]any) (values map[string]string, missing []missingParameter) {
	values = map[string]string{}

	params, ok := tmpl["parameters"].([]any)
	if !ok {
		return values, nil
	}

	for i, raw := range params {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}

		name, _ := p["name"].(string)
		if name == "" {
			continue
		}

		value, _ := p["value"].(string)
		if value == "" {
			if from, _ := p["from"].(string); from != "" {
				if gen, _ := p["generate"].(string); gen != "" {
					value = genFromExpression(from)
				}
			}
		}

		if required, _ := p["required"].(bool); required && value == "" {
			missing = append(missing, missingParameter{index: i, name: name})
		}

		p["value"] = value
		values[name] = value
	}

	return values, missing
}

// missingParameter is a required template parameter that has no value.
type missingParameter struct {
	index int
	name  string
}

// field is the parameter's path in the Template, as the API reports it.
func (m *missingParameter) field() string {
	return "template.parameters[" + strconv.Itoa(m.index) + "]"
}

// writeMissingParameter answers a template with a required parameter that has
// no value the way the processedtemplates endpoint does: 422 Invalid with a
// FieldValueRequired cause.
func writeMissingParameter(w http.ResponseWriter, tmpl map[string]any, missing []missingParameter) {
	meta, _ := tmpl["metadata"].(map[string]any)
	name, _ := meta["name"].(string)

	causes := make([]metav1.StatusCause, 0, len(missing))
	messages := make([]string, 0, len(missing))

	for _, m := range missing {
		detail := m.field() + ": parameter " + m.name + " is required and must be specified"
		cause := metav1.StatusCause{Type: metav1.CauseTypeFieldValueRequired, Field: m.field(), Message: "Required value: " + detail}
		causes = append(causes, cause)
		messages = append(messages, m.field()+": "+cause.Message)
	}

	detail := strings.Join(messages, ", ")
	if len(messages) > 1 {
		detail = "[" + detail + "]"
	}

	message := "Template.template.openshift.io " + strconv.Quote(name) + " is invalid: " + detail
	k8sstatus.WriteInvalid(w, "Template", name, message, causes)
}

// templateRefRe matches a whole-string ${{PARAM}} reference.
var templateRefRe = regexp.MustCompile(`^\$\{\{([A-Za-z0-9_]+)\}\}$`)

// substituteTemplateObjects replaces ${PARAM} and ${{PARAM}} references in each
// object by walking the decoded tree, never the marshaled text, so a parameter
// value holding quotes, backslashes or JSON can neither break the document nor
// add fields. A string that is exactly ${{PARAM}} becomes the value parsed as
// JSON (a number, bool, list...), which is the point of the double-brace form;
// every other reference is replaced inside the string as text.
func substituteTemplateObjects(objs []any, values map[string]string) ([]any, error) {
	out := make([]any, 0, len(objs))

	for _, obj := range objs {
		v, err := substituteTemplateValue(obj, values)
		if err != nil {
			return nil, err
		}

		out = append(out, v)
	}

	return out, nil
}

func substituteTemplateValue(v any, values map[string]string) (any, error) {
	switch t := v.(type) {
	case string:
		return substituteTemplateString(t, values)
	case []any:
		out := make([]any, len(t))

		for i, e := range t {
			sub, err := substituteTemplateValue(e, values)
			if err != nil {
				return nil, err
			}

			out[i] = sub
		}

		return out, nil
	case map[string]any:
		out := make(map[string]any, len(t))

		for k, e := range t {
			sub, err := substituteTemplateValue(e, values)
			if err != nil {
				return nil, err
			}

			out[replaceTemplateText(k, values)] = sub
		}

		return out, nil
	default:
		return v, nil
	}
}

func substituteTemplateString(s string, values map[string]string) (any, error) {
	if m := templateRefRe.FindStringSubmatch(s); m != nil {
		if raw, ok := values[m[1]]; ok {
			var typed any
			if err := json.Unmarshal([]byte(raw), &typed); err != nil {
				return nil, fmt.Errorf("parameter %s is used as ${{%s}} but its value is not valid JSON: %w", m[1], m[1], err)
			}

			return typed, nil
		}
	}

	return replaceTemplateText(s, values), nil
}

// templateTextRefRe matches a ${PARAM} reference anywhere in a string. A
// ${{PARAM}} reference counts only as the whole string (templateRefRe); inside a
// longer string it is left as written, as in the OpenShift template processor.
var templateTextRefRe = regexp.MustCompile(`\$\{([A-Za-z0-9_]+)\}`)

// replaceTemplateText replaces ${PARAM} inside s as plain text in one pass over
// s, as oc process does: a substituted value is never scanned again, so a value
// that contains ${OTHER} stays literal, and a reference to an unknown parameter
// is left as written.
func replaceTemplateText(s string, values map[string]string) string {
	return templateTextRefRe.ReplaceAllStringFunc(s, func(ref string) string {
		name := templateTextRefRe.FindStringSubmatch(ref)[1]

		if value, ok := values[name]; ok {
			return value
		}

		return ref
	})
}

// stampTemplateLabels adds the template's top-level labels to every object's
// metadata.labels (a template label wins over an object's own on conflict), as
// `oc process` does.
func stampTemplateLabels(tmpl map[string]any, objs []any) {
	labels, _ := tmpl["labels"].(map[string]any)
	if len(labels) == 0 {
		return
	}

	for _, o := range objs {
		obj, ok := o.(map[string]any)
		if !ok {
			continue
		}

		meta, _ := obj["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			obj["metadata"] = meta
		}

		own, _ := meta["labels"].(map[string]any)
		if own == nil {
			own = map[string]any{}
			meta["labels"] = own
		}

		maps.Copy(own, labels)
	}
}

// genFromExpression expands an OpenShift parameter `from` pseudo-regex — a
// sequence of literal characters and [class]{count} segments (e.g.
// "[a-z0-9]{16}" or "[\\w]{12}") — into a random string. Unsupported constructs degrade to
// their literal characters.
func genFromExpression(from string) string {
	var b strings.Builder

	runes := []rune(from)
	for i := 0; i < len(runes); {
		if runes[i] != '[' {
			b.WriteRune(runes[i])

			i++

			continue
		}

		closeIdx := indexRune(runes, ']', i+1)
		if closeIdx < 0 {
			b.WriteRune(runes[i])

			i++

			continue
		}

		charset := expandCharClass(runes[i+1 : closeIdx])

		count, next := parseCount(runes, closeIdx+1)
		if count == 0 {
			count = 1
		}

		b.WriteString(genRandomString(charset, count))

		i = next
	}

	return b.String()
}

// Character sets of the OpenShift expression generator's escapes.
const (
	genAlphabet = "abcdefghijklmnopqrstuvwxyz"
	genUpper    = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	genNumerals = "0123456789"
	genSymbols  = `~!@#$%^&*()-_+={}[]\|<,>.?/"';:` + "`"
)

// charClassEscapes are the escapes a class may use, as in the OpenShift
// generator: \w word characters, \d digits, \a letters and digits, \A symbols.
//
//nolint:gochecknoglobals // read-only lookup table, not mutable state
var charClassEscapes = map[rune]string{
	'w': genAlphabet + genUpper + genNumerals + "_",
	'd': genNumerals,
	'a': genAlphabet + genUpper + genNumerals,
	'A': genSymbols,
}

// maxCharClassSize caps how many characters one class expands to. A template is
// caller input, so a few wide ranges (a whole Unicode plane) would otherwise
// take seconds of CPU and a lot of memory.
const maxCharClassSize = 4096

// expandCharClass expands a character class body ("a-z0-9", "\w", "α-ω") into
// the characters it matches, at most maxCharClassSize of them.
func expandCharClass(body []rune) []rune {
	out := make([]rune, 0, len(body))

	for i := 0; i < len(body) && len(out) < maxCharClassSize; {
		switch {
		case body[i] == '\\' && i+1 < len(body):
			out = appendEscape(out, body[i+1])
			i += 2
		case i+2 < len(body) && body[i+1] == '-':
			out = appendRange(out, body[i], body[i+2])
			i += 3
		default:
			out = append(out, body[i])
			i++
		}
	}

	if len(out) > maxCharClassSize {
		out = out[:maxCharClassSize]
	}

	if len(out) == 0 {
		return []rune(genAlphabet + genNumerals)
	}

	return out
}

// maxGeneratedCount caps one {n} quantifier in a generate:"expression"
// parameter. A template is caller input, so an uncapped {999999999} would make
// genRandomString allocate without bound. Real generated values (passwords,
// secrets) are a few dozen characters.
const maxGeneratedCount = 1024

// parseCount reads a {n} quantifier starting at i, returning the count and the
// index past the '}'. Without a quantifier it returns (1, i). A count above
// maxGeneratedCount is clamped to it.
func parseCount(runes []rune, i int) (count, next int) {
	if i >= len(runes) || runes[i] != '{' {
		return 1, i
	}

	closeIdx := indexRune(runes, '}', i+1)
	if closeIdx < 0 {
		return 1, i
	}

	n := 0

	for _, c := range runes[i+1 : closeIdx] {
		if c < '0' || c > '9' {
			return 1, i
		}

		n = n*10 + int(c-'0')
		if n > maxGeneratedCount {
			n = maxGeneratedCount
		}
	}

	return n, closeIdx + 1
}

func indexRune(runes []rune, target rune, from int) int {
	for i := from; i < len(runes); i++ {
		if runes[i] == target {
			return i
		}
	}

	return -1
}

// appendEscape appends the characters of a class escape (\\w, \\d, \\a, \\A);
// any other escaped character stands for itself.
func appendEscape(out []rune, c rune) []rune {
	if set, ok := charClassEscapes[c]; ok {
		return append(out, []rune(set)...)
	}

	return append(out, c)
}

// appendRange appends lo..hi, stopping at maxCharClassSize characters.
func appendRange(out []rune, lo, hi rune) []rune {
	for c := lo; c <= hi && len(out) < maxCharClassSize; c++ {
		out = append(out, c)
	}

	return out
}

// genRandomString returns n characters drawn uniformly from charset. It picks
// whole runes, so a non-ASCII class gives valid UTF-8.
func genRandomString(charset []rune, n int) string {
	if len(charset) == 0 || n <= 0 {
		return ""
	}

	var b strings.Builder

	limit := big.NewInt(int64(len(charset)))
	for range n {
		idx, err := rand.Int(rand.Reader, limit)
		if err != nil {
			idx = big.NewInt(0)
		}

		b.WriteRune(charset[idx.Int64()])
	}

	return b.String()
}
