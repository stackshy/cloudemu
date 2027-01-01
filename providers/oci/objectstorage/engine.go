package objectstorage

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/storage/storageengine"
)

// The engine is real I/O, so none of the functions here may run under mu. An
// operation that writes holds its bucket's key in bucketOps throughout: it
// plans under mu, stores the bytes, then changes the records under mu. A read
// shares the key while it loads bytes, so it never finds a record whose bytes
// are being removed.

// engineRef addresses the bytes of an object in the storage engine.
func (m *Mock) engineRef(bucket, key string) config.StorageRef {
	return config.StorageRef{Namespace: "oci/objectstorage/" + m.namespace, Bucket: bucket, Key: key}
}

// offload puts the bytes of an object about to be stored in the storage engine
// when one is configured.
func (m *Mock) offload(ctx context.Context, bucket string, obj *objectData) error {
	if m.opts.StorageEngine == nil {
		return nil
	}

	ref := m.engineRef(bucket, obj.Name)

	body, err := storageengine.Store(ctx, m.opts.StorageEngine, config.StorageObject{
		Namespace:   ref.Namespace,
		Bucket:      ref.Bucket,
		Key:         ref.Key,
		Data:        obj.Data.Bytes(),
		ContentType: obj.ContentType,
		Metadata:    obj.Metadata,
	})
	if err != nil {
		return err
	}

	obj.Data = body

	return nil
}

// copyBytes gives obj, about to be stored with the body of another record, bytes
// of its own.
func (m *Mock) copyBytes(ctx context.Context, bucket string, obj *objectData) (err error) {
	obj.Data, err = storageengine.Copy(ctx, m.opts.StorageEngine, m.engineRef(bucket, obj.Name), obj.Data)

	return err
}

// editObjects runs fn, which changes the objects or versions of names in
// bucket, under mu. The bodies no record of names uses after it leave the
// storage engine. The caller holds the bucket's key.
func (m *Mock) editObjects(ctx context.Context, bucket string, fn func(bkt *bucketData) error, names ...string) error {
	gone, err := m.editRecords(bucket, fn, names)
	storageengine.Retire(ctx, m.opts.StorageEngine, gone...)

	return err
}

func (m *Mock) editRecords(bucket string, fn func(bkt *bucketData) error, names []string) ([]memstore.Body, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	bkt, err := m.bucketLocked(bucket)
	if err != nil {
		return nil, err
	}

	before := bodiesLocked(bkt, names)

	if err := fn(bkt); err != nil {
		return nil, err
	}

	return storageengine.Dropped(before, bodiesLocked(bkt, names)), nil
}

// bodiesLocked returns the bodies of the current objects and the versions of
// names. Callers hold mu.
func bodiesLocked(bkt *bucketData, names []string) []memstore.Body {
	var out []memstore.Body

	for _, name := range names {
		if obj, ok := bkt.objects.Get(name); ok {
			out = append(out, obj.Data)
		}

		for _, v := range chainOf(bkt, name) {
			out = append(out, v.data)
		}
	}

	return out
}
