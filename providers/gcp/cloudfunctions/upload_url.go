package cloudfunctions

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/scope"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// maxSourceUploads bounds the open upload slots. A deploy that stops after
// generateUploadUrl never closes its slot, so past the cap the oldest goes.
const maxSourceUploads = 128

var _ driver.SourceUploads = (*Mock)(nil)

// sourceUploads holds the open upload slots, oldest first. It has its own lock
// so an upload never waits for a deploy.
type sourceUploads struct {
	mu    sync.Mutex
	slots []sourceUpload
}

type sourceUpload struct {
	token string
	code  memstore.Body
	// project is that of a v2 upload, whose bytes go to a bucket of the project.
	project string
}

// uploadSnapshot is an open upload slot in a snapshot.
type uploadSnapshot struct {
	Token   string            `json:"token"`
	Code    *snapshot.BodyRef `json:"code"`
	Project string            `json:"project,omitempty"`
}

// put adds u as the newest slot, dropping the oldest when all are in use.
func (s *sourceUploads) put(u sourceUpload) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.slots) >= maxSourceUploads {
		s.slots = slices.Delete(s.slots, 0, 1)
	}

	s.slots = append(s.slots, u)
}

// replace stores code in the slot of token and makes it the newest.
func (s *sourceUploads) replace(token string, code memstore.Body) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.takeLocked(token)
	if !ok {
		return false
	}

	u.code = code
	s.slots = append(s.slots, u)

	return true
}

// find returns the slot of token.
func (s *sourceUploads) find(token string) (sourceUpload, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	i := slices.IndexFunc(s.slots, func(u sourceUpload) bool { return u.token == token })
	if i < 0 {
		return sourceUpload{}, false
	}

	return s.slots[i], true
}

// takeSlot returns the slot of token and drops it.
func (s *sourceUploads) takeSlot(token string) (sourceUpload, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.takeLocked(token)
}

// take returns the code of the slot of token and drops the slot. An unknown
// token has no code.
func (s *sourceUploads) take(token string) memstore.Body {
	s.mu.Lock()
	defer s.mu.Unlock()

	u, _ := s.takeLocked(token)

	return u.code
}

func (s *sourceUploads) takeLocked(token string) (sourceUpload, bool) {
	i := slices.IndexFunc(s.slots, func(u sourceUpload) bool { return u.token == token })
	if i < 0 {
		return sourceUpload{}, false
	}

	u := s.slots[i]
	s.slots = slices.Delete(s.slots, i, i+1)

	return u, true
}

func (s *sourceUploads) snapshot(bodies *snapshot.Bodies) []uploadSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]uploadSnapshot, 0, len(s.slots))
	for _, u := range s.slots {
		out = append(out, uploadSnapshot{Token: u.token, Code: bodies.Ref(u.code), Project: u.project})
	}

	return out
}

// GenerateUploadURL implements driver.SourceUploads.
func (m *Mock) GenerateUploadURL(_ context.Context) (string, error) {
	token := rand.Text()
	m.uploads.put(sourceUpload{token: token})

	return token, nil
}

// GenerateGen2UploadURL implements driver.GCPFunctions. It mints the token of a
// v2 upload and says where in Cloud Storage its bytes go.
//
//cloudemu:name GenerateUploadURL
func (m *Mock) GenerateGen2UploadURL(_ context.Context, project string) (string, driver.Gen2StorageSource, error) {
	token := rand.Text()
	m.uploads.put(sourceUpload{token: token, project: project})

	return token, gen2UploadSource(project, token), nil
}

// gen2UploadSource is where the upload of a token goes. A domain-scoped project
// id holds a colon, which a bucket name cannot.
func gen2UploadSource(project, token string) driver.Gen2StorageSource {
	return driver.Gen2StorageSource{
		Bucket: driver.Gen2UploadBucketPrefix + strings.ReplaceAll(project, ":", "-"),
		Object: token + ".zip",
	}
}

// PutUpload implements driver.SourceUploads. The bytes of a v2 upload go to the
// bucket object its storage source named; those of a v1 upload stay under the
// token until a create takes them.
func (m *Mock) PutUpload(ctx context.Context, token string, code []byte) error {
	unknown := cerrors.New(cerrors.NotFound, "unknown or expired upload token")

	u, ok := m.uploads.find(token)
	// A v2 upload URL is good only under the project it was made for.
	if !ok || (u.project != "" && scope.ProjectOr(ctx, u.project) != u.project) {
		return unknown
	}

	if u.project != "" && m.objects != nil {
		stored, err := m.storeUpload(ctx, u.project, token, code)
		if err != nil {
			return err
		}

		// The bucket holds the bytes, so the slot stays empty, also of an earlier
		// upload.
		if stored {
			m.uploads.replace(token, memstore.Body{})

			return nil
		}
	}

	if !m.uploads.replace(token, memstore.NewBody(code)) {
		return unknown
	}

	return nil
}

// storeUpload writes an uploaded source to its bucket, which the first upload of
// a project creates. It reports false when the project id cannot be part of a
// bucket name, such as one with "google" in it: the upload then stays with the
// function service.
func (m *Mock) storeUpload(ctx context.Context, project, token string, code []byte) (bool, error) {
	target := gen2UploadSource(project, token)
	ctx = scope.WithProject(ctx, project)

	err := m.objects.CreateBucket(ctx, target.Bucket)

	switch {
	case cerrors.IsInvalidArgument(err):
		return false, nil
	case cerrors.IsAlreadyExists(err):
		if owned := m.checkUploadBucket(ctx, project, target.Bucket); owned != nil {
			return false, owned
		}
	case err != nil:
		return false, err
	}

	return true, m.objects.PutObject(ctx, target.Bucket, target.Object, code, "application/zip", nil)
}

// bucketOwner is an ObjectStore that knows the project of a bucket.
type bucketOwner interface {
	BucketProject(ctx context.Context, name string) (string, error)
}

// checkUploadBucket refuses the upload bucket of a project when another project
// holds its name.
func (m *Mock) checkUploadBucket(ctx context.Context, project, bucket string) error {
	store, ok := m.objects.(bucketOwner)
	if !ok {
		return nil
	}

	owner, err := store.BucketProject(ctx, bucket)
	if err != nil {
		return err
	}

	if owner != "" && owner != project {
		return cerrors.Newf(cerrors.PermissionDenied, "bucket %s belongs to another project", bucket)
	}

	return nil
}

// TakeUpload implements driver.SourceUploads.
func (m *Mock) TakeUpload(_ context.Context, token string) ([]byte, error) {
	code := m.uploads.take(token).Bytes()
	if len(code) == 0 {
		return nil, cerrors.New(cerrors.InvalidArgument, "unknown or already-consumed sourceUploadUrl")
	}

	return code, nil
}

// checkArchive refuses a deploy from an empty sourceArchiveUrl object.
func checkArchive(cfg *driver.FunctionConfig) error {
	if cfg.SourceArchiveURL == "" || len(cfg.Code) > 0 {
		return nil
	}

	return cerrors.Newf(cerrors.InvalidArgument, "sourceArchiveUrl %q resolves to an empty object", cfg.SourceArchiveURL)
}
