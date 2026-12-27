package cloudfunctions

import (
	"context"
	"reflect"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/projectctx"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	fieldBuildSource   = "buildConfig.source"
	fieldStorageSource = "storageSource"
	fieldRepoSource    = "repoSource"
	fieldGitURI        = "gitUri"
)

// generationStore is an ObjectStore that can read one generation of an object.
type generationStore interface {
	GetObjectGCS(ctx context.Context, bucket, key string, generation *int64) (*storagedriver.Object, error)
}

// sourcePatch is what a v2 patch did to buildConfig.source.
type sourcePatch struct {
	named   bool // the patch writes the source, so the deploy reads it again
	changed bool // the source is another one than before
	archive []byte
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

// uploadStore is an ObjectStore that can keep an uploaded source.
type uploadStore interface {
	CreateBucket(ctx context.Context, name string) error
	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
}

// gen2UploadSource derives the same destination at generateUploadUrl and PUT.
// A domain-scoped project id holds a colon, which a bucket name cannot.
func gen2UploadSource(project, token string) *gen2StorageSource {
	return &gen2StorageSource{
		Bucket: "gcf-v2-uploads-" + strings.ReplaceAll(project, ":", "-"),
		Object: token + ".zip",
	}
}

func (s *gen2StorageSource) uploadKey() string {
	return "gs://" + s.Bucket + "/" + s.Object
}

// storeUpload writes an uploaded source to its bucket, which the first upload of
// a project creates. It reports false when there is no bucket to write to: a 1st
// gen upload, or a server without a GCS backend.
func (h *Handler) storeUpload(ctx context.Context, project string, target *gen2StorageSource, data []byte) (bool, error) {
	store, ok := h.objects.(uploadStore)
	if !ok || target == nil {
		return false, nil
	}

	ctx = projectctx.WithProject(ctx, project)

	if err := store.CreateBucket(ctx, target.Bucket); err != nil && !cerrors.IsAlreadyExists(err) {
		return false, err
	}

	return true, store.PutObject(ctx, target.Bucket, target.Object, data, contentTypeZip, nil)
}

// gen2Sources lists the members of the source oneof fn sets.
func gen2Sources(fn *gen2Function) []string {
	var set []string

	source := orEmpty(orEmpty(fn.BuildConfig).Source)
	if source.StorageSource != nil {
		set = append(set, fieldStorageSource)
	}

	if source.RepoSource != nil {
		set = append(set, fieldRepoSource)
	}

	if source.GitURI != "" {
		set = append(set, fieldGitURI)
	}

	return set
}

func (h *Handler) checkGen2Source(fn *gen2Function) error {
	return h.functionRules().CheckFunctionSource("function.build_config.source", "source",
		[]string{fieldStorageSource, fieldRepoSource, fieldGitURI}, gen2Sources(fn))
}

// readPatchedSource reads the archive of a patch that writes the source. A new
// source follows the rules of a create. The one the function already has may be
// gone from its bucket: the function then keeps the archive it was deployed with.
func (h *Handler) readPatchedSource(ctx context.Context, fn *gen2Function, source *sourcePatch) error {
	if !source.named {
		return nil
	}

	if source.changed {
		if err := h.checkGen2Source(fn); err != nil {
			return err
		}
	}

	archive, err := h.gen2Archive(ctx, fn)
	if err != nil && (source.changed || !cerrors.IsNotFound(err)) {
		return err
	}

	source.archive = archive

	return nil
}

// gen2Archive returns the source archive of fn: the staged upload or the bucket
// object its storageSource names, which must exist. The function keeps these
// bytes, so a later change of the object does not reach it. It is empty for a
// repository, which the emulator does not read: the function then runs the echo
// stub.
func (h *Handler) gen2Archive(ctx context.Context, fn *gen2Function) ([]byte, error) {
	source := orEmpty(fn.BuildConfig).Source
	if source == nil || source.StorageSource == nil {
		return nil, nil
	}

	// The slot of an upload that went to the bucket is empty.
	if archive, _ := h.uploads.take(source.StorageSource.uploadKey()); len(archive) > 0 {
		return archive, nil
	}

	return h.bucketSource(ctx, source.StorageSource)
}

// setArchive makes archive the code a function deploys, if there is one.
func setArchive(cfg *sdrv.FunctionConfig, archive []byte) {
	if len(archive) > 0 {
		cfg.Code = archive
		cfg.Framework = frameworkHTTP
	}
}

// bucketSource reads the object src names, of its generation when it has one. It
// is empty on a server without a GCS backend.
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
