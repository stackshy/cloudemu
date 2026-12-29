package servetest

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/k8spki"
)

// maxShown bounds a value quoted in a Contains difference.
const maxShown = 80

// Contains lists where got lacks a key path of want or holds another JSON
// type or value there, each as "<path>: <what>". Objects in got may carry
// extra keys. Arrays match in any order: each element of want needs its own
// element of got that contains it. Paths are JSON pointers.
func Contains(want, got []byte) []string {
	w, err := decodeJSON(want)
	if err != nil {
		return []string{"want: " + err.Error()}
	}

	g, err := decodeJSON(got)
	if err != nil {
		return []string{"got: " + err.Error()}
	}

	var diffs []string

	contains("", w, g, &diffs)

	return diffs
}

func decodeJSON(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()

	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}

	return v, nil
}

func contains(path string, w, g any, diffs *[]string) {
	if jsonType(w) != jsonType(g) {
		*diffs = append(*diffs, fmt.Sprintf("%s: %s %s, want %s %s", pathOrRoot(path), jsonType(g), shown(g), jsonType(w), shown(w)))

		return
	}

	switch wv := w.(type) {
	case map[string]any:
		containsObject(path, wv, g.(map[string]any), diffs)
	case []any:
		containsArray(path, wv, g.([]any), diffs)
	default:
		if !reflect.DeepEqual(w, g) {
			*diffs = append(*diffs, fmt.Sprintf("%s: %s, want %s", pathOrRoot(path), shown(g), shown(w)))
		}
	}
}

func containsObject(path string, w, g map[string]any, diffs *[]string) {
	keys := make([]string, 0, len(w))
	for k := range w {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	for _, k := range keys {
		p := path + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(k)

		gv, ok := g[k]
		if !ok {
			*diffs = append(*diffs, p+": missing")

			continue
		}

		contains(p, w[k], gv, diffs)
	}
}

func containsArray(path string, w, g []any, diffs *[]string) {
	used := make([]bool, len(g))

	for i, e := range w {
		if j := matchElement(e, g, used, i); j >= 0 {
			used[j] = true

			continue
		}

		p := path + "/" + strconv.Itoa(i)
		if i < len(g) {
			contains(p, e, g[i], diffs)
		} else {
			*diffs = append(*diffs, p+": missing")
		}
	}
}

// matchElement returns the index of an unused element of g that contains e,
// trying index hint first, or -1.
func matchElement(e any, g []any, used []bool, hint int) int {
	if hint < len(g) && !used[hint] && holds(e, g[hint]) {
		return hint
	}

	for j := range g {
		if !used[j] && holds(e, g[j]) {
			return j
		}
	}

	return -1
}

func holds(w, g any) bool {
	var d []string

	contains("", w, g, &d)

	return len(d) == 0
}

func jsonType(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "bool"
	default:
		return "null"
	}
}

func shown(v any) string {
	b, _ := json.Marshal(v)
	if len(b) > maxShown {
		return string(b[:maxShown]) + "..."
	}

	return string(b)
}

func pathOrRoot(p string) string {
	if p == "" {
		return "/"
	}

	return p
}

// KeyPaths lists every key path of a JSON document with its JSON type, one
// "<path> <type>" per path, sorted and unique: the layout of a snapshot
// without its values. Array elements are "[]". A field name stays; any other
// key (an id, a name, an ARN) is "*", so two exports of the same rows give the
// same list. A field name has only letters. A random id can have only letters
// too, but then all of one case, so a key of one case also has to be a word of
// the repository's Go source.
func KeyPaths(b []byte) ([]string, error) {
	v, err := decodeJSON(b)
	if err != nil {
		return nil, err
	}

	fields := map[string]bool{}

	collectFieldNames(v, fields)

	if err := markSourceWords(fields); err != nil {
		return nil, err
	}

	set := map[string]bool{}

	keyPaths("", v, fields, set)

	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}

	slices.Sort(out)

	return out, nil
}

func keyPaths(path string, v any, fields, set map[string]bool) {
	set[pathOrRoot(path)+" "+jsonType(v)] = true

	switch vv := v.(type) {
	case map[string]any:
		for k, e := range vv {
			if !fields[k] {
				k = "*"
			}

			keyPaths(path+"/"+k, e, fields, set)
		}
	case []any:
		for _, e := range vv {
			keyPaths(path+"/[]", e, fields, set)
		}
	}
}

// collectFieldNames adds every key of v made only of letters: true for a key
// that mixes cases, which is a field name, and false for a key of one case.
func collectFieldNames(v any, fields map[string]bool) {
	switch vv := v.(type) {
	case map[string]any:
		for k, e := range vv {
			if lettersOnly(k) {
				fields[k] = k != strings.ToLower(k) && k != strings.ToUpper(k)
			}

			collectFieldNames(e, fields)
		}
	case []any:
		for _, e := range vv {
			collectFieldNames(e, fields)
		}
	}
}

// markSourceWords sets each entry of words that a Go file of the repository
// has as a whole word.
func markSourceWords(words map[string]bool) error {
	root, err := RepoRoot()
	if err != nil {
		return err
	}

	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && path != root && strings.HasPrefix(d.Name(), "."):
			return filepath.SkipDir
		case d.IsDir() || filepath.Ext(path) != ".go":
			return nil
		}

		src, err := os.ReadFile(path) //nolint:gosec // a source file of the repository
		if err != nil {
			return err
		}

		markWords(src, words)

		return nil
	})
}

// markWords sets each entry of words that src has between two bytes that are
// neither a letter nor a digit.
func markWords(src []byte, words map[string]bool) {
	start := 0

	for i := 0; i <= len(src); i++ {
		if i < len(src) && (isLetter(src[i]) || src[i] >= '0' && src[i] <= '9') {
			continue
		}

		if found, wanted := words[string(src[start:i])]; wanted && !found {
			words[string(src[start:i])] = true
		}

		start = i + 1
	}
}

func lettersOnly(k string) bool {
	for i := range len(k) {
		if !isLetter(k[i]) {
			return false
		}
	}

	return k != ""
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// FreshClusterCA returns the saved state of a new Kubernetes cluster CA. The
// golden state holds no private key, so a test puts this in the place of its
// kubernetes/pki section before it restores the golden.
func FreshClusterCA(now time.Time) (json.RawMessage, error) {
	ca, err := k8spki.NewAuthority(now, rand.Reader)
	if err != nil {
		return nil, err
	}

	return json.Marshal(ca)
}

// ShiftTimes moves the times of a snapshot taken at from to to, so state that
// expires (an operation record, a token, a queued message) is as fresh as when
// the snapshot was taken. It moves RFC 3339 strings and epoch numbers in
// seconds or milliseconds by the same whole seconds, and leaves every time from
// more than a day before from alone: the zero time and fixed dates such as a
// build date.
func ShiftTimes(b []byte, from, to time.Time) ([]byte, error) {
	v, err := decodeJSON(b)
	if err != nil {
		return nil, err
	}

	s := timeShift{since: from.AddDate(0, 0, -1), until: from.AddDate(shiftYears, 0, 0), by: to.Sub(from).Truncate(time.Second)}

	return json.Marshal(s.value(v))
}

// shiftYears bounds how far after the snapshot a time may lie: past the
// longest term the state rows buy, and short of taking a large number for a
// time.
const shiftYears = 5

type timeShift struct {
	since, until time.Time
	by           time.Duration
}

func (s timeShift) value(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = s.value(e)
		}
	case []any:
		for i, e := range x {
			x[i] = s.value(e)
		}
	case string:
		return s.text(x)
	case json.Number:
		return s.epoch(x)
	}

	return v
}

func (s timeShift) covers(t time.Time) bool { return t.After(s.since) && t.Before(s.until) }

// text keeps the fraction and the zone as they are written: a whole-second
// shift does not change them.
func (s timeShift) text(v string) string {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || !s.covers(t) {
		return v
	}

	const seconds = "2006-01-02T15:04:05"

	return t.Add(s.by).Format(seconds) + v[len(seconds):]
}

func (s timeShift) epoch(n json.Number) json.Number {
	v, err := n.Int64()
	if err != nil {
		return n
	}

	switch {
	case s.covers(time.Unix(v, 0)):
		return json.Number(strconv.FormatInt(v+int64(s.by/time.Second), 10))
	case s.covers(time.UnixMilli(v)):
		return json.Number(strconv.FormatInt(v+s.by.Milliseconds(), 10))
	default:
		return n
	}
}
