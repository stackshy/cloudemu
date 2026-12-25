package blobstore_test

import (
	"os"
	"path/filepath"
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

// TestBadReferencesAreRefused refuses a reference with a part missing and one
// whose key climbs out of its namespace.
func TestBadReferencesAreRefused(t *testing.T) {
	s := blobstore.New(t.TempDir())

	for name, ref := range map[string]config.StorageRef{
		"no namespace": {Bucket: "b", Key: "k"},
		"no bucket":    {Namespace: "aws/s3/1", Key: "k"},
		"no key":       {Namespace: "aws/s3/1", Bucket: "b"},
		"other namespace": {
			Namespace: "aws/s3/1", Bucket: "b", Key: "../../../../gcp%2Fgcs%2Fdemo/buckets/shared/current/k",
		},
	} {
		if err := put(t, s, ref, "x"); err == nil {
			t.Errorf("%s: Put accepted %+v", name, ref)
		}
	}
}
