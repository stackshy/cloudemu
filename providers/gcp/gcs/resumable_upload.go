package gcs

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

// resumableUploadTTL is how long a session URI works, as in Cloud Storage.
const resumableUploadTTL = 7 * 24 * time.Hour

var _ driver.ResumableUploads = (*Mock)(nil)

// resumableUploads holds the open sessions by ID.
type resumableUploads struct {
	mu       sync.Mutex
	sessions map[string]*resumableUpload
}

// resumableUpload is an open session. target never changes, so a snapshot may
// share it.
type resumableUpload struct {
	target    *driver.ResumableUpload
	body      memstore.Body
	created   time.Time
	expiresAt time.Time
	sealed    bool
}

// resumableUploadSnapshot is an open session in a snapshot.
type resumableUploadSnapshot struct {
	Target    *driver.ResumableUpload `json:"target"`
	Body      *snapshot.BodyRef       `json:"body"`
	Created   time.Time               `json:"created"`
	ExpiresAt time.Time               `json:"expiresAt"`
	Sealed    bool                    `json:"sealed,omitempty"`
}

func noResumableSession() error {
	return cerrors.New(cerrors.NotFound, "resumable upload session not found")
}

// getLocked returns the open session of id. Callers hold s.mu.
func (s *resumableUploads) getLocked(id string, now time.Time) (*resumableUpload, error) {
	u, ok := s.sessions[id]
	if !ok || !now.Before(u.expiresAt) {
		return nil, noResumableSession()
	}

	return u, nil
}

// putLocked adds a session. Callers hold s.mu.
func (s *resumableUploads) putLocked(id string, u *resumableUpload) {
	if s.sessions == nil {
		s.sessions = map[string]*resumableUpload{}
	}

	s.sessions[id] = u
}

// take removes and returns the open session of id.
func (s *resumableUploads) take(id string, now time.Time) (*resumableUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u, err := s.getLocked(id, now)
	delete(s.sessions, id)

	return u, err
}

func (s *resumableUploads) snapshot(bodies *snapshot.Bodies) map[string]*resumableUploadSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.sessions) == 0 {
		return nil
	}

	out := make(map[string]*resumableUploadSnapshot, len(s.sessions))
	for id, u := range s.sessions {
		out[id] = &resumableUploadSnapshot{
			Target: u.target, Body: bodies.Ref(u.body), Created: u.created, ExpiresAt: u.expiresAt, Sealed: u.sealed,
		}
	}

	return out
}

// restore adds the saved sessions. One whose bytes were left out of the
// snapshot holds none, so its client sends them again from the start.
func (s *resumableUploads) restore(seg *snapshot.Segment, saved map[string]*resumableUploadSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for id, u := range saved {
		body, omitted, err := seg.Body(*u.Body)
		if err != nil {
			return fmt.Errorf("resumable upload %s: %w", id, err)
		}

		s.putLocked(id, &resumableUpload{
			target: u.Target, body: body, created: u.Created, expiresAt: u.ExpiresAt, sealed: u.Sealed && !omitted,
		})
	}

	return nil
}

// StartResumableUpload implements driver.ResumableUploads. It also drops the
// sessions that expired.
func (m *Mock) StartResumableUpload(ctx context.Context, up *driver.ResumableUpload) (string, error) {
	if up == nil {
		return "", cerrors.New(cerrors.InvalidArgument, "missing resumable upload target")
	}

	if _, err := m.GetBucketGCS(ctx, up.Bucket); err != nil {
		return "", err
	}

	if err := validateNewObject(up.Key, &up.Attrs); err != nil {
		return "", err
	}

	id := idgen.GenerateID("resumable-")
	now := m.opts.Clock.Now()
	target, _ := memstore.CloneTree(up).(*driver.ResumableUpload)

	m.resumables.mu.Lock()
	defer m.resumables.mu.Unlock()

	for old, u := range m.resumables.sessions {
		if !now.Before(u.expiresAt) {
			delete(m.resumables.sessions, old)
		}
	}

	m.resumables.putLocked(id, &resumableUpload{target: target, created: now, expiresAt: now.Add(resumableUploadTTL)})

	return id, nil
}

// AppendResumableUpload is the offset-only API: data whose offset is not the
// end of what the session holds is dropped.
func (m *Mock) AppendResumableUpload(_ context.Context, id string, offset int64, data []byte) (int64, error) {
	m.resumables.mu.Lock()
	defer m.resumables.mu.Unlock()

	u, err := m.resumables.getLocked(id, m.opts.Clock.Now())
	if err != nil {
		return 0, err
	}

	if offset == u.body.Len() && len(data) > 0 {
		if u.sealed {
			return 0, noResumableSession()
		}

		u.body = u.body.Append(data)
	}

	return u.body.Len(), nil
}

// AppendResumableChunk checks the range against the actual session and
// appends only the part not held yet. A deferred take may fail or be retried,
// so seal the completed bytes under the same lock as the append.
//
//cloudemu:name AppendResumableUpload
func (m *Mock) AppendResumableChunk(
	_ context.Context, id string, chunk *driver.GCSUploadChunk, data []byte,
) (*driver.ResumableProgress, error) {
	m.resumables.mu.Lock()
	defer m.resumables.mu.Unlock()

	u, err := m.resumables.getLocked(id, m.opts.Clock.Now())
	if err != nil {
		return nil, err
	}

	complete, err := u.appendChunk(chunk, data)
	if err != nil {
		return nil, err
	}

	result := &driver.ResumableProgress{Stored: u.body.Len(), Complete: complete}
	if !complete {
		return result, nil
	}

	if chunk != nil && chunk.DeferTake {
		u.sealed = true

		return result, nil
	}

	delete(m.resumables.sessions, id)

	result.Target, _ = memstore.CloneTree(u.target).(*driver.ResumableUpload)
	result.Data = u.body.Bytes()

	return result, nil
}

// appendChunk reports whether the session now holds the entire object.
func (u *resumableUpload) appendChunk(chunk *driver.GCSUploadChunk, data []byte) (bool, error) {
	held, size := u.body.Len(), int64(len(data))

	if err := checkUploadChunk(chunk, size, held); err != nil {
		return false, err
	}

	start, total := int64(0), size
	if chunk != nil {
		start, total = chunk.Start, chunk.Total
		if chunk.OpenEnd && total < 0 {
			total = start + size
		}
	}

	if overlap := held - start; overlap >= 0 && overlap < size {
		if u.sealed {
			return false, noResumableSession()
		}

		u.body = u.body.Append(data[overlap:])
	}

	return u.body.Len() == total, nil
}

func checkUploadChunk(chunk *driver.GCSUploadChunk, size, held int64) error {
	if chunk == nil {
		if held > size {
			return cerrors.Newf(cerrors.InvalidArgument,
				"Invalid request. The upload already holds %d byte(s), more than the %d byte(s) of the object in the request body.", held, size)
		}

		return nil
	}

	return checkDeclaredRange(chunk, size, held)
}

func checkDeclaredRange(chunk *driver.GCSUploadChunk, size, held int64) error {
	if chunk.Start < 0 || chunk.Total < -1 || chunk.Start > math.MaxInt64-size {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid Content-Range %q.", chunk.ContentRange)
	}

	if !chunk.OpenEnd && chunk.End != chunk.Start+size-1 {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid request. There were %d byte(s) in the request body. "+
			"There should have been %d byte(s) according to the Content-Range header %q.", size, chunk.End-chunk.Start+1, chunk.ContentRange)
	}

	if chunk.Total >= 0 && chunk.Start+size > chunk.Total {
		return cerrors.Newf(cerrors.InvalidArgument, "Invalid request. The end exceeds the total in Content-Range %q.", chunk.ContentRange)
	}

	if chunk.Total >= 0 && held > chunk.Total {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid request. The upload already holds %d byte(s), more than Content-Range %q declares.", held, chunk.ContentRange)
	}

	return nil
}

// TakeResumableUpload implements driver.ResumableUploads.
func (m *Mock) TakeResumableUpload(_ context.Context, id string) (*driver.ResumableUpload, []byte, error) {
	u, err := m.resumables.take(id, m.opts.Clock.Now())
	if err != nil {
		return nil, nil, err
	}

	target, _ := memstore.CloneTree(u.target).(*driver.ResumableUpload)

	return target, u.body.Bytes(), nil
}

// CancelResumableUpload implements driver.ResumableUploads.
func (m *Mock) CancelResumableUpload(_ context.Context, id string) error {
	_, err := m.resumables.take(id, m.opts.Clock.Now())

	return err
}
