package objectstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// The engine is real I/O, so none of the functions here may run under mu. An
// operation that writes holds its bucket's key in bucketOps throughout: it
// plans under mu, moves the bytes, then changes the records under mu. A read
// shares the key while it loads bytes, so it never finds a record whose bytes
// are being replaced or removed.

// engineWired reports whether object bytes live in a real storage engine
// rather than on the heap.
func (m *Mock) engineWired() bool { return m.opts.StorageEngine != nil }

// engineRef addresses one object version in the engine. OCI keeps full version
// chains, so the version id is part of the address the way S3's is.
func (m *Mock) engineRef(bucket, key, version string) config.StorageRef {
	return config.StorageRef{Namespace: "oci/objectstorage/" + m.namespace, Bucket: bucket, Key: key, Version: version}
}

// offload hands the bytes of an object about to be stored to the engine and
// drops the heap copy.
func (m *Mock) offload(ctx context.Context, bucket string, obj *objectData) error {
	if !m.engineWired() {
		return nil
	}

	ref := m.engineRef(bucket, obj.Name, obj.VersionID)

	err := storageengine.Put(ctx, m.opts.StorageEngine, config.StorageObject{
		Namespace:   ref.Namespace,
		Bucket:      ref.Bucket,
		Key:         ref.Key,
		Version:     ref.Version,
		Data:        obj.Data.Bytes(),
		ContentType: obj.ContentType,
		Metadata:    obj.Metadata,
	})
	if err != nil {
		return err
	}

	obj.Data = memstore.Body{}

	return nil
}

// engineMove is a copy of one object version's bytes to another reference.
type engineMove struct{ from, to config.StorageRef }

// moveBytes copies each move's bytes. The caller deletes the old references
// with purge once the records point at the new ones; when a copy fails the
// ones already made are removed, and nothing has changed.
func (m *Mock) moveBytes(ctx context.Context, moves []engineMove) error {
	if !m.engineWired() {
		return nil
	}

	for i := range moves {
		if err := storageengine.Copy(ctx, m.opts.StorageEngine, moves[i].to, moves[i].from); err != nil {
			for done := range moves[:i] {
				m.purge(ctx, moves[done].to)
			}

			return err
		}
	}

	return nil
}

// moveObject copies the bytes at from to where obj, about to be stored,
// belongs, and drops the heap copy.
func (m *Mock) moveObject(ctx context.Context, from config.StorageRef, bucket string, obj *objectData) error {
	if !m.engineWired() {
		return nil
	}

	obj.Data = memstore.Body{}

	return m.moveBytes(ctx, []engineMove{{from: from, to: m.engineRef(bucket, obj.Name, obj.VersionID)}})
}

// purge removes the engine bytes at ref. Failures are ignored: an idempotent
// delete must not fail because the bytes were already gone.
func (m *Mock) purge(ctx context.Context, ref config.StorageRef) {
	if m.engineWired() {
		_ = storageengine.Delete(ctx, m.opts.StorageEngine, ref)
	}
}

// purgeDeleted removes a deleted object's engine bytes. A delete marker on a
// versioned bucket keeps the prior versions readable, so only an outright
// removal or a suspended-bucket null overwrite purges.
func (m *Mock) purgeDeleted(ctx context.Context, bucket, key, versionID string, marker bool) {
	if marker && versionID != nullVersionID {
		return
	}

	m.purge(ctx, m.engineRef(bucket, key, versionID))
}

// engineLoad returns a copy of the bytes of a version of size bytes, from the
// in-memory body unless they were offloaded to the engine.
func (m *Mock) engineLoad(ctx context.Context, ref config.StorageRef, inMemory memstore.Body, size int64) ([]byte, error) {
	if !m.engineWired() || inMemory.Len() == size {
		return inMemory.Bytes(), nil
	}

	data, ok, err := storageengine.Get(ctx, m.opts.StorageEngine, ref)
	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, nil
	}

	return cloneBytes(data), nil // the engine may keep the slice it returned
}
