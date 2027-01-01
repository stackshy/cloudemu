package persist

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// A bundle is one JSON document, written and read as a stream, in this order:
//
//	{"format":"cloudemu-snapshot","formatVersion":8,"meta":{...},"idCounter":42,
//	 "providers":{"aws":{"iam":{"state":{...},"bodies":["<sha256>"]}}},
//	 "bodies":{"<sha256>":"<base64>"},
//	 "end":{"segments":1,"bodies":1,"sha256":"..."}}
//
// "end" says what came before it, so a bundle that was cut short or damaged is
// refused. meta is the one part it does not cover.
const (
	keyFormat    = "format"
	keyVersion   = "formatVersion"
	keyMeta      = "meta"
	keyIDCounter = "idCounter"
	keyProviders = "providers"
	keyBodies    = "bodies"
	keyEnd       = "end"

	keyState = "state" // of a service

	// keySchema is in the documents of builds before format 6, in place of
	// format.
	keySchema = "schemaVersion"
)

// writeBuffer keeps the writes to a file or connection few.
const writeBuffer = 64 << 10

var (
	// ErrOlderBuild means the document was written by a build before format 6
	// (it carries schemaVersion instead of format). Start fails on it, so the
	// file is kept for the build that wrote it.
	ErrOlderBuild = errors.New("written by an older build")
	// ErrFormat means the document is not a cloudemu snapshot of FormatVersion.
	ErrFormat = errors.New("unsupported snapshot format")
	// ErrIncomplete means the bundle stops before its end marker.
	ErrIncomplete = errors.New("incomplete snapshot: it has no end marker")
	// ErrDamaged means the bundle is not what its end marker says.
	ErrDamaged = errors.New("damaged snapshot")

	errParse  = errors.New("parse snapshot")
	errStored = errors.New("the object bodies are in a storage engine: Freeze with Options.LoadStored to put them in a bundle")
)

// endMarker closes a bundle. SHA256 is over what tally adds up.
type endMarker struct {
	Segments int    `json:"segments"`
	Bodies   int    `json:"bodies"`
	SHA256   string `json:"sha256"`
}

// tally adds up what a bundle holds, in the order it is written.
type tally struct {
	segments, bodies int
	sum              hash.Hash
}

func newTally(idCounter uint64) *tally {
	t := &tally{sum: sha256.New()}
	fmt.Fprintf(t.sum, "%d\n", idCounter)

	return t
}

// segment adds the compact JSON state of a service.
func (t *tally) segment(service string, state []byte) {
	t.segments++
	fmt.Fprintf(t.sum, "%s %x\n", service, sha256.Sum256(state))
}

func (t *tally) body(digest string) {
	t.bodies++
	fmt.Fprintf(t.sum, "%s\n", digest)
}

func (t *tally) end() endMarker {
	return endMarker{Segments: t.segments, Bodies: t.bodies, SHA256: hex.EncodeToString(t.sum.Sum(nil))}
}

// WriteBundle writes f to w. It encodes one service at a time and copies no
// object body, and it can be called more than once. After an error what is in w
// has no end marker, so no reader takes it for a snapshot.
func (f *Frozen) WriteBundle(ctx context.Context, w io.Writer) error {
	b := &bundleWriter{w: bufio.NewWriterSize(w, writeBuffer), tally: newTally(f.idCounter)}

	b.raw("{")
	b.field(keyFormat, Format)
	b.field(keyVersion, FormatVersion)

	if f.Meta != nil {
		meta := *f.Meta
		meta.Providers = sortedKeys(f.providers)
		b.field(keyMeta, meta)
	}

	b.field(keyIDCounter, f.idCounter)

	bodies := snapshot.BodyTable{}
	if err := b.providers(ctx, f, bodies); err != nil {
		return err
	}

	b.key(keyBodies)
	b.raw("{")

	for _, digest := range sortedKeys(bodies) {
		b.body(digest, bodies[digest])
	}

	b.raw("}")
	b.field(keyEnd, b.tally.end())
	b.raw("}\n")

	return b.w.Flush()
}

// bundleWriter writes the parts of a bundle. An error of w stays in the
// bufio.Writer, which returns it from the last Flush.
type bundleWriter struct {
	w     *bufio.Writer
	tally *tally
	// more says the open object holds a member already.
	more bool
}

func (b *bundleWriter) raw(s string) {
	_, _ = b.w.WriteString(s)
	b.more = s != "{"
}

// key starts the next member of the open object.
func (b *bundleWriter) key(name string) {
	if b.more {
		b.raw(",")
	}

	quoted, _ := json.Marshal(name) // a string always encodes
	_, _ = b.w.Write(quoted)
	b.raw(":")
}

// field writes a member whose value always encodes.
func (b *bundleWriter) field(name string, value any) {
	b.key(name)

	raw, _ := json.Marshal(value) // strings and numbers only
	_, _ = b.w.Write(raw)
}

func (b *bundleWriter) providers(ctx context.Context, f *Frozen, bodies snapshot.BodyTable) error {
	b.key(keyProviders)
	b.raw("{")

	for _, provider := range sortedKeys(f.providers) {
		b.key(provider)
		b.raw("{")

		for _, name := range sortedKeys(f.providers[provider]) {
			service := path.Join(provider, name)

			seg, err := snapshot.Encode(ctx, f.providers[provider][name], bodies)
			if err != nil {
				return fmt.Errorf("encode %s: %w", service, err)
			}

			if len(seg.Stored) > 0 {
				return fmt.Errorf("encode %s: %w", service, errStored)
			}

			b.key(name)

			if err := b.segment(service, seg); err != nil {
				return fmt.Errorf("write %s: %w", service, err)
			}
		}

		b.raw("}")
	}

	b.raw("}")

	return nil
}

func (b *bundleWriter) segment(service string, seg snapshot.Segment) error {
	b.tally.segment(service, seg.State)
	b.raw("{")
	b.key(keyState)
	_, _ = b.w.Write(seg.State)

	if len(seg.Digests) > 0 {
		b.field(keyBodies, seg.Digests)
	}

	b.raw("}")

	// Stop at the first failed write: nobody reads the rest.
	return b.w.Flush()
}

func (b *bundleWriter) body(digest string, c *memstore.Chunk) {
	b.tally.body(digest)
	b.key(digest)
	b.raw(`"`)

	enc := base64.NewEncoder(base64.StdEncoding, b.w)
	_, _ = c.WriteTo(enc)
	_ = enc.Close()

	b.raw(`"`)
}

// ReadBundle reads the bundle in r into memory. It fails, with ErrOlderBuild,
// ErrFormat, ErrIncomplete, ErrDamaged or a parse error, unless r holds one
// whole bundle and nothing else.
func ReadBundle(r io.Reader) (*Capture, error) {
	c := &Capture{Providers: map[string]Segments{}, Bodies: snapshot.BodyTable{}}
	b := newBundleReader(r)

	b.onProvider = func(provider string) { c.Providers[provider] = Segments{} }
	b.onSegment = func(provider, service string, state json.RawMessage) { c.Providers[provider][service] = state }
	b.onBody = func(digest string, body *memstore.Chunk) { c.Bodies[digest] = body }

	if err := b.read(); err != nil {
		return nil, err
	}

	c.Meta, c.IDCounter = b.meta, b.idCounter

	return c, nil
}

// VerifyBundle reads all of r, keeps none of it and returns the meta of the
// bundle. It fails when ReadBundle would.
func VerifyBundle(r io.Reader) (Meta, error) {
	b := newBundleReader(r)
	err := b.read()

	return b.meta, err
}

// ReadBundleMeta returns the meta of the bundle in r and reads no further than
// that. A bundle without one has a zero Meta.
func ReadBundleMeta(r io.Reader) (Meta, error) {
	b := newBundleReader(r)
	b.headerOnly = true
	err := b.read()

	return b.meta, err
}

// RestoreBundle restores the bundle in r into targets, which must be freshly
// built, and returns its meta. Nothing is restored before the whole bundle was
// read and checked. See Apply for ensure and for what a failure leaves behind.
func RestoreBundle(ctx context.Context, r io.Reader, targets map[string]Services, ensure Ensure) (Meta, error) {
	c, err := ReadBundle(r)
	if err != nil {
		return Meta{}, err
	}

	return c.Meta, Apply(ctx, c, targets, ensure)
}

// bundleReader reads a bundle one segment and one body at a time.
type bundleReader struct {
	json *snapshot.JSONReader

	format    string
	version   int
	meta      Meta
	idCounter uint64
	tally     *tally
	digests   map[string]bool // of the bodies the segments name; true once read
	marked    bool            // the end marker was read and is right
	state     json.RawMessage // of the service being read
	scratch   []byte          // of the last value; it saves a new buffer for each

	headerOnly bool // stop after meta, or where meta would be
	onProvider func(provider string)
	onSegment  func(provider, service string, state json.RawMessage)
	onBody     func(digest string, body *memstore.Chunk)
}

func newBundleReader(r io.Reader) *bundleReader {
	return &bundleReader{
		json: snapshot.NewJSONReader(r), digests: map[string]bool{},
		onProvider: func(string) {},
		onSegment:  func(string, string, json.RawMessage) {},
		onBody:     func(string, *memstore.Chunk) {},
	}
}

// errHeaderRead ends a headerOnly read.
var errHeaderRead = errors.New("header read")

func (b *bundleReader) read() error {
	err := b.object(b.member)

	switch {
	case errors.Is(err, errHeaderRead):
		return nil
	case err != nil:
		return err
	case b.version == 0:
		return b.checkFormat()
	case b.headerOnly:
		return nil
	case !b.marked:
		return ErrIncomplete
	}

	if err := b.json.End(); err != nil {
		return fmt.Errorf("%w: data after the end", ErrDamaged)
	}

	return nil
}

// member reads one top-level member. The format comes first and the end marker
// last.
func (b *bundleReader) member(name string) error {
	if b.marked {
		return fmt.Errorf("%w: %q after the end marker", ErrDamaged, name)
	}

	switch name {
	case keySchema:
		var schema int
		if err := b.value(&schema); err != nil {
			return err
		}

		return fmt.Errorf("%w (schema %d); this build reads format %d", ErrOlderBuild, schema, FormatVersion)
	case keyFormat:
		return b.value(&b.format)
	case keyVersion:
		if err := b.value(&b.version); err != nil {
			return err
		}

		return b.checkFormat()
	}

	if err := b.checkFormat(); err != nil {
		return err
	}

	return b.content(name)
}

// content reads a member after the format.
func (b *bundleReader) content(name string) error {
	if name == keyMeta {
		if err := b.value(&b.meta); err != nil || !b.headerOnly {
			return err
		}
	}

	if b.headerOnly {
		return errHeaderRead
	}

	if name == keyIDCounter {
		return b.value(&b.idCounter)
	}

	if b.tally == nil {
		b.tally = newTally(b.idCounter)
	}

	switch name {
	case keyProviders:
		return b.object(b.provider)
	case keyBodies:
		return b.object(b.body)
	case keyEnd:
		return b.end()
	default:
		return fmt.Errorf("%w: unknown member %q", ErrDamaged, name)
	}
}

func (b *bundleReader) checkFormat() error {
	if b.format == Format && b.version == FormatVersion {
		return nil
	}

	return fmt.Errorf("%w: format %q version %d; this build reads %q version %d",
		ErrFormat, b.format, b.version, Format, FormatVersion)
}

func (b *bundleReader) provider(provider string) error {
	b.onProvider(provider)

	return b.object(func(name string) error {
		b.state = nil

		if err := b.object(b.segment); err != nil {
			return err
		}

		service := path.Join(provider, name)
		if len(b.state) == 0 {
			return fmt.Errorf("%w: %s has no state", ErrDamaged, service)
		}

		b.tally.segment(service, b.state)
		b.onSegment(provider, name, b.state)

		return nil
	})
}

// segment reads one member of a service. The end marker covers the state
// without white space, so a bundle someone formatted for reading still loads.
func (b *bundleReader) segment(name string) error {
	raw, err := b.raw()
	if err != nil {
		return err
	}

	switch name {
	case keyState:
		b.state = bytes.Clone(raw)
	case keyBodies:
		var digests []string
		if err := json.Unmarshal(raw, &digests); err != nil {
			return parseError(err)
		}

		for _, digest := range digests {
			b.digests[digest] = false
		}
	}

	return nil
}

func (b *bundleReader) body(digest string) error {
	var c memstore.Chunk
	if err := b.value(&c); err != nil {
		return err
	}

	if c.Digest() != digest {
		return fmt.Errorf("%w: body %s holds other bytes", ErrDamaged, digest)
	}

	b.tally.body(digest)
	b.digests[digest] = true
	b.onBody(digest, &c)

	return nil
}

// end reads the end marker and compares it with what was read.
func (b *bundleReader) end() error {
	var want endMarker
	if err := b.value(&want); err != nil {
		return err
	}

	if got := b.tally.end(); got != want {
		return fmt.Errorf("%w: it holds %d services and %d bodies with sha256 %s, and its end marker says %d, %d and %s",
			ErrDamaged, got.Segments, got.Bodies, got.SHA256, want.Segments, want.Bodies, want.SHA256)
	}

	for _, digest := range sortedKeys(b.digests) {
		if !b.digests[digest] {
			return fmt.Errorf("%w: body %s is missing", ErrDamaged, digest)
		}
	}

	b.marked = true

	return nil
}

// object calls member with the name of each member of the next value, which
// must be an object. member reads the value.
func (b *bundleReader) object(member func(name string) error) error {
	var failed error // of member, which is no parse error

	err := b.json.Object(func(name string) error {
		failed = member(name)

		return failed
	})

	if failed != nil {
		return failed
	}

	return parseError(err)
}

func (b *bundleReader) value(v any) error {
	raw, err := b.raw()
	if err != nil {
		return err
	}

	return parseError(json.Unmarshal(raw, v))
}

// raw returns the next value until the next call.
func (b *bundleReader) raw() ([]byte, error) {
	raw, err := b.json.Raw(b.scratch[:0])
	if err != nil {
		return nil, parseError(err)
	}

	b.scratch = raw

	return raw, nil
}

// parseError is err of the JSONReader: a bundle that stops in the middle is
// ErrIncomplete.
func parseError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, io.ErrUnexpectedEOF):
		return ErrIncomplete
	default:
		return fmt.Errorf("%w: %w", errParse, err)
	}
}
