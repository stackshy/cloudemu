package armtemplate

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
)

func addStrings(t map[string]fn) {
	t["concat"] = eager("concat", 1, varargs, fnConcat)
	t["format"] = eager("format", 1, varargs, fnFormat)
	t["tolower"] = eager("toLower", 1, 1, func(_ *Context, a []any) (any, error) { return strings.ToLower(toStr(a[0])), nil })
	t["toupper"] = eager("toUpper", 1, 1, func(_ *Context, a []any) (any, error) { return strings.ToUpper(toStr(a[0])), nil })
	t["trim"] = eager("trim", 1, 1, func(_ *Context, a []any) (any, error) { return strings.TrimSpace(toStr(a[0])), nil })
	t["string"] = eager("string", 1, 1, func(_ *Context, a []any) (any, error) { return toStr(a[0]), nil })
	t["replace"] = eager("replace", triple, triple, func(_ *Context, a []any) (any, error) {
		return strings.ReplaceAll(toStr(a[0]), toStr(a[1]), toStr(a[pair])), nil
	})
	t["split"] = eager("split", pair, pair, fnSplit)
	t["join"] = eager("join", pair, pair, fnJoin)
	t["substring"] = eager("substring", pair, triple, fnSubstring)
	t["startswith"] = eager("startsWith", pair, pair, func(_ *Context, a []any) (any, error) {
		return strings.HasPrefix(strings.ToLower(toStr(a[0])), strings.ToLower(toStr(a[1]))), nil
	})
	t["endswith"] = eager("endsWith", pair, pair, func(_ *Context, a []any) (any, error) {
		return strings.HasSuffix(strings.ToLower(toStr(a[0])), strings.ToLower(toStr(a[1]))), nil
	})
	t["indexof"] = eager("indexOf", pair, pair, func(_ *Context, a []any) (any, error) {
		return int64(strings.Index(strings.ToLower(toStr(a[0])), strings.ToLower(toStr(a[1])))), nil
	})
	t["lastindexof"] = eager("lastIndexOf", pair, pair, func(_ *Context, a []any) (any, error) {
		return int64(strings.LastIndex(strings.ToLower(toStr(a[0])), strings.ToLower(toStr(a[1])))), nil
	})
	t["padleft"] = eager("padLeft", pair, triple, fnPadLeft)
	t["base64"] = eager("base64", 1, 1, func(_ *Context, a []any) (any, error) {
		return base64.StdEncoding.EncodeToString([]byte(toStr(a[0]))), nil
	})
	t["base64tostring"] = eager("base64ToString", 1, 1, func(_ *Context, a []any) (any, error) {
		b, err := base64.StdEncoding.DecodeString(toStr(a[0]))
		if err != nil {
			return nil, fnError("base64ToString", "the value is not valid base64")
		}

		return string(b), nil
	})
	t["json"] = eager("json", 1, 1, func(_ *Context, a []any) (any, error) {
		v, err := decodeJSON([]byte(toStr(a[0])))
		if err != nil {
			return nil, fnError("json", "the value is not valid JSON")
		}

		return v, nil
	})
}

func fnConcat(_ *Context, a []any) (any, error) {
	if _, isArray := a[0].([]any); isArray {
		var out []any

		for _, v := range a {
			arr, ok := v.([]any)
			if !ok {
				return nil, fnError("concat", "all arguments must be arrays when the first is an array")
			}

			out = append(out, arr...)
		}

		return out, nil
	}

	var b strings.Builder

	for _, v := range a {
		b.WriteString(toStr(v))
	}

	return b.String(), nil
}

// fnFormat implements format('{0}-{1:D2}', ...): numbered placeholders with
// an optional D<n> zero-pad specifier, and doubled braces for literals.
func fnFormat(_ *Context, a []any) (any, error) {
	f := toStr(a[0])
	args := a[1:]

	var b strings.Builder

	for i := 0; i < len(f); i++ {
		switch {
		case isDoubled(f, i, '{'):
			b.WriteByte('{')

			i++
		case isDoubled(f, i, '}'):
			b.WriteByte('}')

			i++
		case f[i] == '{':
			end := strings.IndexByte(f[i:], '}')
			if end < 0 {
				return nil, fnError("format", "the format string has an unclosed '{'")
			}

			s, err := formatPlaceholder(f[i+1:i+end], args)
			if err != nil {
				return nil, err
			}

			b.WriteString(s)

			i += end
		default:
			b.WriteByte(f[i])
		}
	}

	return b.String(), nil
}

// isDoubled reports whether f has the brace c twice in a row at i.
func isDoubled(f string, i int, c byte) bool {
	return f[i] == c && i+1 < len(f) && f[i+1] == c
}

func formatPlaceholder(spec string, args []any) (string, error) {
	idxStr, layout, _ := strings.Cut(spec, ":")

	idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
	if err != nil || idx < 0 || idx >= len(args) {
		return "", fnError("format", "the placeholder {"+spec+"} has no matching argument")
	}

	v := args[idx]

	if strings.HasPrefix(layout, "D") || strings.HasPrefix(layout, "d") {
		width, werr := strconv.Atoi(layout[1:])
		if i, ok := v.(int64); ok && werr == nil {
			return fmt.Sprintf("%0*d", width, i), nil
		}
	}

	return toStr(v), nil
}

func fnSplit(_ *Context, a []any) (any, error) {
	seps := []string{toStr(a[1])}

	if arr, ok := a[1].([]any); ok {
		seps = seps[:0]
		for _, s := range arr {
			seps = append(seps, toStr(s))
		}
	}

	parts := []string{toStr(a[0])}

	for _, sep := range seps {
		if sep == "" {
			continue
		}

		next := make([]string, 0, len(parts))
		for _, p := range parts {
			next = append(next, strings.Split(p, sep)...)
		}

		parts = next
	}

	out := make([]any, len(parts))
	for i, p := range parts {
		out[i] = p
	}

	return out, nil
}

func fnJoin(_ *Context, a []any) (any, error) {
	arr, ok := a[1].([]any)
	if !ok {
		return nil, fnError("join", "the second argument must be an array")
	}

	parts := make([]string, len(arr))
	for i, v := range arr {
		parts[i] = toStr(v)
	}

	return strings.Join(parts, toStr(a[0])), nil
}

func fnSubstring(_ *Context, a []any) (any, error) {
	s := toStr(a[0])

	start, err := toInt("substring", a[1])
	if err != nil {
		return nil, err
	}

	end := int64(len(s))

	if len(a) == triple {
		n, nerr := toInt("substring", a[pair])
		if nerr != nil {
			return nil, nerr
		}

		end = start + n
	}

	if start < 0 || start > int64(len(s)) || end < start || end > int64(len(s)) {
		return nil, fnError("substring", "the index and length are out of range for the string")
	}

	return s[start:end], nil
}

func fnPadLeft(_ *Context, a []any) (any, error) {
	s := toStr(a[0])

	width, err := toInt("padLeft", a[1])
	if err != nil {
		return nil, err
	}

	pad := " "
	if len(a) == triple {
		pad = toStr(a[pair])
	}

	if pad == "" {
		return s, nil
	}

	for int64(len(s)) < width {
		s = pad + s
	}

	return s, nil
}
