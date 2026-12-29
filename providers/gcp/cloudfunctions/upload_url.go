package cloudfunctions

import (
	"context"
	"crypto/rand"
	"slices"
	"sync"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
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
}

// uploadSnapshot is an open upload slot in a snapshot.
type uploadSnapshot struct {
	Token string            `json:"token"`
	Code  *snapshot.BodyRef `json:"code"`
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

	if _, ok := s.takeLocked(token); !ok {
		return false
	}

	s.slots = append(s.slots, sourceUpload{token: token, code: code})

	return true
}

// take returns the code of the slot of token and drops the slot. An unknown
// token has no code.
func (s *sourceUploads) take(token string) memstore.Body {
	s.mu.Lock()
	defer s.mu.Unlock()

	code, _ := s.takeLocked(token)

	return code
}

func (s *sourceUploads) takeLocked(token string) (memstore.Body, bool) {
	i := slices.IndexFunc(s.slots, func(u sourceUpload) bool { return u.token == token })
	if i < 0 {
		return memstore.Body{}, false
	}

	code := s.slots[i].code
	s.slots = slices.Delete(s.slots, i, i+1)

	return code, true
}

func (s *sourceUploads) snapshot(bodies *snapshot.Bodies) []uploadSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]uploadSnapshot, 0, len(s.slots))
	for _, u := range s.slots {
		out = append(out, uploadSnapshot{Token: u.token, Code: bodies.Ref(u.code)})
	}

	return out
}

// GenerateUploadURL implements driver.SourceUploads.
func (m *Mock) GenerateUploadURL(_ context.Context) (string, error) {
	token := rand.Text()
	m.uploads.put(sourceUpload{token: token})

	return token, nil
}

// PutUpload implements driver.SourceUploads.
func (m *Mock) PutUpload(_ context.Context, token string, code []byte) error {
	if !m.uploads.replace(token, memstore.NewBody(code)) {
		return cerrors.New(cerrors.NotFound, "unknown or expired upload token")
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
