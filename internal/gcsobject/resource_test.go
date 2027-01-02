package gcsobject

import (
	"testing"

	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// TestNew: the defaults of an object, its links, and the hashes a
// customer-supplied key hides.
func TestNew(t *testing.T) {
	const base = "http://127.0.0.1:4569"

	plain := New(&driver.ObjectInfo{Key: "a/b", LastModified: "2026-01-02T03:04:05Z", MD5: "m", CRC32C: "c"}, "bkt", base)
	if plain.Generation != "1" || plain.Metageneration != "1" || plain.StorageClass != "STANDARD" ||
		plain.TimeCreated != plain.Updated || plain.MD5Hash != "m" || plain.CRC32C != "c" || plain.ID != "bkt/a/b/1" {
		t.Errorf("defaults = %+v", plain)
	}

	const path = "/storage/v1/b/bkt/o/a%2Fb"

	if plain.SelfLink != base+path || plain.MediaLink != base+"/download"+path+"?generation=1&alt=media" {
		t.Errorf("links = %q, %q", plain.SelfLink, plain.MediaLink)
	}

	keyed := New(&driver.ObjectInfo{
		Key: "k", Generation: 7, MD5: "m", CRC32C: "c", CustomerKeySHA256: "sha",
		RetentionMode: "Locked", RetainUntilTime: "2027-01-01T00:00:00Z",
	}, "bkt", base)
	if keyed.MD5Hash != "" || keyed.CRC32C != "" || keyed.CustomerEncryption == nil || keyed.CustomerEncryption.KeySha256 != "sha" {
		t.Errorf("customer key: %+v", keyed)
	}

	if keyed.Generation != "7" || keyed.Retention == nil || keyed.Retention.Mode != "Locked" {
		t.Errorf("retention: %+v", keyed.Retention)
	}
}
