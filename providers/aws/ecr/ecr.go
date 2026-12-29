// Package ecr provides an in-memory mock implementation of AWS Elastic Container Registry.
package ecr

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	defaultMediaType       = "application/vnd.docker.distribution.manifest.v2+json"
	mutableTag             = "MUTABLE"
	immutableTag           = "IMMUTABLE"
	immutableWithExclusion = "IMMUTABLE_WITH_EXCLUSION"
	mutableWithExclusion   = "MUTABLE_WITH_EXCLUSION"
	scanStatusComplete     = "COMPLETE"
	scanStatusInProgress   = "IN_PROGRESS"

	encryptionAES256  = "AES256"
	encryptionKMS     = "KMS"
	encryptionKMSDSSE = "KMS_DSSE"
)

// The driver interfaces Mock implements.
var (
	_ driver.ContainerRegistry           = (*Mock)(nil)
	_ driver.RepositoryCreationTemplates = (*Mock)(nil)
	_ driver.TemplateRepositoryCreator   = (*Mock)(nil)
	_ driver.RepositoryPolicies          = (*Mock)(nil)
	_ driver.TagMutabilitySetter         = (*Mock)(nil)
	_ driver.ScanOnPushSetter            = (*Mock)(nil)
	_ driver.RepositoryTagger            = (*Mock)(nil)
	_ driver.LifecyclePolicyPreviewer    = (*Mock)(nil)
	_ driver.ImageScanFindingsReader     = (*Mock)(nil)
	_ driver.RegistryPolicies            = (*Mock)(nil)
	_ driver.RegistryReplication         = (*Mock)(nil)
	_ driver.PullThroughCacheRules       = (*Mock)(nil)
	_ driver.RegistryScanning            = (*Mock)(nil)
	_ driver.RegistryStatus              = (*Mock)(nil)
	_ driver.LayerDownloadPresigner      = (*Mock)(nil)
	_ driver.LayerAPI                    = (*Mock)(nil)
	_ driver.RegistryDataPlane           = (*Mock)(nil)
)

type imageData struct {
	detail driver.ImageDetail
	layers []driver.LayerInfo
}

type repoData struct {
	info   driver.Repository
	images *memstore.Store[*imageData] //clonegen:share
	// blobs holds the layer and config blobs pushed through the registry v2
	// API, keyed by digest. Blobs are content-addressed, so a cross-repository
	// mount shares the same (never modified) byte slice.
	blobs         *memstore.Store[memstore.Body]      //clonegen:share
	scans         *memstore.Store[*driver.ScanResult] //clonegen:share
	policy        *driver.LifecyclePolicy
	repoPolicy    string // resource (permissions) policy JSON, set via SetRepositoryPolicy
	scanOnPush    bool
	tagMutability string
}

// Mock is an in-memory mock implementation of the AWS ECR service.
type Mock struct {
	mu         sync.Mutex
	repos      *memstore.Store[*repoData]
	opts       *config.Options
	monitoring mondriver.Monitoring
	// events publishes image push/delete actions to the EventBridge default
	// bus; inactive until wired by the provider.
	events awsevents.Emitter

	// Registry-level (not per-repository) state. These back the AWS ECR
	// registry-scoped operations (replication, pull-through cache, registry
	// scanning configuration, registry policy, account settings), all guarded by
	// mu. They are plain fields rather than memstore.Store because the surface is
	// small and singular per registry.
	registryPolicy  string
	replication     *driver.ReplicationConfiguration
	pullThrough     map[string]*driver.PullThroughCacheRule
	registryScan    *driver.RegistryScanningConfiguration
	accountSettings map[string]string
	// templates holds the repository creation templates keyed by prefix
	// ("ROOT" or the prefix without a trailing slash).
	templates map[string]*driver.RepositoryCreationTemplate

	// scanWindows and previewWindows hold the IN_PROGRESS to COMPLETE settle
	// windows of image scans (keyed repository@digest) and lifecycle policy
	// previews (keyed by repository). Inactive unless config.AsyncSettle is on.
	scanWindows    *settle.Set
	previewWindows *settle.Set
	// previews is the latest lifecycle policy preview per repository.
	previews map[string]*lifecyclePreview

	// uploads holds the registry v2 resumable blob upload sessions, keyed by
	// upload id. They are wire-flow state and are not snapshotted.
	uploads *memstore.Store[*uploadSession]

	// tokens holds the issued authorization tokens by the hash of their password.
	tokens *memstore.Store[registryToken]

	// presignKey signs and verifies short-lived S3-style layer download URLs.
	// Restore replaces it, so read it through downloadKey.
	presignKey []byte
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

// emitPull records one image pull as the AWS/ECR RepositoryPullCount metric,
// the only metric real ECR publishes (dimension RepositoryName). Real ECR has no
// push-count metric, so pushes emit nothing.
func (m *Mock) emitPull(ctx context.Context, repository string) {
	if m.monitoring == nil {
		return
	}

	_ = m.monitoring.PutMetricData(ctx, []mondriver.MetricDatum{{
		Namespace: "AWS/ECR", MetricName: "RepositoryPullCount", Value: 1, Unit: "Count",
		Dimensions: map[string]string{"RepositoryName": repository}, Timestamp: m.opts.Clock.Now(),
	}})
}

// New creates a new ECR mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		repos:           memstore.New[*repoData](),
		opts:            opts,
		pullThrough:     make(map[string]*driver.PullThroughCacheRule),
		accountSettings: make(map[string]string),
		templates:       make(map[string]*driver.RepositoryCreationTemplate),
		scanWindows:     settle.NewSet(),
		previewWindows:  settle.NewSet(),
		previews:        make(map[string]*lifecyclePreview),
		uploads:         memstore.New[*uploadSession](),
		tokens:          memstore.New[registryToken](),
		presignKey:      newPresignKey(),
	}
}

// CreateRepository creates a new ECR repository.
func (m *Mock) CreateRepository(_ context.Context, cfg driver.RepositoryConfig) (*driver.Repository, error) {
	if err := validateRepositoryName(cfg.Name); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	repo, _, err := m.createRepositoryLocked(cfg)

	return repo, err
}

// createRepositoryLocked validates cfg and stores the new repository. m.mu must
// be held, so callers can finish configuring the repository before any reader
// sees it.
func (m *Mock) createRepositoryLocked(cfg driver.RepositoryConfig) (*driver.Repository, *repoData, error) {
	if m.repos.Has(cfg.Name) {
		return nil, nil, errors.Newf(errors.AlreadyExists, "repository %q already exists", cfg.Name)
	}

	mutability := cfg.ImageTagMutability
	if mutability == "" {
		mutability = mutableTag
	}

	if !validTagMutability(mutability) {
		return nil, nil, errors.Newf(errors.InvalidArgument,
			"invalid imageTagMutability %q; expected one of MUTABLE, IMMUTABLE, "+
				"IMMUTABLE_WITH_EXCLUSION, MUTABLE_WITH_EXCLUSION", mutability)
	}

	tags := copyTags(cfg.Tags)
	region := m.opts.Region
	uri := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s", m.opts.AccountID, region, cfg.Name)
	arn := fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s", region, m.opts.AccountID, cfg.Name)

	encType, kmsKey, err := resolveEncryption(cfg.Encryption, region, m.opts.AccountID, cfg.Name)
	if err != nil {
		return nil, nil, err
	}

	info := driver.Repository{
		Name:               cfg.Name,
		URI:                uri,
		CreatedAt:          m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:               tags,
		ImageCount:         0,
		Arn:                arn,
		RegistryID:         m.opts.AccountID,
		ImageTagMutability: mutability,
		ScanOnPush:         cfg.ImageScanOnPush,
		EncryptionType:     encType,
		KmsKey:             kmsKey,
	}

	rd := &repoData{
		info:          info,
		images:        memstore.New[*imageData](),
		blobs:         newBlobStore(),
		scans:         memstore.New[*driver.ScanResult](),
		scanOnPush:    cfg.ImageScanOnPush,
		tagMutability: mutability,
	}

	m.repos.Set(cfg.Name, rd)

	result := info

	return &result, rd, nil
}

// resolveEncryption validates and resolves a repository's encryption
// configuration, matching AWS ECR defaults: an omitted encryptionType defaults
// to AES256, and a KMS repository created without an explicit key is backed by
// the account's default AWS-managed ECR key, whose ARN ECR then reports. Real
// ECR always surfaces an encryptionConfiguration on every repository, so a
// non-empty encryptionType is always returned.
func resolveEncryption(enc *driver.EncryptionConfig, region, accountID, repo string) (encType, kmsKey string, err error) {
	var (
		reqType string
		reqKey  string
	)

	if enc != nil {
		reqType = enc.Type
		reqKey = enc.KmsKey
	}

	switch reqType {
	case "", encryptionAES256:
		if reqKey != "" {
			return "", "", errors.New(errors.InvalidArgument,
				"kmsKey should not be specified with AES256 encryption")
		}

		return encryptionAES256, "", nil
	case encryptionKMS, encryptionKMSDSSE:
		if reqKey != "" {
			return reqType, reqKey, nil
		}

		return reqType, defaultKMSKeyARN(region, accountID, repo), nil
	default:
		return "", "", errors.Newf(errors.InvalidArgument,
			"invalid encryptionType %q; expected AES256, KMS, or KMS_DSSE", reqType)
	}
}

// defaultKMSKeyARN synthesizes a stable ARN for the AWS-managed ECR key that
// backs a KMS repository created without an explicit key. It is derived from the
// repository name so every DescribeRepositories read reports the same value
// (matching real ECR, which returns the resolved CMK ARN).
func defaultKMSKeyARN(region, accountID, repo string) string {
	sum := sha256.Sum256([]byte(region + accountID + repo))
	id := fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])

	return fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", region, accountID, id)
}

// validTagMutability reports whether v is one of ECR's four imageTagMutability
// enum values. All four are accepted and round-tripped verbatim. The
// _WITH_EXCLUSION variants pair with imageTagMutabilityExclusionFilters, an
// exclusion-filter sub-surface the emulator does not model; a repository set to
// one behaves like its base setting for push-time tag checks (checkTagMutability
// treats anything other than IMMUTABLE as mutable). Anything outside the enum is
// rejected with InvalidParameterException, matching real ECR.
func validTagMutability(v string) bool {
	switch v {
	case mutableTag, immutableTag, immutableWithExclusion, mutableWithExclusion:
		return true
	default:
		return false
	}
}

// PutImageTagMutability updates a repository's image tag mutability setting.
// This is AWS-specific (not part of the portable ContainerRegistry driver), so
// the ECR wire handler reaches it via type assertion. The new value takes effect
// immediately: it is read by checkTagMutability on subsequent pushes.
func (m *Mock) PutImageTagMutability(
	_ context.Context, repository, mutability string,
) (*driver.Repository, error) {
	if !validTagMutability(mutability) {
		return nil, errors.Newf(errors.InvalidArgument,
			"invalid imageTagMutability %q; expected one of MUTABLE, IMMUTABLE, "+
				"IMMUTABLE_WITH_EXCLUSION, MUTABLE_WITH_EXCLUSION", mutability)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var result driver.Repository

	if found, _ := m.repos.Mutate(repository, func(p **repoData) error {
		rd := *p
		rd.tagMutability = mutability
		rd.info.ImageTagMutability = mutability
		result = rd.info
		result.ImageCount = rd.images.Len()

		return nil
	}); !found {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	return &result, nil
}

// PutImageScanningConfiguration updates a repository's scan-on-push setting.
// AWS-specific; reached by the ECR wire handler via type assertion.
func (m *Mock) PutImageScanningConfiguration(
	_ context.Context, repository string, scanOnPush bool,
) (*driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var result driver.Repository

	if found, _ := m.repos.Mutate(repository, func(p **repoData) error {
		rd := *p
		rd.scanOnPush = scanOnPush
		rd.info.ScanOnPush = scanOnPush
		result = rd.info
		result.ImageCount = rd.images.Len()

		return nil
	}); !found {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	return &result, nil
}

// DeleteRepository deletes an ECR repository.
func (m *Mock) DeleteRepository(_ context.Context, name string, force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	if !force && rd.images.Len() > 0 {
		return errors.Newf(errors.FailedPrecondition, "repository %q is not empty; use force to delete", name)
	}

	m.repos.Delete(name)
	m.dropUploads(name)
	delete(m.previews, name)
	m.previewWindows.Clear(name)

	for digest := range rd.scans.All() {
		m.scanWindows.Clear(scanKey(name, digest))
	}

	return nil
}

// GetRepository retrieves information about an ECR repository.
func (m *Mock) GetRepository(_ context.Context, name string) (*driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	result := rd.info
	result.ImageCount = rd.images.Len()

	return &result, nil
}

// ListRepositories lists all ECR repositories.
func (m *Mock) ListRepositories(_ context.Context) ([]driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	all := m.repos.All()
	repos := make([]driver.Repository, 0, len(all))

	for _, rd := range all {
		repo := rd.info
		repo.ImageCount = rd.images.Len()
		repos = append(repos, repo)
	}

	return repos, nil
}

// PutImage pushes an image manifest to an ECR repository and publishes an
// "ECR Image Action" PUSH event once the registry lock is released.
func (m *Mock) PutImage(ctx context.Context, manifest *driver.ImageManifest) (*driver.ImageDetail, error) {
	img, err := m.putImage(manifest)
	if err != nil {
		return nil, err
	}

	m.emitImageAction(ctx, actionPush, manifest.Repository, img.Digest, manifest.Tag, img.MediaType)

	return img, nil
}

// putImage is PutImage's locked core.
func (m *Mock) putImage(manifest *driver.ImageManifest) (*driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if manifest.RegistryPush {
		checked, err := m.readPushLocked(manifest)
		if err != nil {
			return nil, err
		}

		manifest = checked
	}

	// Allow empty tag for untagged images (digest-only)

	rd, ok := m.repos.Get(manifest.Repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", manifest.Repository)
	}

	digest, err := resolveDigest(manifest)
	if err != nil {
		return nil, err
	}

	if err := checkTagMutability(rd, manifest.Tag, digest); err != nil {
		return nil, err
	}

	result := m.storeImage(rd, manifest, digest)

	m.setImageCount(manifest.Repository)

	// A re-tag of an image that was already scanned is not a new push of its
	// content, so its scan and settle window are left as they are.
	if rd.scanOnPush && !rd.scans.Has(digest) {
		now := m.opts.Clock.Now()
		autoScan(rd, digest, manifest.Repository, now)
		m.scanWindows.Begin(scanKey(manifest.Repository, digest), scanStatusInProgress, now,
			m.opts.SettleDuration(settle.DefaultImageScanSettle))
	}

	return &result, nil
}

// setImageCount records the repository's current image count on its stored
// record. Callers hold m.mu.
func (m *Mock) setImageCount(repository string) {
	_, _ = m.repos.Mutate(repository, func(p **repoData) error {
		(*p).info.ImageCount = (*p).images.Len()

		return nil
	})
}

// storeImage adds or updates the image identified by digest. An image is
// identified by its digest and carries a SET of tags: re-pushing the same
// manifest under a new tag accumulates the tag onto the existing manifest
// (preserving its original push time) rather than replacing it, and the tag is
// moved off any other manifest that currently holds it. It returns the
// image's details after the push.
func (m *Mock) storeImage(rd *repoData, manifest *driver.ImageManifest, digest string) driver.ImageDetail {
	if !rd.images.Has(digest) {
		img := &imageData{
			detail: driver.ImageDetail{
				RegistryID: m.opts.AccountID,
				Repository: manifest.Repository,
				Digest:     digest,
				SizeBytes:  manifest.SizeBytes,
				PushedAt:   m.opts.Clock.Now().UTC().Format(time.RFC3339),
				MediaType:  resolveMediaType(manifest.MediaType),
				Manifest:   manifest.Manifest,
			},
			layers: manifest.Layers,
		}
		rd.images.Set(digest, img)
	}

	if manifest.Tag != "" {
		updateTagIndex(rd, digest, manifest.Tag)
	}

	img, _ := rd.images.Get(digest)

	return img.detail
}

// GetImage retrieves image details by repository and reference. It is the
// image-pull read, so it records one RepositoryPullCount, published after m.mu
// is released, because a CloudWatch alarm on the metric can fan out (SNS ->
// Lambda) into code that calls back into ECR.
func (m *Mock) GetImage(ctx context.Context, repository, reference string) (*driver.ImageDetail, error) {
	result, err := m.lookupImage(repository, reference)
	if err != nil {
		return nil, err
	}

	m.recordPull(repository, result.Digest)
	m.emitPull(ctx, repository)

	return result, nil
}

// lookupImage snapshots an image's details under m.mu.
func (m *Mock) lookupImage(repository, reference string) (*driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	result := img.detail

	return &result, nil
}

// ListImages lists all images in an ECR repository.
func (m *Mock) ListImages(_ context.Context, repository string) ([]driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	all := rd.images.All()
	images := make([]driver.ImageDetail, 0, len(all))

	for _, img := range all {
		images = append(images, img.detail)
	}

	return images, nil
}

// DeleteImage deletes an image from an ECR repository by reference and
// publishes an "ECR Image Action" DELETE event once the registry lock is
// released.
func (m *Mock) DeleteImage(ctx context.Context, repository, reference string) error {
	deleted, err := m.deleteImage(repository, reference)
	if err != nil {
		return err
	}

	tag := ""
	if reference != deleted.Digest {
		tag = reference
	}

	m.emitImageAction(ctx, actionDelete, repository, deleted.Digest, tag, deleted.MediaType)

	return nil
}

// deleteImage is DeleteImage's locked core. It returns the image the reference
// resolved to, as it stood before the delete.
func (m *Mock) deleteImage(repository, reference string) (driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return driver.ImageDetail{}, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return driver.ImageDetail{}, errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	resolved := img.detail

	// A reference that resolves to the manifest digest deletes the whole image
	// and all of its tags. A tag reference removes only that tag; the manifest
	// survives while other tags remain, and is deleted only with its last tag.
	if reference != img.detail.Digest {
		remaining := removeTag(img.detail.Tags, reference)
		if len(remaining) > 0 {
			_, _ = rd.images.Mutate(img.detail.Digest, func(p **imageData) error {
				(*p).detail.Tags = remaining

				return nil
			})

			return resolved, nil
		}
	}

	rd.images.Delete(img.detail.Digest)
	rd.scans.Delete(img.detail.Digest)
	m.setImageCount(repository)
	releaseBlobs(rd, img)

	return resolved, nil
}

// TagImage adds a new tag to an existing image in an ECR repository.
func (m *Mock) TagImage(_ context.Context, repository, sourceRef, targetTag string) error {
	if targetTag == "" {
		return errors.New(errors.InvalidArgument, "target tag cannot be empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, sourceRef)
	if img == nil {
		return errors.Newf(errors.NotFound, "image %q not found in repository %q", sourceRef, repository)
	}

	if err := checkTagMutability(rd, targetTag, img.detail.Digest); err != nil {
		return err
	}

	updateTagIndex(rd, img.detail.Digest, targetTag)
	m.setImageCount(repository)

	return nil
}

// PutLifecyclePolicy sets a lifecycle policy on an ECR repository.
func (m *Mock) PutLifecyclePolicy(_ context.Context, repository string, policy driver.LifecyclePolicy) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	policyCopy := copyLifecyclePolicy(policy)

	if found, _ := m.repos.Mutate(repository, func(p **repoData) error {
		(*p).policy = &policyCopy

		return nil
	}); !found {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	return nil
}

// GetLifecyclePolicy retrieves the lifecycle policy for an ECR repository.
func (m *Mock) GetLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return nil, errors.Newf(errors.NotFound, "no lifecycle policy for repository %q", repository)
	}

	result := copyLifecyclePolicy(*rd.policy)

	return &result, nil
}

// DeleteLifecyclePolicy removes the lifecycle policy from an ECR repository and
// returns the policy that was deleted.
func (m *Mock) DeleteLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return nil, errors.Newf(errors.NotFound, "no lifecycle policy for repository %q", repository)
	}

	result := copyLifecyclePolicy(*rd.policy)

	_, _ = m.repos.Mutate(repository, func(p **repoData) error {
		(*p).policy = nil

		return nil
	})

	return &result, nil
}

// EvaluateLifecyclePolicy evaluates the lifecycle policy and returns digests to expire.
func (m *Mock) EvaluateLifecyclePolicy(_ context.Context, repository string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return []string{}, nil
	}

	results := previewRules(rd, rd.policy, m.opts.Clock.Now())
	digests := make([]string, 0, len(results))

	for _, res := range results {
		digests = append(digests, res.Digest)
	}

	return digests, nil
}

// PreviewLifecyclePolicy evaluates a lifecycle policy against the
// repository's current images and returns full per-image detail (digest,
// tags, push time, and the priority of the rule that matched), the data
// ECR's GetLifecyclePolicyPreview needs. When override is non-nil it is
// evaluated instead of (without replacing) the repository's stored policy,
// matching StartLifecyclePolicyPreview's optional lifecyclePolicyText
// override.
//
// AWS-specific: StartLifecyclePolicyPreview/GetLifecyclePolicyPreview have no
// equivalent in Azure ACR or GCP Artifact Registry, so this is not part of the
// shared ContainerRegistry driver interface. The ECR wire handler reaches it
// via type assertion, the same pattern used for PutImageTagMutability and
// PutImageScanningConfiguration above.
func (m *Mock) PreviewLifecyclePolicy(
	_ context.Context, repository string, override *driver.LifecyclePolicy,
) ([]driver.LifecyclePreviewResult, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.previewLocked(repository, override)
}

// previewLocked is PreviewLifecyclePolicy's core. m.mu must be held.
func (m *Mock) previewLocked(
	repository string, override *driver.LifecyclePolicy,
) ([]driver.LifecyclePreviewResult, string, error) {
	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, "", apiErrf(excRepositoryNotFound, "repository %q not found", repository)
	}

	policy := rd.policy
	if override != nil {
		policy = override
	}

	if policy == nil {
		return nil, "", apiErrf(excLifecyclePolicyNotFound, "no lifecycle policy for repository %q", repository)
	}

	return previewRules(rd, policy, m.opts.Clock.Now()), policy.Document, nil
}

// StartImageScan starts a vulnerability scan on an image in an ECR repository.
func (m *Mock) StartImageScan(_ context.Context, repository, reference string) (*driver.ScanResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, apiErrf(excRepositoryNotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, apiErrf(excImageNotFound, "image %q not found in repository %q", reference, repository)
	}

	now := m.opts.Clock.Now()
	scan := generateScanResult(repository, img.detail.Digest, now)
	rd.scans.Set(img.detail.Digest, scan)
	m.scanWindows.Begin(scanKey(repository, img.detail.Digest), scanStatusInProgress, now,
		m.opts.SettleDuration(settle.DefaultImageScanSettle))

	// Real StartImageScan always answers IN_PROGRESS; the scan is COMPLETE once
	// its settle window (if async settling is on) has elapsed.
	result := *scan
	result.Status = scanStatusInProgress

	return &result, nil
}

// GetImageScanResults retrieves scan results for an image in an ECR repository.
func (m *Mock) GetImageScanResults(
	_ context.Context, repository, reference string,
) (*driver.ScanResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, apiErrf(excRepositoryNotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, apiErrf(excImageNotFound, "image %q not found in repository %q", reference, repository)
	}

	scan, ok := rd.scans.Get(img.detail.Digest)
	if !ok {
		return nil, apiErrf(excScanNotFound,
			"no scan results for image %q in repository %q", reference, repository)
	}

	result := *scan
	result.Status = m.scanWindows.State(scanKey(repository, img.detail.Digest), m.opts.Clock.Now(), result.Status)

	return &result, nil
}

// findImage locates an image by tag or digest.
func findImage(rd *repoData, reference string) *imageData {
	// Try direct digest lookup first.
	if img, ok := rd.images.Get(reference); ok {
		return img
	}

	// Search by tag.
	all := rd.images.All()
	for _, img := range all {
		for _, tag := range img.detail.Tags {
			if tag == reference {
				return img
			}
		}
	}

	return nil
}

// checkTagMutability validates that tag can be (re)assigned to digest.
//
// Real ECR distinguishes two cases when a tag is already in use:
//   - the tag already points at this EXACT digest (a byte-identical re-push,
//     or a redundant re-tag): this is ImageAlreadyExistsException regardless
//     of the repository's tag mutability setting, since nothing would change.
//   - the tag points at a DIFFERENT digest: this only fails, with
//     ImageTagAlreadyExistsException, on an IMMUTABLE repository; a MUTABLE
//     repository allows the tag to move.
func checkTagMutability(rd *repoData, tag, digest string) error {
	if tag == "" {
		return nil
	}

	existing := digestForTag(rd, tag)
	if existing == "" {
		return nil
	}

	if existing == digest {
		return apiErrExistsf(excImageAlreadyExists,
			"image already exists with tag %q in repository", tag)
	}

	if rd.tagMutability != immutableTag {
		return nil
	}

	return errors.Newf(
		errors.FailedPrecondition,
		"tag %q already exists and repository has IMMUTABLE tag mutability",
		tag,
	)
}

// digestForTag returns the digest of the image currently carrying tag, or ""
// if no image in the repository has that tag.
func digestForTag(rd *repoData, tag string) string {
	all := rd.images.All()
	for digest, img := range all {
		if hasTag(img.detail.Tags, tag) {
			return digest
		}
	}

	return ""
}

// resolveDigest returns the image digest. When the client supplies an explicit
// imageDigest it is respected; otherwise the digest is content-addressed as the
// full sha256 of the manifest bytes, so identical manifest content yields the
// same 64-hex digest regardless of tag or push time (matching real ECR).
// When both a manifest and a digest are sent, the digest must match the
// manifest's sha256.
func resolveDigest(manifest *driver.ImageManifest) (string, error) {
	hash := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest.Manifest)))

	if manifest.Digest == "" {
		return hash, nil
	}

	if manifest.Manifest != "" && manifest.Digest != hash {
		return "", apiErrInvalidf(excImageDigestDoesNotMatch,
			"The image digest %s does not match the digest %s calculated for the manifest", manifest.Digest, hash)
	}

	return manifest.Digest, nil
}

// updateTagIndex removes a tag from any existing image and adds it to the target digest.
func updateTagIndex(rd *repoData, digest, tag string) {
	// Remove tag from any other image.
	all := rd.images.All()
	for d, img := range all {
		if d == digest {
			continue
		}

		filtered := removeTag(img.detail.Tags, tag)
		if len(filtered) != len(img.detail.Tags) {
			_, _ = rd.images.Mutate(d, func(p **imageData) error {
				(*p).detail.Tags = filtered

				return nil
			})
		}
	}

	// Add tag to target image.
	_, _ = rd.images.Mutate(digest, func(p **imageData) error {
		if !hasTag((*p).detail.Tags, tag) {
			(*p).detail.Tags = append((*p).detail.Tags, tag)
		}

		return nil
	})
}

// autoScan creates a scan result automatically when scanOnPush is enabled.
func autoScan(rd *repoData, digest, repository string, now time.Time) {
	scan := generateScanResult(repository, digest, now)
	rd.scans.Set(digest, scan)
}

// generateScanResult produces deterministic scan findings based on the digest hash.
func generateScanResult(repository, digest string, now time.Time) *driver.ScanResult {
	hash := sha256.Sum256([]byte(digest))

	findings := map[string]int{
		sevCritical:      int(hash[0]) % 3,
		sevHigh:          int(hash[1]) % 5,
		sevMedium:        int(hash[2]) % 10,
		sevLow:           int(hash[3]) % 15,
		sevInformational: int(hash[4]) % 8,
	}

	return &driver.ScanResult{
		Repository:    repository,
		Digest:        digest,
		Status:        scanStatusComplete,
		FindingCounts: findings,
		CompletedAt:   now.UTC().Format(time.RFC3339),
	}
}

// previewRules evaluates policy's rules in priority order against rd's images
// and returns full detail for every image an "expire" action would remove.
// Once an image matches a rule it is excluded from the pool considered by
// lower-priority rules, matching real ECR: each image is expired by at most
// one rule (the one with the lowest rulePriority that matches it), so a
// broad low-priority rule never re-claims an image a narrower high-priority
// rule already spared or expired.
func previewRules(rd *repoData, policy *driver.LifecyclePolicy, now time.Time) []driver.LifecyclePreviewResult {
	rules := make([]driver.LifecycleRule, len(policy.Rules))
	copy(rules, policy.Rules)

	sort.Slice(rules, func(i, j int) bool { return rules[i].Priority < rules[j].Priority })

	claimed := make(map[string]bool)

	var results []driver.LifecyclePreviewResult

	for idx := range rules {
		rule := &rules[idx]
		for _, digest := range matchingDigestsForRule(rd, rule, claimed, now) {
			claimed[digest] = true

			img, ok := rd.images.Get(digest)
			if !ok {
				continue
			}

			results = append(results, driver.LifecyclePreviewResult{
				Digest:              digest,
				Tags:                append([]string(nil), img.detail.Tags...),
				PushedAt:            img.detail.PushedAt,
				AppliedRulePriority: rule.Priority,
			})
		}
	}

	return results
}

// matchingDigestsForRule returns the digests a single rule would expire,
// excluding any digest already claimed by a higher-priority rule.
func matchingDigestsForRule(rd *repoData, rule *driver.LifecycleRule, claimed map[string]bool, now time.Time) []string {
	images := collectMatchingImages(rd, rule, claimed)

	sort.Slice(images, func(i, j int) bool { return images[i].detail.PushedAt < images[j].detail.PushedAt })

	switch rule.CountType {
	case "imageCountMoreThan":
		return expireByCount(images, rule.CountValue)
	case "sinceImagePushed":
		return expireBySince(images, rule.CountValue, now)
	default:
		return nil
	}
}

// collectMatchingImages returns images matching the rule's tag status and
// pattern, excluding any digest already claimed by a higher-priority rule.
func collectMatchingImages(rd *repoData, rule *driver.LifecycleRule, claimed map[string]bool) []*imageData {
	all := rd.images.All()

	var matched []*imageData

	for digest, img := range all {
		if claimed[digest] {
			continue
		}

		if matchesTagRule(img, rule) {
			matched = append(matched, img)
		}
	}

	return matched
}

// matchesTagRule checks if an image matches the rule's tag filter.
func matchesTagRule(img *imageData, rule *driver.LifecycleRule) bool {
	switch rule.TagStatus {
	case "untagged":
		return len(img.detail.Tags) == 0
	case "tagged":
		return len(img.detail.Tags) > 0 && matchesTagSelection(img.detail.Tags, rule)
	default: // "any"
		return true
	}
}

// matchesTagSelection reports whether any of the image's tags satisfies the
// rule's tag selection: real ECR's selection.tagPatternList (glob patterns)
// and selection.tagPrefixList (literal prefixes) are matched against ANY tag
// on the image, and an image matches the rule if it satisfies ANY entry in
// EITHER list. Using only the first entry of either list, as an earlier
// version of this function did, would silently ignore the remaining
// prefixes/patterns a caller configured. TagPattern is the legacy single-glob
// field still used by Azure ACR/GCP Artifact Registry, kept as a fallback for
// a rule with no list populated.
func matchesTagSelection(tags []string, rule *driver.LifecycleRule) bool {
	if len(rule.TagPatternList) == 0 && len(rule.TagPrefixList) == 0 {
		return matchTagPattern(tags, rule.TagPattern)
	}

	for _, pattern := range rule.TagPatternList {
		if matchTagPattern(tags, pattern) {
			return true
		}
	}

	for _, prefix := range rule.TagPrefixList {
		if matchTagPrefix(tags, prefix) {
			return true
		}
	}

	return false
}

// matchTagPattern checks if any tag matches the given glob pattern.
func matchTagPattern(tags []string, pattern string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}

	for _, tag := range tags {
		if matched, err := path.Match(pattern, tag); err == nil && matched {
			return true
		}
	}

	return false
}

// matchTagPrefix checks if any tag begins with the given literal prefix,
// matching ECR's tagPrefixList semantics (a plain string prefix, not a glob).
func matchTagPrefix(tags []string, prefix string) bool {
	if prefix == "" {
		return true
	}

	for _, tag := range tags {
		if strings.HasPrefix(tag, prefix) {
			return true
		}
	}

	return false
}

// expireByCount returns digests of excess images beyond the count threshold.
func expireByCount(images []*imageData, maxCount int) []string {
	if len(images) <= maxCount {
		return nil
	}

	excess := len(images) - maxCount
	result := make([]string, 0, excess)

	for i := range excess {
		result = append(result, images[i].detail.Digest)
	}

	return result
}

// expireBySince returns digests of images pushed more than N days ago.
func expireBySince(images []*imageData, days int, now time.Time) []string {
	cutoff := now.AddDate(0, 0, -days)

	var result []string

	for _, img := range images {
		pushedAt, err := time.Parse(time.RFC3339, img.detail.PushedAt)
		if err != nil {
			continue
		}

		if pushedAt.Before(cutoff) {
			result = append(result, img.detail.Digest)
		}
	}

	return result
}

func resolveMediaType(mediaType string) string {
	if mediaType != "" {
		return mediaType
	}

	return defaultMediaType
}

func copyTags(src map[string]string) map[string]string {
	tags := make(map[string]string, len(src))
	for k, v := range src {
		tags[k] = v
	}

	return tags
}

func copyLifecyclePolicy(p driver.LifecyclePolicy) driver.LifecyclePolicy {
	rules := make([]driver.LifecycleRule, len(p.Rules))

	for i := range p.Rules {
		rules[i] = p.Rules[i]
		rules[i].TagPatternList = append([]string(nil), p.Rules[i].TagPatternList...)
		rules[i].TagPrefixList = append([]string(nil), p.Rules[i].TagPrefixList...)
	}

	return driver.LifecyclePolicy{Rules: rules, Document: p.Document}
}

func removeTag(tags []string, tag string) []string {
	result := make([]string, 0, len(tags))

	for _, t := range tags {
		if t != tag {
			result = append(result, t)
		}
	}

	return result
}

func hasTag(tags []string, tag string) bool {
	for _, t := range tags {
		if t == tag {
			return true
		}
	}

	return false
}

var _ driver.ImageSelector = (*Mock)(nil)

const (
	tagStatusTagged   = "TAGGED"
	tagStatusUntagged = "UNTAGGED"
)

// SelectImages returns the images ids name. An id that matches no image refuses
// the whole request, as DescribeImages does. Without ids it returns every image
// with the tag status; ECR does not combine the two.
func (m *Mock) SelectImages(ctx context.Context, repository string, ids []driver.ImageID, tagStatus string) ([]driver.ImageDetail, error) {
	images, err := m.ListImages(ctx, repository)
	if err != nil {
		return nil, err
	}

	if len(ids) == 0 {
		return filterByTagStatus(images, tagStatus), nil
	}

	for _, id := range ids {
		if !slices.ContainsFunc(images, func(d driver.ImageDetail) bool { return matchesImageID(&d, id) }) {
			ref := id.Digest
			if ref == "" {
				ref = id.Tag
			}

			return nil, errors.NewReasonf(errors.NotFound, excImageNotFound,
				"The image with imageId %s does not exist within the repository", ref)
		}
	}

	return slices.DeleteFunc(images, func(d driver.ImageDetail) bool {
		return !slices.ContainsFunc(ids, func(id driver.ImageID) bool { return matchesImageID(&d, id) })
	}), nil
}

func matchesImageID(d *driver.ImageDetail, id driver.ImageID) bool {
	return id.Digest != "" && id.Digest == d.Digest || id.Tag != "" && slices.Contains(d.Tags, id.Tag)
}

// filterByTagStatus keeps the images with a tag status. An empty value or ANY
// passes every image.
func filterByTagStatus(images []driver.ImageDetail, tagStatus string) []driver.ImageDetail {
	want := strings.ToUpper(tagStatus)
	if want != tagStatusTagged && want != tagStatusUntagged {
		return images
	}

	return slices.DeleteFunc(images, func(d driver.ImageDetail) bool {
		tagged := slices.ContainsFunc(d.Tags, func(tag string) bool { return tag != "" })

		return tagged != (want == tagStatusTagged)
	})
}
