package ecr

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

// This file is the provider half of the registry v2 (OCI distribution) data
// plane that `docker push` / `docker pull` speak: a content-addressed layer
// store per repository and the resumable upload sessions that fill it. The
// layer bytes are what the JSON control plane never held. The operations are
// AWS-specific, so the server reaches them by type assertion rather than
// through the portable ContainerRegistry driver.
//
// Errors carry the ECR exception names the legacy JSON layer operations use
// (LayersNotFoundException, UploadNotFoundException, InvalidLayerException,
// InvalidLayerPartException), so the v2 handler and any later JSON surface map
// the same provider errors.

// uploadSessionTTL is how long an upload session lives. Registries purge
// abandoned uploads; the reference registry (distribution) does so after a
// week. An expired session is BLOB_UPLOAD_UNKNOWN to the client, which then
// restarts the upload.
const uploadSessionTTL = 7 * 24 * time.Hour

// noRangeStart is the start offset UploadLayerPart takes when the client sent
// no Content-Range: the chunk is appended at the session's current offset.
const noRangeStart = -1

// Presigned S3-style layer download URL parameters. Real ECR issues 1-hour
// (3600 s) presigned URLs against prod-<region>-starport-layer-bucket.
const (
	defaultDownloadURLTTL   = time.Hour
	maxPresignTTL           = 7 * 24 * time.Hour
	maxPresignClockSkew     = 5 * time.Minute
	presignKeyBytes         = 32
	presignAlgorithm        = "AWS4-HMAC-SHA256"
	presignSignedHeaders    = "host"
	presignDateFormat       = "20060102T150405Z"
	presignScopeDateFormat  = "20060102"
	presignCredentialUser   = "cloudemu"
	presignServiceS3        = "s3"
	presignTerminator       = "aws4_request"
	presignQueryBase        = 10
	starportBucketPrefix    = "prod-"
	starportBucketSuffix    = "-starport-layer-bucket"
	defaultPresignRegion    = "us-east-1"
	sha256DigestPrefix      = "sha256:"
	sha256HexLength         = 64
	registryIDLength        = 12
	errMsgAccessDenied      = "Access Denied"
	errMsgSignatureMismatch = "The request signature we calculated does not match the signature you provided."
)

// uploadSession is one in-flight resumable blob upload. Its bytes are
// accumulated in buf and hashed once, when the upload completes. It expires
// uploadSessionTTL after startedAt, and ends with its repository.
type uploadSession struct {
	repository string
	// blobs is the blob store of the repository instance that opened the
	// session. A completed upload is stored only while it is still the blob
	// store of the live repository of that name, so a delete and re-create in
	// between cannot receive it. Clones of the repository share it.
	blobs *memstore.Store[memstore.Body] //clonegen:share
	// buf only grows by append under the uploads store's lock, so clones may
	// share it: a holder of an older clone never reads past its own length.
	buf       []byte //clonegen:share
	startedAt time.Time
}

// LookupImage returns an image's details by tag or digest without recording a
// pull. The registry v2 HEAD manifest request uses it: a client probing whether
// a tag exists has not pulled the image. A missing repository fails with
// RepositoryNotFoundException and a missing image with ImageNotFoundException.
func (m *Mock) LookupImage(_ context.Context, repository, reference string) (*driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return nil, err
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, apiErrf(excImageNotFound, "image %q not found in repository %q", reference, repository)
	}

	result := img.detail

	return &result, nil
}

// repoLocked returns the repository or a RepositoryNotFoundException. m.mu
// must be held.
func (m *Mock) repoLocked(repository string) (*repoData, error) {
	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, apiErrf(excRepositoryNotFound, "repository %q not found", repository)
	}

	return rd, nil
}

// StatBlob returns the size of a layer stored in repository.
func (m *Mock) StatBlob(_ context.Context, repository, digest string) (int64, error) {
	data, err := m.blob(repository, digest)
	if err != nil {
		return 0, err
	}

	return int64(len(data)), nil
}

// GetBlob returns a copy of the bytes of a layer stored in repository.
func (m *Mock) GetBlob(_ context.Context, repository, digest string) ([]byte, error) {
	return m.blob(repository, digest)
}

func (m *Mock) blob(repository, digest string) ([]byte, error) {
	body, err := m.blobBody(repository, digest)
	if err != nil {
		return nil, err
	}

	return body.Bytes(), nil
}

func (m *Mock) blobBody(repository, digest string) (memstore.Body, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return memstore.Body{}, err
	}

	body, ok := rd.blobs.Get(digest)
	if !ok {
		return memstore.Body{}, apiErrf(excLayersNotFound, "layer %q not found in repository %q", digest, repository)
	}

	return body, nil
}

// missingBlobs returns the digests, in order, that repository does not hold. A
// manifest push uses it to refuse a manifest whose layers were never uploaded.
func (m *Mock) missingBlobs(repository string, digests []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.missingBlobsLocked(repository, digests)
}

// missingBlobsLocked is missingBlobs for a caller that holds m.mu.
func (m *Mock) missingBlobsLocked(repository string, digests []string) ([]string, error) {
	rd, err := m.repoLocked(repository)
	if err != nil {
		return nil, err
	}

	var missing []string

	for _, d := range digests {
		if !rd.blobs.Has(d) {
			missing = append(missing, d)
		}
	}

	return missing, nil
}

// MountBlob links a layer that repository from already holds into repository
// (a cross-repository mount), returning its size. It fails with
// LayersNotFoundException when from does not hold the layer, which the client
// answers by uploading the layer instead.
func (m *Mock) MountBlob(_ context.Context, repository, from, digest string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return 0, err
	}

	src, ok := m.repos.Get(from)
	if !ok {
		return 0, apiErrf(excLayersNotFound, "layer %q not found in repository %q", digest, from)
	}

	body, ok := src.blobs.Get(digest)
	if !ok {
		return 0, apiErrf(excLayersNotFound, "layer %q not found in repository %q", digest, from)
	}

	rd.blobs.Set(digest, body)

	return body.Len(), nil
}

// PutBlob stores data as a layer of repository in one step (a monolithic
// upload). digest must be the sha256 of data.
func (m *Mock) PutBlob(_ context.Context, repository, digest string, data []byte) (int64, error) {
	if err := checkLayerDigest(digest, data); err != nil {
		return 0, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return 0, err
	}

	rd.blobs.Set(digest, memstore.NewBody(data))

	return int64(len(data)), nil
}

// StartLayerUpload opens a resumable upload session in repository and returns
// its id.
func (m *Mock) StartLayerUpload(_ context.Context, repository string) (string, error) {
	m.purgeExpiredUploads()

	// The repository check and the session create happen under m.mu, the lock
	// DeleteRepository holds while it drops the repository's sessions, so a
	// concurrent delete either sees this session or makes this call fail.
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return "", err
	}

	id := idgen.UUID()
	m.uploads.Set(id, &uploadSession{repository: repository, blobs: rd.blobs, startedAt: m.opts.Clock.Now()})

	return id, nil
}

// UploadLayerPart appends data to an upload session and returns the new
// offset (the number of bytes received). A start other than noRangeStart must
// equal the current offset; chunks arrive in order.
func (m *Mock) UploadLayerPart(_ context.Context, repository, uploadID string, start int64, data []byte) (int64, error) {
	var (
		offset int64
		perr   error
	)

	now := m.opts.Clock.Now()

	found := m.uploads.Update(uploadID, func(s *uploadSession) *uploadSession {
		if s.repository != repository || s.expired(now) {
			perr = uploadNotFound(uploadID, repository)
			return s
		}

		if start != noRangeStart && start != int64(len(s.buf)) {
			perr = apiErrInvalidf(excInvalidLayerPart,
				"layer part starts at byte %d but the upload has %d bytes", start, len(s.buf))
			offset = int64(len(s.buf))

			return s
		}

		s.buf = append(s.buf, data...)
		offset = int64(len(s.buf))

		return s
	})
	if !found {
		return 0, uploadNotFound(uploadID, repository)
	}

	return offset, perr
}

// LayerUploadStatus returns how many bytes an upload session has received.
func (m *Mock) LayerUploadStatus(_ context.Context, repository, uploadID string) (int64, error) {
	s, ok := m.session(repository, uploadID, false)
	if !ok {
		return 0, uploadNotFound(uploadID, repository)
	}

	return int64(len(s.buf)), nil
}

// CancelLayerUpload discards an upload session.
func (m *Mock) CancelLayerUpload(_ context.Context, repository, uploadID string) error {
	if _, ok := m.session(repository, uploadID, true); !ok {
		return uploadNotFound(uploadID, repository)
	}

	return nil
}

// CompleteLayerUpload appends a final chunk (which may be empty), checks that
// the whole upload hashes to digest, and stores it as a layer of repository.
// The session ends either way once the digest is checked; a mismatched digest
// fails with InvalidLayerException and the client restarts the upload.
func (m *Mock) CompleteLayerUpload(_ context.Context, repository, uploadID, digest string, data []byte) (int64, error) {
	m.purgeExpiredUploads()

	s, ok := m.session(repository, uploadID, true)
	if !ok {
		return 0, uploadNotFound(uploadID, repository)
	}

	// The session is gone, so its buffer is ours to extend in place rather
	// than copy (a large layer would otherwise be held twice).
	full := append(s.buf, data...) //nolint:gocritic // appendAssign: the buffer is no longer shared.
	if err := checkLayerDigest(digest, full); err != nil {
		return 0, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if rd, live := m.repos.Get(repository); !live || rd.blobs != s.blobs {
		return 0, uploadNotFound(uploadID, repository)
	}

	s.blobs.Set(digest, memstore.NewBody(full))

	return int64(len(full)), nil
}

// session returns a copy of an upload session of repository, removing the
// session when end is set. ok is false when no such live session exists,
// including one that belongs to another repository; an expired session is
// removed. The check and the removal happen under one store lock, so a
// session is completed once.
func (m *Mock) session(repository, uploadID string, end bool) (out uploadSession, ok bool) {
	now := m.opts.Clock.Now()

	m.uploads.UpdateOrDelete(uploadID, func(s *uploadSession) (*uploadSession, bool) {
		if s.repository != repository {
			return s, true
		}

		if s.expired(now) {
			return s, false
		}

		out, ok = *s, true

		return s, !end
	})

	return out, ok
}

// expired reports whether the session has outlived uploadSessionTTL.
func (s *uploadSession) expired(now time.Time) bool {
	return now.Sub(s.startedAt) >= uploadSessionTTL
}

// purgeExpiredUploads drops every expired upload session.
func (m *Mock) purgeExpiredUploads() {
	now := m.opts.Clock.Now()

	for id := range m.uploads.Filter(func(_ string, s *uploadSession) bool { return s.expired(now) }) {
		m.uploads.UpdateOrDelete(id, func(cur *uploadSession) (*uploadSession, bool) { return cur, !cur.expired(now) })
	}
}

// dropUploads ends every upload session of repository, or of every repository
// when repository is "". A session belongs to the repository that opened it, so
// it must not outlive a delete and complete into a re-created repository of
// the same name.
func (m *Mock) dropUploads(repository string) {
	stale := m.uploads.Filter(func(_ string, s *uploadSession) bool {
		return repository == "" || s.repository == repository
	})

	for id := range stale {
		m.uploads.Delete(id)
	}
}

// imageBlobRefs is the part of an image manifest that names blobs: its config
// and its layers. An image index names other manifests, not blobs.
type imageBlobRefs struct {
	Config *struct {
		Digest string `json:"digest"`
	} `json:"config"`
	Layers []struct {
		Digest string `json:"digest"`
	} `json:"layers"`
}

// blobsOf returns the digests of the blobs an image references: its manifest's
// config and layers, and the layers recorded by PutImage.
func blobsOf(img *imageData) map[string]bool {
	refs := make(map[string]bool, len(img.layers)+1)

	for _, l := range img.layers {
		refs[l.Digest] = true
	}

	var doc imageBlobRefs
	if json.Unmarshal([]byte(img.detail.Manifest), &doc) == nil {
		if doc.Config != nil {
			refs[doc.Config.Digest] = true
		}

		for _, l := range doc.Layers {
			refs[l.Digest] = true
		}
	}

	return refs
}

// releaseBlobs drops the blobs a deleted image referenced that no remaining
// image of the repository still references, as real ECR garbage-collects
// unreferenced layers. Blobs no image has referenced yet (a push in progress,
// uploaded before its manifest) are kept. m.mu must be held.
func releaseBlobs(rd *repoData, gone *imageData) {
	candidates := blobsOf(gone)
	if len(candidates) == 0 || rd.blobs.Len() == 0 {
		return
	}

	for _, img := range rd.images.All() {
		for d := range blobsOf(img) {
			delete(candidates, d)
		}
	}

	for d := range candidates {
		rd.blobs.Delete(d)
	}
}

// checkLayerDigest reports InvalidLayerException unless digest is the sha256
// digest of data.
func checkLayerDigest(digest string, data []byte) error {
	got := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	if digest != got {
		return apiErrInvalidf(excInvalidLayer, "layer digest %q does not match the uploaded content digest %q", digest, got)
	}

	return nil
}

func uploadNotFound(uploadID, repository string) error {
	return apiErrf(excUploadNotFound, "upload %q not found in repository %q", uploadID, repository)
}

// newBlobStore returns an empty per-repository layer store.
func newBlobStore() *memstore.Store[memstore.Body] {
	return memstore.New[memstore.Body]()
}

// newPresignKey generates a random HMAC key for signing layer download URLs.
func newPresignKey() []byte {
	key := make([]byte, presignKeyBytes)
	_, _ = rand.Read(key)

	return key
}

// downloadKey returns the current presign key. The key is replaced as a whole and
// never changed in place, so the caller may use it without the lock.
func (m *Mock) downloadKey() []byte {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.presignKey
}

// PresignLayerDownload is PresignBlobDownload for the GetDownloadUrlForLayer
// API, which refuses a layer that no image of the repository references.
func (m *Mock) PresignLayerDownload(
	ctx context.Context, registryID, repository, digest string,
) (string, url.Values, error) {
	path, query, err := m.PresignBlobDownload(ctx, registryID, repository, digest)
	if err != nil {
		return "", nil, err
	}

	if err := m.checkLayerInImage(repository, digest); err != nil {
		return "", nil, err
	}

	return path, query, nil
}

// checkLayerInImage reports LayerInaccessibleException unless an image of
// repository references digest.
func (m *Mock) checkLayerInImage(repository, digest string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.repoLocked(repository)
	if err != nil {
		return err
	}

	for _, img := range rd.images.All() {
		if blobsOf(img)[digest] {
			return nil
		}
	}

	return apiErrInvalidf(excLayerInaccessible,
		"layer %q in repository %q is not available because it is not associated with an image", digest, repository)
}

// PresignBlobDownload validates repository/digest (and optional registryID),
// confirms the layer exists, and returns the S3-style starport bucket path and
// time-limited HMAC-signed query parameters for downloading it.
func (m *Mock) PresignBlobDownload(
	ctx context.Context, registryID, repository, digest string,
) (string, url.Values, error) {
	if err := validateDownloadParams(registryID, repository, digest); err != nil {
		return "", nil, err
	}

	if registryID != "" && registryID != m.opts.AccountID {
		return "", nil, apiErrf(excRepositoryNotFound,
			"repository %q not found in registry %q", repository, registryID)
	}

	if _, err := m.StatBlob(ctx, repository, digest); err != nil {
		return "", nil, err
	}

	region := m.opts.Region
	if region == "" {
		region = defaultPresignRegion
	}

	accountID := m.opts.AccountID
	now := m.opts.Clock.Now().UTC()
	amzDate := now.Format(presignDateFormat)
	scopeDate := now.Format(presignScopeDateFormat)
	credential := presignCredentialUser + "/" + scopeDate + "/" + region + "/" + presignServiceS3 + "/" + presignTerminator
	expires := strconv.FormatInt(int64(defaultDownloadURLTTL/time.Second), presignQueryBase)
	sig := signBlobDownload(m.downloadKey(), accountID, region, repository, digest, credential, amzDate, expires)

	path := "/" + starportBucketPrefix + region + starportBucketSuffix + "/" + accountID + "/" + repository + "/blobs/" + digest
	query := url.Values{
		"X-Amz-Algorithm":     {presignAlgorithm},
		"X-Amz-Credential":    {credential},
		"X-Amz-Date":          {amzDate},
		"X-Amz-Expires":       {expires},
		"X-Amz-SignedHeaders": {presignSignedHeaders},
		"X-Amz-Signature":     {sig},
	}

	return path, query, nil
}

// GetSignedBlob verifies a presigned layer download request (signature, scope,
// and expiry against the mock's clock) and returns the blob bytes.
func (m *Mock) GetSignedBlob(
	_ context.Context, region, accountID, repository, digest string, query url.Values,
) ([]byte, error) {
	if accountID == "" || accountID != m.opts.AccountID || validateRepositoryName(repository) != nil || !isValidDigest(digest) {
		return nil, cerrors.New(cerrors.PermissionDenied, errMsgAccessDenied)
	}

	if err := m.verifySignedQuery(region, accountID, repository, digest, query); err != nil {
		return nil, err
	}

	return m.blob(repository, digest)
}

func (m *Mock) verifySignedQuery(region, accountID, repository, digest string, query url.Values) error {
	p, err := parsePresignedQuery(region, query)
	if err != nil {
		return err
	}

	expectedSig := signBlobDownloadBytes(m.downloadKey(), accountID, region, repository, digest, p.cred, p.amzDate, p.expiresRaw)
	if !hmac.Equal(p.sig, expectedSig) {
		return cerrors.New(cerrors.PermissionDenied, errMsgSignatureMismatch)
	}

	return verifyPresignedWindow(p.issuedAt, p.secs, m.opts.Clock.Now().UTC())
}

type parsedPresign struct {
	cred       string
	amzDate    string
	expiresRaw string
	sig        []byte
	issuedAt   time.Time
	secs       int64
}

func parsePresignedQuery(region string, query url.Values) (parsedPresign, error) {
	cred := query.Get("X-Amz-Credential")
	amzDate := query.Get("X-Amz-Date")
	expiresRaw := query.Get("X-Amz-Expires")
	sigHex := query.Get("X-Amz-Signature")

	if !hasValidPresignHeaders(query, cred, amzDate, sigHex) {
		return parsedPresign{}, cerrors.New(cerrors.PermissionDenied, errMsgAccessDenied)
	}

	issuedAt, secs, err := parsePresignedTiming(amzDate, expiresRaw)
	if err != nil {
		return parsedPresign{}, err
	}

	wantCred := presignCredentialUser + "/" + issuedAt.Format(presignScopeDateFormat) + "/" +
		region + "/" + presignServiceS3 + "/" + presignTerminator
	if cred != wantCred {
		return parsedPresign{}, cerrors.New(cerrors.PermissionDenied, "The credential scope does not match.")
	}

	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return parsedPresign{}, cerrors.New(cerrors.PermissionDenied, errMsgSignatureMismatch)
	}

	return parsedPresign{
		cred: cred, amzDate: amzDate, expiresRaw: expiresRaw,
		sig: sig, issuedAt: issuedAt, secs: secs,
	}, nil
}

func hasValidPresignHeaders(query url.Values, cred, amzDate, sigHex string) bool {
	return query.Get("X-Amz-Algorithm") == presignAlgorithm &&
		query.Get("X-Amz-SignedHeaders") == presignSignedHeaders &&
		cred != "" && amzDate != "" && sigHex != ""
}

func parsePresignedTiming(amzDate, expiresRaw string) (time.Time, int64, error) {
	issuedAt, err := time.Parse(presignDateFormat, amzDate)
	if err != nil {
		return time.Time{}, 0, cerrors.New(cerrors.PermissionDenied, errMsgAccessDenied)
	}

	secs, err := strconv.ParseInt(expiresRaw, presignQueryBase, 64)
	if err != nil || secs < 1 || secs > int64(maxPresignTTL/time.Second) {
		return time.Time{}, 0, cerrors.New(cerrors.PermissionDenied, errMsgAccessDenied)
	}

	return issuedAt, secs, nil
}

func verifyPresignedWindow(issuedAt time.Time, secs int64, now time.Time) error {
	if now.Before(issuedAt.Add(-maxPresignClockSkew)) {
		return cerrors.New(cerrors.PermissionDenied, "Signature not yet current.")
	}

	if !now.Before(issuedAt.Add(time.Duration(secs) * time.Second)) {
		return cerrors.New(cerrors.PermissionDenied, "Request has expired")
	}

	return nil
}

func validateDownloadParams(registryID, repository, digest string) error {
	if registryID != "" && !isValidRegistryID(registryID) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid parameter at 'registryId' failed to satisfy constraint: 'must be a 12-digit AWS account ID'")
	}

	if err := validateRepositoryName(repository); err != nil {
		return err
	}

	if !isValidDigest(digest) {
		return cerrors.Newf(cerrors.InvalidArgument,
			"Invalid parameter at 'layerDigest' failed to satisfy constraint: 'must be a sha256 digest'")
	}

	return nil
}

func isValidRegistryID(s string) bool {
	if len(s) != registryIDLength {
		return false
	}

	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

func isValidDigest(s string) bool {
	hexPart, ok := strings.CutPrefix(s, sha256DigestPrefix)
	if !ok || len(hexPart) != sha256HexLength {
		return false
	}

	for i := range len(hexPart) {
		c := hexPart[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}

	return true
}

func signBlobDownload(key []byte, accountID, region, repository, digest, credential, amzDate, expires string) string {
	return hex.EncodeToString(signBlobDownloadBytes(key, accountID, region, repository, digest, credential, amzDate, expires))
}

func signBlobDownloadBytes(key []byte, accountID, region, repository, digest, credential, amzDate, expires string) []byte {
	mac := hmac.New(sha256.New, key)
	payload := strings.Join([]string{accountID, region, repository, digest, credential, amzDate, expires}, "\n")
	_, _ = mac.Write([]byte(payload))

	return mac.Sum(nil)
}
