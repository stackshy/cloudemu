package gcs

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	paramMatchGlob = "matchGlob"

	// globDelimiter is the only delimiter matchGlob works with.
	globDelimiter = "/"
	// maxGlobBytes is the longest matchGlob, in UTF-8 bytes.
	maxGlobBytes = 1024
)

// listFilter selects the objects and common prefixes of an objects.list
// request, by the rules of
// https://cloud.google.com/storage/docs/json_api/v1/objects/list.
type listFilter struct {
	opts *driver.ListOptions
	// glob is the compiled matchGlob, nil when the request has none.
	glob *regexp.Regexp
}

func newListFilter(opts *driver.ListOptions) (*listFilter, error) {
	f := &listFilter{opts: opts}

	if opts.MatchGlob == "" {
		return f, nil
	}

	if len(opts.MatchGlob) > maxGlobBytes || !utf8.ValidString(opts.MatchGlob) {
		return nil, invalidGlob("it must be valid UTF-8 of at most 1024 bytes.")
	}

	if opts.Delimiter != "" && opts.Delimiter != globDelimiter {
		return nil, invalidGlob("with matchGlob the delimiter must be '/', got '" + opts.Delimiter + "'.")
	}

	glob, err := compileGlob(opts.MatchGlob)
	if err != nil {
		return nil, err
	}

	f.glob = glob

	return f, nil
}

// match reports whether the object named key is listed as an item, and adds the
// common prefixes it stands for to prefixes.
func (f *listFilter) match(key string, prefixes map[string]struct{}) bool {
	o := f.opts

	if !strings.HasPrefix(key, o.Prefix) || key < o.StartOffset || (o.EndOffset != "" && key >= o.EndOffset) {
		return false
	}

	if o.Delimiter == "" {
		return f.globMatches(key)
	}

	rest := key[len(o.Prefix):]

	idx := strings.Index(rest, o.Delimiter)
	if idx < 0 {
		return f.globMatches(key)
	}

	if f.glob != nil {
		return f.matchFolded(key, prefixes)
	}

	end := idx + len(o.Delimiter)
	prefixes[o.Prefix+rest[:end]] = struct{}{}

	return end == len(rest) && f.trailingIncluded(key)
}

// matchFolded applies the glob to an object whose name contains the delimiter:
// both the object and each of its prefixes are listed when the glob matches
// them, at any depth.
func (f *listFilter) matchFolded(key string, prefixes map[string]struct{}) bool {
	for i := len(f.opts.Prefix); i < len(key); i++ {
		if p := key[:i+1]; key[i] == globDelimiter[0] && f.globMatches(p) {
			prefixes[p] = struct{}{}
		}
	}

	if strings.HasSuffix(key, globDelimiter) && !f.trailingIncluded(key) {
		return false
	}

	return f.globMatches(key)
}

// trailingIncluded reports whether an object ending in the delimiter is listed
// as an item too: includeTrailingDelimiter asks for the names that end in
// exactly one.
func (f *listFilter) trailingIncluded(key string) bool {
	return f.opts.IncludeTrailingDelimiter && !strings.HasSuffix(key, f.opts.Delimiter+f.opts.Delimiter)
}

func (f *listFilter) globMatches(name string) bool {
	return f.glob == nil || f.glob.MatchString(name)
}

func invalidGlob(reason string) error {
	return &driver.GCSInvalidParameterError{Name: paramMatchGlob, Reason: reason}
}
