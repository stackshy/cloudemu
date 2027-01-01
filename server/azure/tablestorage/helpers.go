package tablestorage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	driver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
)

var errTrailingJSON = errors.New("unexpected trailing JSON value")

const (
	odataTypeSuffix = "@odata.type"
	edmDouble       = "Edm.Double"
)

// tableNameFromDelete extracts "name" from a "Tables('name')" path.
func tableNameFromDelete(path string) string {
	open := strings.IndexByte(path, '(')
	closeIdx := strings.LastIndexByte(path, ')')

	if open < 0 || closeIdx < 0 || closeIdx <= open {
		return ""
	}

	inner := path[open+1 : closeIdx]

	return strings.Trim(inner, "'")
}

// splitEntityPath splits "table(predicate)" into ("table", "predicate", true).
// A bare "table" with no parentheses returns ok=false.
func splitEntityPath(path string) (table, predicate string, ok bool) {
	open := strings.IndexByte(path, '(')
	if open < 0 {
		return "", "", false
	}

	closeIdx := strings.LastIndexByte(path, ')')
	if closeIdx < 0 || closeIdx <= open {
		return "", "", false
	}

	return path[:open], path[open+1 : closeIdx], true
}

// parseKeyPredicate parses "PartitionKey='p',RowKey='r'" into ("p", "r"). The
// two clauses may appear in either order, but a single-entity key predicate
// must name BOTH keys: a malformed clause, an unknown key, or a missing key
// makes it invalid (ok=false → 400 InvalidInput) rather than a partial key that
// then reports the entity as not-found (404).
func parseKeyPredicate(predicate string) (partitionKey, rowKey string, ok bool) {
	var havePK, haveRK bool

	for _, clause := range splitTopLevel(predicate) {
		key, val, found := strings.Cut(clause, "=")
		if !found {
			return "", "", false
		}

		key = strings.TrimSpace(key)
		val = unquote(strings.TrimSpace(val))

		switch key {
		case "PartitionKey":
			partitionKey, havePK = val, true
		case "RowKey":
			rowKey, haveRK = val, true
		default:
			return "", "", false
		}
	}

	if !havePK || !haveRK {
		return "", "", false
	}

	return partitionKey, rowKey, true
}

// splitTopLevel splits on commas that are not inside single-quoted strings, so
// a key value containing a comma survives.
func splitTopLevel(s string) []string {
	var (
		parts   []string
		start   int
		inQuote bool
	)

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			inQuote = !inQuote
		case ',':
			if !inQuote {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}

	parts = append(parts, s[start:])

	return parts
}

// unquote strips surrounding single quotes and unescapes doubled quotes, which
// is how OData escapes a literal apostrophe.
func unquote(s string) string {
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		s = s[1 : len(s)-1]
	}

	return strings.ReplaceAll(s, "''", "'")
}

// entityToJSON copies an entity's properties into a fresh JSON map. The
// PartitionKey/RowKey and user properties round-trip verbatim, except an
// Edm.Int64 (stored as a native int64) is rendered as a JSON string and an
// Edm.Double keeps a decimal point, which is how Table Storage distinguishes
// those types on the wire.
func entityToJSON(e driver.Entity) map[string]any {
	out := make(map[string]any, len(e)+1)
	for k, v := range e {
		if n, ok := v.(int64); ok {
			out[k] = strconv.FormatInt(n, 10)
			continue
		}

		if n, ok := v.(float64); ok {
			out[k] = json.Number(formatDouble(n))
			continue
		}

		out[k] = v
	}

	return out
}

// formatDouble renders a finite float with a decimal point. strconv's shortest
// representation drops ".0" from whole values, which would make Edm.Double
// indistinguishable from Edm.Int32 in a Table Storage response.
func formatDouble(n float64) string {
	s := strconv.FormatFloat(n, 'g', -1, 64)
	if strings.ContainsRune(s, '.') {
		return s
	}

	if i := strings.IndexAny(s, "eE"); i >= 0 {
		return s[:i] + ".0" + s[i:]
	}

	return s + ".0"
}

// decodeEntityJSON decodes an entity while retaining enough numeric detail to
// distinguish an integer literal from a Double literal. encoding/json's default
// float64 representation erases that distinction before the provider sees it.
func decodeEntityJSON(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var ent map[string]any
	if err := dec.Decode(&ent); err != nil {
		return nil, err
	}

	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return nil, errTrailingJSON
		}

		return nil, err
	}

	for k, v := range ent {
		if n, ok := v.(json.Number); ok {
			edmType, _ := ent[k+odataTypeSuffix].(string)

			normalized, err := normalizeJSONNumber(n, edmType)
			if err != nil {
				return nil, fmt.Errorf("property %q: %w", k, err)
			}

			ent[k] = normalized

			continue
		}

		path, err := validateNestedJSONNumbers(v, nil)
		if err != nil {
			return nil, fmt.Errorf("property %q: %s: %w", k, strings.Join(path, "."), err)
		}
	}

	return ent, nil
}

func validateNestedJSONNumbers(v any, path []string) ([]string, error) {
	switch value := v.(type) {
	case json.Number:
		_, err := strconv.ParseFloat(value.String(), 64)

		return path, err
	case map[string]any:
		for k, child := range value {
			if invalid, err := validateNestedJSONNumbers(child, append(path, k)); err != nil {
				return invalid, err
			}
		}
	case []any:
		for i, child := range value {
			if invalid, err := validateNestedJSONNumbers(child, append(path, "["+strconv.Itoa(i)+"]")); err != nil {
				return invalid, err
			}
		}
	}

	return nil, nil
}

func normalizeJSONNumber(n json.Number, edmType string) (any, error) {
	s := n.String()
	if edmType != edmDouble && !strings.ContainsAny(s, ".eE") {
		if i, err := strconv.ParseInt(s, 10, 32); err == nil {
			return int32(i), nil
		}
	}

	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, err
	}

	return f, nil
}

// atoiDefault parses s as an int, returning def when s is empty or invalid.
func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}

	if n, err := strconv.Atoi(s); err == nil {
		return n
	}

	return def
}

func scheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}

	return "http"
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		return err
	}

	return json.Unmarshal(data, v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeJSON+";odata=minimalmetadata;streaming=true;charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
