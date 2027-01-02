package persist_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/persist"
	"github.com/stackshy/cloudemu/v2/persist/persisttest"
)

// bundleBody is the content of the one object in testBundle.
const bundleBody = "forty two bytes that no other object holds"

// testBundle is an AWS provider with one bucket and one object, as a bundle.
func testBundle(t *testing.T) []byte {
	t.Helper()

	aws := cloudemu.NewAWS()
	must(t, aws.S3.CreateBucket(t.Context(), "photos"),
		aws.S3.PutObject(t.Context(), "photos", "k", []byte(bundleBody), "text/plain", nil))

	b, err := persisttest.Export(t.Context(), map[string]persist.Services{"aws": snapServices(t, aws)}, persist.Options{IncludeBodies: true})
	must(t, err)

	return b
}

// readers are the ways to check a whole bundle.
func readers() map[string]func([]byte) error {
	return map[string]func([]byte) error{
		"ReadBundle":   func(b []byte) error { _, err := persist.ReadBundle(bytes.NewReader(b)); return err },
		"VerifyBundle": func(b []byte) error { _, err := persist.VerifyBundle(bytes.NewReader(b)); return err },
	}
}

// TestBundleLayout: the parts of a bundle come in the documented order, and the
// document is compact JSON.
func TestBundleLayout(t *testing.T) {
	b := testBundle(t)

	var compact bytes.Buffer
	must(t, json.Compact(&compact, b))

	if !bytes.Equal(bytes.TrimSpace(b), compact.Bytes()) {
		t.Error("the bundle is not compact JSON")
	}

	at := 0

	for _, part := range []string{
		`{"format":"cloudemu-snapshot","formatVersion":8,"idCounter":`, `,"providers":{"aws":{`, `"s3":{"state":{`,
		`,"bodies":["` + digestHex([]byte(bundleBody)) + `"]}`, `},"bodies":{"` + digestHex([]byte(bundleBody)) + `":"`,
		`"},"end":{"segments":`, `,"bodies":1,"sha256":"`,
	} {
		i := bytes.Index(b[at:], []byte(part))
		if i < 0 {
			t.Fatalf("no %s after byte %d of the bundle", part, at)
		}

		at += i + len(part)
	}
}

// TestBundleTruncated: a bundle that stops at any byte is refused as incomplete.
func TestBundleTruncated(t *testing.T) {
	b := bytes.TrimSpace(testBundle(t))

	for name, read := range readers() {
		must(t, read(b))

		for n := range len(b) {
			// Every place near the start and the end, and one in 97 between.
			if n > 200 && n < len(b)-400 && n%97 != 0 {
				continue
			}

			err := read(b[:n])
			if err == nil {
				t.Fatalf("%s accepts the first %d of %d bytes", name, n, len(b))
			}

			if !errors.Is(err, persist.ErrIncomplete) {
				t.Fatalf("%s of the first %d of %d bytes = %v, want ErrIncomplete", name, n, len(b), err)
			}
		}
	}
}

// TestBundleWithoutEnd: valid JSON that lost only its end marker is refused.
func TestBundleWithoutEnd(t *testing.T) {
	b := testBundle(t)
	cut := append(slices.Clone(b[:bytes.LastIndex(b, []byte(`,"end":`))]), '}')

	if !json.Valid(cut) {
		t.Fatal("the test bundle is not JSON")
	}

	for name, read := range readers() {
		if err := read(cut); !errors.Is(err, persist.ErrIncomplete) {
			t.Errorf("%s = %v, want ErrIncomplete", name, err)
		}
	}
}

// TestBundleDamaged: a bundle with one other byte is refused, wherever it is.
func TestBundleDamaged(t *testing.T) {
	b := string(testBundle(t))
	digest := digestHex([]byte(bundleBody))

	for name, edit := range map[string]struct{ old, repl string }{
		"byte in a segment":      {`"photos"`, `"photoz"`},
		"service name":           {`"s3":{"state"`, `"s4":{"state"`},
		"id counter":             {`"idCounter":`, `"idCounter":1`},
		"body a segment names":   {`,"bodies":["` + digest[:1], `,"bodies":["` + other(digest[:1])},
		"digest of a body":       {`"bodies":{"` + digest[:1], `"bodies":{"` + other(digest[:1])},
		"end marker":             {`"end":{"segments":`, `"end":{"segments":1`},
		"data after the end":     {"}\n", "}\n{}"},
		"member after the end":   {"\"}}\n", "\"},\"meta\":{}}\n"},
		"member nobody knows":    {`,"providers":{"aws":`, `,"extra":1,"providers":{"aws":`},
		"service without state":  {`"s3":{"state":`, `"s3":{"stat3":`},
		"body with another byte": {`:"Zm9ydHk`, `:"Zm9ydHl`}, // "forty" in base64
	} {
		damaged := strings.Replace(b, edit.old, edit.repl, 1)
		if damaged == b {
			t.Fatalf("%s: the bundle has no %s", name, edit.old)
		}

		for reader, read := range readers() {
			if err := read([]byte(damaged)); !errors.Is(err, persist.ErrDamaged) {
				t.Errorf("%s: %s = %v, want ErrDamaged", name, reader, err)
			}
		}
	}
}

func other(hexDigit string) string {
	if hexDigit == "0" {
		return "1"
	}

	return "0"
}

// TestBundleFormattedForReading: white space between the tokens changes nothing.
func TestBundleFormattedForReading(t *testing.T) {
	var out bytes.Buffer
	must(t, json.Indent(&out, testBundle(t), "", "  "))

	aws := cloudemu.NewAWS()
	must(t, persisttest.Restore(t.Context(), out.Bytes(), map[string]persist.Services{"aws": snapServices(t, aws)}))

	obj, err := aws.S3.GetObject(t.Context(), "photos", "k")
	must(t, err)

	if string(obj.Data) != bundleBody {
		t.Fatalf("restored body = %q, want %q", obj.Data, bundleBody)
	}
}

// TestBundleDamagedRestoresNothing: RestoreBundle checks the whole bundle first.
func TestBundleDamagedRestoresNothing(t *testing.T) {
	b := bytes.TrimSpace(testBundle(t))
	aws := cloudemu.NewAWS()

	if err := persisttest.Restore(t.Context(), b[:len(b)-1], map[string]persist.Services{"aws": snapServices(t, aws)}); err == nil {
		t.Fatal("a bundle that was cut short restored")
	}

	if buckets, err := aws.S3.ListBuckets(t.Context()); err != nil || len(buckets) != 0 {
		t.Fatalf("buckets = %v, %v; want none", buckets, err)
	}
}

// TestBundleMeta: the meta comes before the state, so reading it needs nothing
// of the rest, and it names the providers of the bundle.
func TestBundleMeta(t *testing.T) {
	targets := map[string]persist.Services{"gcp": {}, "aws": snapServices(t, cloudemu.NewAWS())}

	f, err := persist.Freeze(t.Context(), targets, persist.Options{}, nil, 0)
	must(t, err)

	f.Meta = &persist.Meta{Name: "nightly", CreatedAt: "2026-01-02T03:04:05Z", CloudemuVersion: "v9"}

	var out bytes.Buffer
	must(t, f.WriteBundle(t.Context(), &out))

	head := out.String()[:strings.Index(out.String(), `,"idCounter"`)]

	got, err := persist.ReadBundleMeta(io.MultiReader(strings.NewReader(head), failReader{}))
	must(t, err)

	if got.Name != "nightly" || got.CreatedAt != f.Meta.CreatedAt || got.CloudemuVersion != "v9" ||
		!slices.Equal(got.Providers, []string{"aws", "gcp"}) {
		t.Fatalf("meta = %+v", got)
	}

	if got, err := persist.ReadBundleMeta(bytes.NewReader(testBundle(t))); err != nil || got.Name != "" {
		t.Fatalf("meta of a bundle without one = %+v, %v; want none", got, err)
	}
}

var errRead = errors.New("read too far")

// failReader fails the test's read when it goes past the part it needs.
type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errRead }

// TestBundleWriteError: an error of the writer comes back.
func TestBundleWriteError(t *testing.T) {
	aws := cloudemu.NewAWS()
	must(t, aws.S3.CreateBucket(t.Context(), "b"))

	f, err := persist.Freeze(t.Context(), map[string]persist.Services{"aws": snapServices(t, aws)}, persist.Options{}, nil, 0)
	must(t, err)

	if err := f.WriteBundle(t.Context(), failWriter{}); !errors.Is(err, errRead) {
		t.Fatalf("WriteBundle = %v, want the error of the writer", err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errRead }
