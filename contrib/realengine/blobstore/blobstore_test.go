package blobstore_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/contrib/realengine/blobstore"
)

func put(t *testing.T, s *blobstore.Store, ref config.StorageRef, body string) error {
	t.Helper()

	return s.Put(t.Context(), config.StorageObject{
		Namespace: ref.Namespace, Bucket: ref.Bucket, Key: ref.Key, Version: ref.Version, Data: []byte(body),
	})
}

// filesIn returns the content of each file in dir, none when dir is missing.
func filesIn(t *testing.T, dir string) []string {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}

		out = append(out, string(data))
	}

	return out
}

// TestNamespacesKeepSeparateFiles stores one bucket and key under two
// namespaces: each has its own file below ns/<escaped namespace>, and copying
// or deleting in one leaves the other alone.
func TestNamespacesKeepSeparateFiles(t *testing.T) {
	ctx := t.Context()
	s := blobstore.New(t.TempDir())

	aws := config.StorageRef{Namespace: "aws/s3/123456789012", Bucket: "shared", Key: "k"}
	gcp := config.StorageRef{Namespace: "gcp/gcs/demo", Bucket: "shared", Key: "k"}

	for ref, body := range map[config.StorageRef]string{aws: "A", gcp: "B"} {
		if err := put(t, s, ref, body); err != nil {
			t.Fatal(err)
		}
	}

	for path, want := range map[string]string{
		"ns/aws%2Fs3%2F123456789012/buckets/shared/current/k": "A",
		"ns/gcp%2Fgcs%2Fdemo/buckets/shared/current/k":        "B",
	} {
		got, err := os.ReadFile(filepath.Join(s.Root(), filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v, want %q", path, got, err, want)
		}
	}

	copied := gcp
	copied.Key = "from-aws"

	if err := s.Copy(ctx, copied, aws); err != nil {
		t.Fatal(err)
	}

	if err := s.Delete(ctx, aws); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Get(ctx, aws); err == nil {
		t.Error("the deleted object is still there")
	}

	for ref, want := range map[config.StorageRef]string{gcp: "B", copied: "A"} {
		if obj, err := s.Get(ctx, ref); err != nil || string(obj.Data) != want {
			t.Errorf("%+v holds %q, %v, want %q", ref, obj.Data, err, want)
		}
	}
}

// TestBadReferencesAreRefused refuses a reference with a part missing.
func TestBadReferencesAreRefused(t *testing.T) {
	s := blobstore.New(t.TempDir())

	for name, ref := range map[string]config.StorageRef{
		"no namespace": {Bucket: "b", Key: "k"},
		"no bucket":    {Namespace: "aws/s3/1", Key: "k"},
		"no key":       {Namespace: "aws/s3/1", Bucket: "b"},
	} {
		if err := put(t, s, ref, "x"); err == nil {
			t.Errorf("%s: Put accepted %+v", name, ref)
		}
	}
}

// collidingRefs are references a file system would mix up if it saw them as
// they are: cleaned paths, "..", case, trailing dots and slashes, a key that is
// also the folder of another, Unicode forms, escapes and long names.
func collidingRefs() []config.StorageRef {
	const ns = "aws/s3/1"

	long := strings.Repeat("k", 1023)
	hashed := fmt.Sprintf("~%x", sha256.Sum256([]byte(long+"1")))

	keys := []string{
		"p/q", "p//q", "p/./q", "/p/q", "p/q/", "p/q.", "p%2Fq", "p%2fq", `p\q`, "p/q ", "p/q/r",
		"a/../b", "b", ".", "..", "...", "/", "//", "X", "x", "x/v1", "\u00e9", "e\u0301", "\xff", "a\x00b",
		long + "1", long + "2", strings.ToUpper(long) + "1", hashed,
		"../../bbb/current/x", "../versions/x/v1", "../../../../gcp%2Fgcs%2Fdemo/buckets/aaa/current/x",
	}

	refs := make([]config.StorageRef, 0, 2*len(keys))
	for _, key := range keys {
		refs = append(refs,
			config.StorageRef{Namespace: ns, Bucket: "aaa", Key: key},
			config.StorageRef{Namespace: ns, Bucket: "bbb", Key: key})
	}

	return append(refs,
		config.StorageRef{Namespace: ns, Bucket: "AAA", Key: "x"},
		config.StorageRef{Namespace: ns, Bucket: "..", Key: "x"},
		config.StorageRef{Namespace: "AWS/s3/1", Bucket: "aaa", Key: "x"},
		config.StorageRef{Namespace: "..", Bucket: "aaa", Key: "x"},
		config.StorageRef{Namespace: "gcp/gcs/demo", Bucket: "aaa", Key: "x"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "x", Version: "v1"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "x", Version: "V1"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "x", Version: "../../current/x"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "x/v1", Version: "v1"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "p//q", Version: "v1"},
		config.StorageRef{Namespace: ns, Bucket: "aaa", Key: "p/q", Version: "v1"},
	)
}

// TestEveryReferenceHasItsOwnFile stores each reference with its own body: all
// of them read back, and deleting one leaves every other in place.
func TestEveryReferenceHasItsOwnFile(t *testing.T) {
	ctx := t.Context()
	s := blobstore.New(t.TempDir())
	refs := collidingRefs()

	for i, ref := range refs {
		if err := put(t, s, ref, strconv.Itoa(i)); err != nil {
			t.Errorf("Put %.80q: %v", ref, err)
		}
	}

	for i, ref := range refs {
		if obj, err := s.Get(ctx, ref); err != nil || string(obj.Data) != strconv.Itoa(i) {
			t.Errorf("%.80q holds %q, %v, want %d", ref, obj.Data, err, i)
		}
	}

	for i, ref := range refs {
		if err := s.Delete(ctx, ref); err != nil {
			t.Errorf("Delete %.80q: %v", ref, err)
		}

		if i+1 == len(refs) {
			break
		}

		if obj, err := s.Get(ctx, refs[i+1]); err != nil || string(obj.Data) != strconv.Itoa(i+1) {
			t.Errorf("after deleting %.80q, %.80q holds %q, %v, want %d", ref, refs[i+1], obj.Data, err, i+1)
		}
	}
}

// TestFileNamesAreSafeOnEveryFileSystem checks the files themselves, so a
// case-sensitive file system finds what a case-insensitive one would mix up:
// one file per reference below the root at the depth of the layout, with
// portable names that differ in more than case.
func TestFileNamesAreSafeOnEveryFileSystem(t *testing.T) {
	const (
		currentDepth = 6 // ns/<namespace>/buckets/<bucket>/current/<key>
		versionDepth = 7 // ns/<namespace>/buckets/<bucket>/versions/<key>/<version>
		maxName      = 255
	)

	root := filepath.Join(t.TempDir(), "store")
	s := blobstore.New(root)
	refs := collidingRefs()

	for _, ref := range refs {
		if err := put(t, s, ref, "x"); err != nil {
			t.Errorf("Put %.80q: %v", ref, err)
		}
	}

	safe := regexp.MustCompile(`^[a-zA-Z0-9%~_.-]*[a-zA-Z0-9%~_-]$`)
	seen := map[string]string{}

	err := filepath.WalkDir(filepath.Dir(root), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		names := strings.Split(filepath.ToSlash(rel), "/")

		want := currentDepth
		if len(names) > 4 && names[4] == "versions" {
			want = versionDepth
		}

		if len(names) != want {
			t.Errorf("%.120s is %d names deep, want %d", rel, len(names), want)
		}

		for _, name := range names {
			if len(name) > maxName || !safe.MatchString(name) {
				t.Errorf("%.120s: %.80q is not a safe file name", rel, name)
			}
		}

		folded := strings.ToLower(rel)
		if other, ok := seen[folded]; ok {
			t.Errorf("%.120s and %.120s differ only in case", rel, other)
		}

		seen[folded] = rel

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(seen) != len(refs) {
		t.Errorf("%d references have %d files", len(refs), len(seen))
	}
}

// objectClient is one cloud's SDK in the calls keysKeepTheirBytes makes.
type objectClient struct {
	createBucket func(bucket string) error
	put          func(bucket, key, body string) error
	get          func(bucket, key string) (string, error)
	list         func(bucket string) ([]string, error)
	remove       func(bucket, key string) error
}

// keysKeepTheirBytes puts keys a file system would mix up into two buckets
// through a cloud's client. Every object lists under its own name and reads
// back its own body, and deleting one leaves the others in place.
func keysKeepTheirBytes(t *testing.T, c objectClient) {
	t.Helper()

	type object struct{ bucket, key string }

	keys := []string{
		"p/q", "p//q", "p/q/r", "a/../b", "b", "X", "x", "../../bbb/current/x", "../versions/x/v1",
		strings.Repeat("k", 1023) + "1", strings.Repeat("k", 1023) + "2",
	}
	slices.Sort(keys)

	var objects []object

	for _, bucket := range []string{"aaa", "bbb"} {
		if err := c.createBucket(bucket); err != nil {
			t.Fatalf("create bucket %s: %v", bucket, err)
		}

		for _, key := range keys {
			objects = append(objects, object{bucket, key})

			if err := c.put(bucket, key, bucket+" "+key); err != nil {
				t.Errorf("put %s %.60q: %v", bucket, key, err)
			}
		}
	}

	for _, bucket := range []string{"aaa", "bbb"} {
		if got, err := c.list(bucket); err != nil || !slices.Equal(got, keys) {
			t.Errorf("list %s: %.300q, %v, want %.300q", bucket, got, err, keys)
		}
	}

	for i, deleted := range objects {
		for _, o := range objects[i:] {
			if got, err := c.get(o.bucket, o.key); err != nil || got != o.bucket+" "+o.key {
				t.Errorf("after %d deletes, get %s %.60q: %.80q, %v", i, o.bucket, o.key, got, err)
			}
		}

		if t.Failed() {
			return
		}

		if err := c.remove(deleted.bucket, deleted.key); err != nil {
			t.Errorf("delete %s %.60q: %v", deleted.bucket, deleted.key, err)
		}

		if got, err := c.get(deleted.bucket, deleted.key); err == nil {
			t.Errorf("get deleted %s %.60q: %.80q", deleted.bucket, deleted.key, got)
		}
	}
}

// readBody reads and closes r.
func readBody(r io.ReadCloser) (string, error) {
	defer r.Close()

	b, err := io.ReadAll(r)

	return string(b), err
}
