// Package storageengine puts the bytes of stored objects in an optional real
// storage engine. Every object-storage provider (AWS S3, Azure Blob, GCP GCS,
// OCI Object Storage) goes through it, so the clouds cannot drift. Without an
// engine the bytes stay in memory.
//
// Bytes in an engine never change: each write gets a reference of its own, and
// a record that is replaced or deleted gives its reference to Retire. A
// snapshot can therefore name the bytes instead of copying them. See Reaper.
package storageengine

import (
	"context"
	"crypto/rand"
	"slices"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Store returns the Body of obj.Data: in the engine under a new reference, or in
// memory when engine is nil. It sets obj.Version itself.
//
//nolint:gocritic // obj is the by-value DTO defined by the StorageEngine contract
func Store(ctx context.Context, engine config.StorageEngine, obj config.StorageObject) (memstore.Body, error) {
	if engine == nil {
		return memstore.NewBody(obj.Data), nil
	}

	obj.Version = rand.Text()

	if err := engine.Put(ctx, obj); err != nil {
		return memstore.Body{}, cerrors.Newf(cerrors.Internal, "put storage engine: %v", err)
	}

	ref := memstore.StoredRef{Namespace: obj.Namespace, Bucket: obj.Bucket, Key: obj.Key, Version: obj.Version}

	return memstore.StoredBody(ref, int64(len(obj.Data))), nil
}

// Copy returns the Body of a new object at dst with the content of src. Bytes in
// memory are shared, bytes in the engine are copied to a new reference. It sets
// dst.Version itself.
func Copy(ctx context.Context, engine config.StorageEngine, dst config.StorageRef, src memstore.Body) (memstore.Body, error) {
	from, ok := src.Stored()
	if !ok {
		return src, nil
	}

	if engine == nil {
		return memstore.Body{}, errNoEngine(from)
	}

	dst.Version = rand.Text()

	if err := engine.Copy(ctx, dst, config.StorageRef(from)); err != nil {
		return memstore.Body{}, cerrors.Newf(cerrors.Internal, "copy storage engine: %v", err)
	}

	return memstore.StoredBody(memstore.StoredRef(dst), src.Len()), nil
}

// Load returns a copy of the bytes of b, wherever they are. Bytes the engine
// lost are an error, never an empty object.
func Load(ctx context.Context, engine config.StorageEngine, b memstore.Body) ([]byte, error) {
	ref, ok := b.Stored()
	if !ok {
		return b.Bytes(), nil
	}

	if engine == nil {
		return nil, errNoEngine(ref)
	}

	obj, err := engine.Get(ctx, config.StorageRef(ref))
	if err != nil {
		return nil, cerrors.Newf(cerrors.Internal, "get storage engine: %v", err)
	}

	return slices.Clone(obj.Data), nil // the engine may keep the slice it returned
}

// Read returns the record get finds and its bytes. An overwrite may retire the
// bytes between the two, so Read then takes the record that replaced it.
func Read[R any](
	ctx context.Context, engine config.StorageEngine, get func() (R, memstore.Body, error),
) (record R, data []byte, err error) {
	record, body, err := get()

	for err == nil {
		data, err = Load(ctx, engine, body)
		if err == nil {
			return record, data, nil
		}

		next, nextBody, getErr := get()
		if getErr != nil {
			return record, nil, getErr
		}

		if same(body, nextBody) {
			return record, nil, err
		}

		record, body, err = next, nextBody, nil
	}

	return record, nil, err
}

func same(a, b memstore.Body) bool {
	refA, okA := a.Stored()
	refB, okB := b.Stored()

	return okA == okB && refA == refB
}

// Retire deletes the engine bytes of bodies no record uses any more. Bodies in
// memory need nothing. A failure is ignored: the record is gone already, and
// the delete of an object must not fail on the cleanup.
func Retire(ctx context.Context, engine config.StorageEngine, bodies ...memstore.Body) {
	if engine == nil {
		return
	}

	for _, b := range bodies {
		if ref, ok := b.Stored(); ok {
			_ = engine.Delete(ctx, config.StorageRef(ref))
		}
	}
}

// Dropped returns the engine bodies of before that are not in after: those an
// edit of the records that before and after were read from left without a user.
func Dropped(before, after []memstore.Body) []memstore.Body {
	return slices.DeleteFunc(slices.Clone(before), func(b memstore.Body) bool {
		_, ok := b.Stored()

		return !ok || slices.ContainsFunc(after, func(kept memstore.Body) bool { return same(b, kept) })
	})
}

func errNoEngine(ref memstore.StoredRef) error {
	return cerrors.Newf(cerrors.Internal, "the bytes of %s/%s are in a storage engine and none is configured", ref.Bucket, ref.Key)
}
