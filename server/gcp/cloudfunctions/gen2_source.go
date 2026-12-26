package cloudfunctions

import (
	"context"
	"reflect"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const fieldBuildSource = "buildConfig.source"

// generationStore is an ObjectStore that can read one generation of an object.
type generationStore interface {
	GetObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*storagedriver.Object, error)
}

// sourcePatch is what a v2 patch did to buildConfig.source.
type sourcePatch struct {
	named   bool // the patch writes the source, so the deploy reads it again
	changed bool // the source is another one than before
}

func newSourcePatch(cur, updated, patch *gen2Function, mask updateMask) sourcePatch {
	named := orEmpty(patch.BuildConfig).Source != nil
	if mask.explicit() {
		named = mask.covers(fieldBuildSource) || mask.reachesInto(fieldBuildSource)
	}

	return sourcePatch{
		named:   named,
		changed: !reflect.DeepEqual(orEmpty(cur.BuildConfig).Source, orEmpty(updated.BuildConfig).Source),
	}
}

// loadGen2Source sets the code of cfg to the source archive of fn: the staged
// upload or the bucket object its storageSource names. The function keeps these
// bytes, so a later change of the object does not reach it. A source without an
// archive here (a repository, a missing object) is not an error: the function
// then runs the echo stub.
func (h *Handler) loadGen2Source(ctx context.Context, fn *gen2Function, cfg *sdrv.FunctionConfig) error {
	source := orEmpty(fn.BuildConfig).Source
	if source == nil || source.StorageSource == nil {
		return nil
	}

	code, staged := h.uploads.take(strings.TrimSuffix(source.StorageSource.Object, ".zip"))
	if !staged {
		var err error

		code, err = h.bucketSource(ctx, source.StorageSource)
		if err != nil && !cerrors.IsNotFound(err) {
			return err
		}
	}

	if len(code) > 0 {
		cfg.Code = code
		cfg.Framework = frameworkHTTP
	}

	return nil
}

// bucketSource reads the object src names, of its generation when it has one.
func (h *Handler) bucketSource(ctx context.Context, src *gen2StorageSource) ([]byte, error) {
	if h.objects == nil {
		return nil, nil
	}

	var (
		obj *storagedriver.Object
		err error
	)

	if src.Generation == 0 {
		obj, err = h.objects.GetObject(ctx, src.Bucket, src.Object)
	} else {
		store, ok := h.objects.(generationStore)
		if !ok {
			return nil, cerrors.Newf(cerrors.NotFound, "generation %d of object %s not found", src.Generation, src.Object)
		}

		generation := int64(src.Generation)
		obj, err = store.GetObjectGCS(ctx, src.Bucket, src.Object, &generation)
	}

	if err != nil {
		return nil, err
	}

	return obj.Data, nil
}
