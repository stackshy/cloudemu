package gcs

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// ListObjects lists the live objects of a bucket, one page at a time.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjects(ctx context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	opts.IncludeACLs = listsACLs(bkt, &opts)

	res, err := listPage(bkt.objects, &opts)
	if err != nil {
		return nil, err
	}

	m.emitMetric(ctx, "api/request_count", 1, map[string]string{dimBucketName: bucket})

	return res, nil
}

// listPage returns one page of live objects and common prefixes in name
// order. Both count toward maxResults. The page token holds the last item of
// the page, so an object added or deleted between pages does not shift the
// next one.
func listPage(objects pagination.Ranger[*gcsObject], opts *driver.ListOptions) (*driver.ListResult, error) {
	if opts.MatchGlob != "" || opts.IncludeTrailingDelimiter || opts.StartOffset != "" || opts.EndOffset != "" {
		return listGenerations(objects, opts, func(n pagination.Name[*gcsObject]) []*gcsObject { return []*gcsObject{n.Value} })
	}

	after, err := pagination.DecodeKey(opts.PageToken)
	if err != nil {
		return nil, badPageToken(err)
	}

	page := pagination.PageNames(objects,
		pagination.Names{Prefix: opts.Prefix, Delimiter: opts.Delimiter, After: after}, pageLimit(opts))
	res := &driver.ListResult{CommonPrefixes: page.Prefixes}

	for _, obj := range page.Items {
		res.Objects = append(res.Objects, listedInfo(obj, opts.IncludeACLs))
	}

	if page.Next != "" {
		res.IsTruncated = true
		res.NextPageToken = pagination.EncodeKey(page.Last)
	}

	return res, nil
}

// listsACLs reports whether a listing of bkt carries ACLs: asked for, and not
// switched off by uniform bucket-level access.
func listsACLs(bkt *bucketMeta, opts *driver.ListOptions) bool {
	return opts.IncludeACLs && !bkt.settings.Load().ublaEnabled
}

// listedInfo describes one listed revision, with its own ACL when withACL is
// set.
func listedInfo(o *gcsObject, withACL bool) driver.ObjectInfo {
	info := toInfo(o)
	if withACL {
		// A slice of string fields cannot fail to encode.
		info.ACLJSON, _ = json.Marshal(cloneACL(o.ACL))
	}

	return info
}

func pageLimit(opts *driver.ListOptions) int {
	if opts.MaxKeys <= 0 {
		return gcsDefaultMaxKeys
	}

	return opts.MaxKeys
}

func badPageToken(err error) error {
	return cerrors.Newf(cerrors.InvalidArgument, "invalid page token: %v", err)
}

// ListObjectGenerations returns every generation (current + archived) of the
// objects matching opts, for a versions=true listing. It takes the record
// lock, so a generation on its way from live to noncurrent is listed exactly
// once.
//
//nolint:gocritic // hugeParam: interface method signature cannot be changed.
func (m *Mock) ListObjectGenerations(_ context.Context, bucket string, opts driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	opts.IncludeACLs = listsACLs(bkt, &opts)

	unlock := m.lockWrites(bkt.Name)
	defer unlock()

	names := pagination.MergedKeys[[]*gcsObject, *gcsObject]{A: bkt.versions, B: bkt.objects}

	return listGenerations(names, &opts, func(n pagination.Name[struct{}]) []*gcsObject {
		key := n.Key
		archived, _ := bkt.versions.Get(key)
		all := slices.Clone(archived)

		if cur, ok := bkt.objects.Get(key); ok {
			all = append(all, cur)
		}

		return all
	})
}

// ListSoftDeletedGCS lists the bucket's soft-deleted generations.
func (m *Mock) ListSoftDeletedGCS(ctx context.Context, bucket string, opts *driver.ListOptions) (*driver.ListResult, error) {
	bkt, ok := m.buckets.Get(bucket)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "bucket %q not found", bucket)
	}

	unlock := m.lockWrites(bkt.Name)
	gone := m.purgeExpired(bkt)

	unlock()

	storageengine.Retire(ctx, m.opts.StorageEngine, gone...)

	listed := *opts
	listed.IncludeACLs = listsACLs(bkt, opts)

	return listGenerations(bkt.softDeleted, &listed, func(n pagination.Name[[]*gcsObject]) []*gcsObject {
		return slices.Clone(n.Value)
	})
}

// listGenerations returns one page of the generations of the objects in
// names, ordered by name and generation. generations returns a copy of those
// of one name.
func listGenerations[V any](
	names pagination.Ranger[V], opts *driver.ListOptions, generations func(pagination.Name[V]) []*gcsObject,
) (*driver.ListResult, error) {
	name, after, err := decodePosition(opts.PageToken)
	if err != nil {
		return nil, err
	}

	filter, err := newListFilter(opts)
	if err != nil {
		return nil, err
	}

	res, limit, last := &driver.ListResult{}, pageLimit(opts), ""

	room := func(position string) bool {
		if len(res.Objects)+len(res.CommonPrefixes) == limit {
			res.IsTruncated, res.NextPageToken = true, pagination.EncodeKey(last)

			return false
		}

		last = position

		return true
	}

	walkFilteredNames(names, filter, name, func(prefix string) bool {
		if !room(commonPrefixPosition + prefix) {
			return false
		}

		res.CommonPrefixes = append(res.CommonPrefixes, prefix)

		return true
	}, func(n pagination.Name[V]) bool {
		all := generations(n)
		slices.SortFunc(all, func(a, b *gcsObject) int { return cmp.Compare(a.Generation, b.Generation) })

		for _, o := range all {
			generation := pagination.IntPosition(o.Generation)
			if n.Key == name && generation <= after {
				continue
			}

			if !room(generation + n.Key) {
				return false
			}

			res.Objects = append(res.Objects, listedInfo(o, opts.IncludeACLs))
		}

		return true
	})

	return res, nil
}

// commonPrefixPosition stands for the generation of a common prefix in a page
// token; no generation is 0.
var commonPrefixPosition = pagination.IntPosition(0) //nolint:gochecknoglobals // a constant

// decodePosition splits the token of a generation listing into the last name
// of the page before and the position of its generation.
func decodePosition(token string) (name, generation string, err error) {
	raw, err := pagination.DecodeKey(token)
	if err != nil {
		return "", "", badPageToken(err)
	}

	if raw == "" {
		return "", "", nil
	}

	n := len(commonPrefixPosition)
	if len(raw) <= n {
		return "", "", badPageToken(cerrors.New(cerrors.InvalidArgument, "it names no object"))
	}

	return raw[n:], raw[:n], nil
}

const (
	paramMatchGlob = "matchGlob"

	// globDelimiter is the only delimiter matchGlob works with.
	globDelimiter = "/"
	// maxGlobBytes is the longest matchGlob, in UTF-8 bytes.
	maxGlobBytes = 1024
	// globWildcard is the glob token that also matches slashes.
	globWildcard = "**"
)

// The regular expressions of the glob wildcards.
const (
	globAny     = ".*"
	globSegment = "[^/]*"
	globOneChar = "[^/]"
	globAnyDirs = "(?:.*/)?"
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

// walkFilteredNames emits prefixes before the object of the same name. A
// page ending on a prefix can resume at that object. WalkNames skips whole
// subtrees unless a glob can match names inside them.
func walkFilteredNames[V any](names pagination.Ranger[V], f *listFilter, from string,
	prefix func(string) bool, object func(pagination.Name[V]) bool) {
	o := f.opts
	sel := pagination.Names{Prefix: o.Prefix, From: max(from, o.StartOffset), Delimiter: o.Delimiter}

	if f.glob != nil {
		sel.Delimiter = ""
	}

	lastPrefix := from

	pagination.WalkNames(names, sel, func(n pagination.Name[V]) bool {
		switch {
		case o.EndOffset != "" && n.Key >= o.EndOffset:
			return false
		case n.CommonPrefix != "":
			more, item := f.commonPrefix(n.CommonPrefix, n.Key, lastPrefix, prefix)

			return more && (!item || object(n))
		}

		more, item := f.name(n.Key, &lastPrefix, prefix)

		return more && (!item || object(n))
	})
}

// commonPrefix emits the prefix of a subtree the walk skips. It reports whether
// to go on, and whether the name is also listed as an item.
func (f *listFilter) commonPrefix(dir, key, last string, emit func(string) bool) (more, item bool) {
	if dir > last && !emit(dir) {
		return false, false
	}

	return true, dir == key && f.trailingIncluded(key)
}

// name emits the prefixes a glob match has above key. It reports whether to go
// on, and whether key is listed as an item.
func (f *listFilter) name(key string, last *string, emit func(string) bool) (more, item bool) {
	if f.opts.Delimiter != "" && f.glob != nil {
		if !f.walkPrefixes(key, last, emit) {
			return false, false
		}

		// A delimiter that is part of the prefix does not count.
		rest := strings.TrimPrefix(key, f.opts.Prefix)
		if strings.HasSuffix(rest, f.opts.Delimiter) && !f.trailingIncluded(key) {
			return true, false
		}
	}

	return true, f.globMatches(key)
}

// walkPrefixes emits each matching directory once, including nested matches.
func (f *listFilter) walkPrefixes(key string, last *string, emit func(string) bool) bool {
	for i := len(f.opts.Prefix); i < len(key); i++ {
		p := key[:i+1]
		if key[i] != '/' || p <= *last || !f.globMatches(p) {
			continue
		}

		if !emit(p) {
			return false
		}

		*last = p
	}

	return true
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

// globCompiler translates a matchGlob pattern into a regular expression, by the
// syntax table of
// https://cloud.google.com/storage/docs/json_api/v1/objects/list#list-objects-and-prefixes-using-glob.
type globCompiler struct {
	in  []rune
	pos int
	// depth counts the open braces.
	depth int
	out   strings.Builder
}

// compileGlob compiles a pattern that must match a whole name.
func compileGlob(pattern string) (*regexp.Regexp, error) {
	c := &globCompiler{in: []rune(pattern)}
	c.out.WriteString(`(?s)\A(?:`)

	for c.pos < len(c.in) {
		if err := c.next(); err != nil {
			return nil, err
		}
	}

	if c.depth > 0 {
		return nil, invalidGlob("a '{' in '" + pattern + "' is not closed.")
	}

	c.out.WriteString(`)\z`)

	re, err := regexp.Compile(c.out.String())
	if err != nil {
		return nil, invalidGlob("'" + pattern + "' is not a valid glob pattern.")
	}

	return re, nil
}

// next translates the token at pos.
func (c *globCompiler) next() error {
	switch r := c.in[c.pos]; r {
	case '*':
		return c.star()
	case '[':
		return c.class()
	case '\\':
		return c.escaped()
	case '?':
		c.out.WriteString(globOneChar)
	case '{':
		c.depth++
		c.out.WriteString("(?:")
	default:
		if c.depth > 0 {
			return c.inBraces(r)
		}

		c.out.WriteString(regexp.QuoteMeta(string(r)))
	}

	c.pos++

	return nil
}

// inBraces translates a character that may have a meaning in a brace expansion.
func (c *globCompiler) inBraces(r rune) error {
	switch r {
	case '/':
		return errSlashInBraces()
	case '}':
		c.depth--
		c.out.WriteString(")")
	case ',':
		c.out.WriteString("|")
	default:
		c.out.WriteString(regexp.QuoteMeta(string(r)))
	}

	c.pos++

	return nil
}

// star translates "*", "**" and "**/". The last one also matches nothing at a
// directory boundary, so foo/**/bar matches foo/bar.
func (c *globCompiler) star() error {
	if !strings.HasPrefix(string(c.in[c.pos:]), globWildcard) {
		c.pos++
		c.out.WriteString(globSegment)

		return nil
	}

	if c.depth > 0 {
		return errSlashInBraces()
	}

	atBoundary := c.pos == 0 || c.in[c.pos-1] == '/'
	c.pos += len(globWildcard)

	if atBoundary && c.pos < len(c.in) && c.in[c.pos] == '/' {
		c.pos++
		c.out.WriteString(globAnyDirs)

		return nil
	}

	c.out.WriteString(globAny)

	return nil
}

// escaped translates a backslash and the character it makes literal.
func (c *globCompiler) escaped() error {
	c.pos++

	if c.pos == len(c.in) {
		return invalidGlob("a pattern cannot end in a single backslash.")
	}

	if c.in[c.pos] == '/' && c.depth > 0 {
		return errSlashInBraces()
	}

	c.pos++
	c.out.WriteString(regexp.QuoteMeta(string(c.in[c.pos-1])))

	return nil
}

// class translates a bracket expression: [abc], [a-z], [!abc] or [^abc].
func (c *globCompiler) class() error {
	c.classOpen()

	for first := true; c.pos < len(c.in); first = false {
		if c.in[c.pos] == ']' && !first {
			c.pos++
			c.out.WriteString("]")

			return nil
		}

		if err := c.classMember(); err != nil {
			return err
		}
	}

	return invalidGlob("a '[' in '" + string(c.in) + "' is not closed.")
}

// classOpen writes the opening bracket and its negation, if any.
func (c *globCompiler) classOpen() {
	c.pos++
	c.out.WriteString("[")

	if c.pos < len(c.in) && (c.in[c.pos] == '!' || c.in[c.pos] == '^') {
		c.pos++
		c.out.WriteString("^")
	}
}

// classMember translates one character of a bracket expression, escaped or not.
// Inside braces it cannot be '/'.
func (c *globCompiler) classMember() error {
	r := c.in[c.pos]
	c.pos++

	escaped := r == '\\' && c.pos < len(c.in)
	if escaped {
		r = c.in[c.pos]
		c.pos++
	}

	if r == '/' && c.depth > 0 {
		return errSlashInBraces()
	}

	// An unescaped "-" makes a range.
	if r == '-' && !escaped {
		c.out.WriteString("-")

		return nil
	}

	c.out.WriteString(classLiteral(r))

	return nil
}

// classLiteral quotes a character for use inside a bracket expression, where
// "-" is special too.
func classLiteral(r rune) string {
	if r == '-' {
		return `\-`
	}

	return regexp.QuoteMeta(string(r))
}

func errSlashInBraces() error {
	return invalidGlob("a brace expansion ({}) cannot contain '/' or '**'.")
}
