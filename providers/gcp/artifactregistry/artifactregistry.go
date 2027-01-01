// Package artifactregistry provides an in-memory mock implementation of GCP Artifact Registry.
package artifactregistry

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"path"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	defaultMediaType   = "application/vnd.docker.distribution.manifest.v2+json"
	mutableTag         = "MUTABLE"
	immutableTag       = "IMMUTABLE"
	scanStatusComplete = "COMPLETE"
	defaultFormat      = "DOCKER"
	defaultMode        = "STANDARD_REPOSITORY"
)

// Compile-time check that Mock implements driver.ContainerRegistry.
var _ driver.ContainerRegistry = (*Mock)(nil)

type imageData struct {
	detail driver.ImageDetail
	layers []driver.LayerInfo
}

type repoData struct {
	info          driver.Repository
	images        *memstore.Store[*imageData]         //clonegen:share
	scans         *memstore.Store[*driver.ScanResult] //clonegen:share
	policy        *driver.LifecyclePolicy
	scanOnPush    bool
	tagMutability string
}

// Mock is an in-memory mock implementation of the GCP Artifact Registry service.
type Mock struct {
	mu         sync.RWMutex
	repos      *memstore.Store[*repoData]
	settings   *memstore.Store[driver.GCPLocationSettings] // set ones, by location name
	opts       *config.Options
	monitoring mondriver.Monitoring

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, metricName string, value float64, dims map[string]string) {
	if m.monitoring == nil {
		return
	}

	data := []mondriver.MetricDatum{
		{
			Namespace:  "artifactregistry.googleapis.com",
			MetricName: metricName,
			Value:      value,
			Unit:       "1", // every metric here is a count, unit "1" in Cloud Monitoring
			Dimensions: dims,
			Timestamp:  m.opts.Clock.Now(),
		},
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// New creates a new Artifact Registry mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:   writes,
		repos:    memstore.New[*repoData](counted),
		settings: memstore.New[driver.GCPLocationSettings](counted),
		opts:     opts,
	}
}

// checkFormat requires the format a create names to be one a repository can have.
// Artifact Registry has no default.
func checkFormat(tags map[string]string) error {
	format, named := tags[driver.GCPFormatTag]
	if !named {
		return nil
	}

	switch format {
	case defaultFormat, "MAVEN", "NPM", "APT", "YUM", "PYTHON", "KFP", "GO", "GENERIC":
		return nil
	default:
		return errors.NewReason(errors.InvalidArgument, "required",
			"format is required and must be a valid enum (e.g. DOCKER, MAVEN, NPM, PYTHON, GO, GENERIC)")
	}
}

// CreateRepository creates a new Artifact Registry repository.
//
//cloudemu:operation lro
func (m *Mock) CreateRepository(_ context.Context, cfg driver.RepositoryConfig) (*driver.Repository, error) {
	if err := checkFormat(cfg.Tags); err != nil {
		return nil, err
	}

	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "repository name is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.repos.Has(cfg.Name) {
		return nil, errors.Newf(errors.AlreadyExists, "repository %q already exists", cfg.Name)
	}

	mutability := cfg.ImageTagMutability
	if mutability == "" {
		mutability = mutableTag
	}

	tags := copyTags(cfg.Tags)
	uri := fmt.Sprintf("%s-docker.pkg.dev/%s/%s", m.opts.Region, m.opts.ProjectID, cfg.Name)
	selfLink := idgen.GCPID(m.opts.ProjectID, "repositories", cfg.Name)
	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)

	info := driver.Repository{
		Name:       selfLink,
		URI:        uri,
		CreatedAt:  now,
		UpdatedAt:  now,
		Tags:       tags,
		ImageCount: 0,
	}

	rd := &repoData{
		info:          info,
		images:        memstore.New[*imageData](memstore.WithCounter(m.writes)),
		scans:         memstore.New[*driver.ScanResult](memstore.WithCounter(m.writes)),
		scanOnPush:    cfg.ImageScanOnPush,
		tagMutability: mutability,
	}

	m.repos.Set(cfg.Name, rd.Clone())

	return describe(rd), nil
}

// describe returns a copy of a repository as a caller sees it, with its image
// count and the defaults of the fields it was made without.
func describe(rd *repoData) *driver.Repository {
	repo := rd.info.Clone()
	repo.ImageCount = rd.images.Len()

	if repo.Tags == nil {
		repo.Tags = make(map[string]string)
	}

	repo.Format = cmp.Or(repo.Tags[driver.GCPFormatTag], defaultFormat)
	repo.Mode = cmp.Or(repo.Tags[driver.GCPModeTag], defaultMode)

	return repo
}

// DeleteRepository deletes an Artifact Registry repository.
//
//cloudemu:operation lro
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

	return nil
}

// GetRepository retrieves information about an Artifact Registry repository.
func (m *Mock) GetRepository(_ context.Context, name string) (*driver.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	return describe(rd), nil
}

// UpdateRepository replaces a repository's tag set (used by the GCP Artifact
// Registry wire layer to persist label/description/mode patches) and advances
// UpdatedAt. It is a GCP-specific extension not part of the shared driver
// interface; the wire handler reaches it via an optional interface assertion.
func (m *Mock) UpdateRepository(_ context.Context, name string, tags map[string]string) (*driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var result *driver.Repository

	found, _ := m.repos.Mutate(name, func(p **repoData) error {
		rd := *p
		rd.info.Tags = copyTags(tags)
		rd.info.UpdatedAt = m.opts.Clock.Now().UTC().Format(time.RFC3339)

		result = describe(rd)

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	return result, nil
}

// ListRepositories lists all Artifact Registry repositories.
func (m *Mock) ListRepositories(_ context.Context) ([]driver.Repository, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	all := m.repos.All()
	repos := make([]driver.Repository, 0, len(all))

	for _, rd := range all {
		repos = append(repos, *describe(rd))
	}

	return repos, nil
}

// PutImage pushes an image manifest to an Artifact Registry repository.
func (m *Mock) PutImage(ctx context.Context, manifest *driver.ImageManifest) (*driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Allow empty tag for untagged images (digest-only)

	rd, ok := m.repos.Get(manifest.Repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", manifest.Repository)
	}

	if err := checkTagMutability(rd, manifest.Tag); err != nil {
		return nil, err
	}

	digest := resolveDigest(manifest)
	img := m.storeImage(rd, manifest, digest)

	m.setImageCount(manifest.Repository)

	if rd.scanOnPush {
		autoScan(rd, digest, manifest.Repository, m.opts.Clock.Now())
	}

	m.emitMetric(ctx, "push_request_count", 1, map[string]string{"repository_name": manifest.Repository})

	return img.detail.Clone(), nil
}

// storeImage adds or updates the image identified by digest. An image is
// identified by its digest and carries a SET of tags: re-pushing the same
// manifest under a new tag accumulates the tag onto the existing manifest
// (preserving its original push time) rather than replacing it, and the tag is
// moved off any other manifest that currently holds it.
func (m *Mock) storeImage(rd *repoData, manifest *driver.ImageManifest, digest string) *imageData {
	img, ok := rd.images.Get(digest)
	if !ok {
		img = &imageData{
			detail: driver.ImageDetail{
				RegistryID: m.opts.ProjectID,
				Repository: manifest.Repository,
				Digest:     digest,
				SizeBytes:  manifest.SizeBytes,
				PushedAt:   m.opts.Clock.Now().UTC().Format(time.RFC3339),
				MediaType:  resolveMediaType(manifest.MediaType),
				Manifest:   manifest.Manifest,
			},
			layers: slices.Clone(manifest.Layers),
		}
		rd.images.Set(digest, img)
	}

	if manifest.Tag != "" {
		updateTagIndex(rd, digest, manifest.Tag)
		img, _ = rd.images.Get(digest)
	}

	return img
}

// setImageCount records the repository's current image count on its stored
// record. Callers hold m.mu.
func (m *Mock) setImageCount(repository string) {
	_, _ = m.repos.Mutate(repository, func(p **repoData) error {
		(*p).info.ImageCount = (*p).images.Len()

		return nil
	})
}

// GetImage retrieves image details by repository and reference.
func (m *Mock) GetImage(ctx context.Context, repository, reference string) (*driver.ImageDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	m.emitMetric(ctx, "pull_request_count", 1, map[string]string{"repository_name": repository})

	return img.detail.Clone(), nil
}

// ListImages lists all images in an Artifact Registry repository.
func (m *Mock) ListImages(_ context.Context, repository string) ([]driver.ImageDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	all := rd.images.All()
	images := make([]driver.ImageDetail, 0, len(all))

	for _, img := range all {
		images = append(images, *img.detail.Clone())
	}

	return images, nil
}

// DeleteImage deletes an image from an Artifact Registry repository by reference.
//
//cloudemu:operation lro
func (m *Mock) DeleteImage(_ context.Context, repository, reference string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	rd.images.Delete(img.detail.Digest)
	rd.scans.Delete(img.detail.Digest)
	m.setImageCount(repository)

	return nil
}

// TagImage adds a new tag to an existing image in an Artifact Registry repository.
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

	if err := checkTagMutability(rd, targetTag); err != nil {
		return err
	}

	updateTagIndex(rd, img.detail.Digest, targetTag)
	m.setImageCount(repository)

	return nil
}

// findTaggedImage resolves repository/digest and requires tag to be present
// on that image, returning NotFound otherwise. Callers must hold m.mu (for
// read or write) for the duration of any check-then-act sequence built on top
// of it, so a concurrent repository patch or tag mutation cannot slip between
// the check and the act.
func (m *Mock) findTaggedImage(repository, digest, tag string) (*repoData, error) {
	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img, ok := rd.images.Get(digest)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "image %q not found in repository %q", digest, repository)
	}

	if !hasTag(img.detail.Tags, tag) {
		return nil, errors.Newf(errors.NotFound, "tag %q not found on image %q in repository %q", tag, digest, repository)
	}

	return rd, nil
}

// repoImmutableTags reports whether rd's dockerConfig.immutableTags is
// enabled. The GCP wire layer folds that flag into the repository's reserved
// Tags (see driver.ImmutableTagsReservedTag) since the shared Repository
// struct has no dedicated field for it.
func repoImmutableTags(rd *repoData) bool {
	return rd.info.Tags[driver.ImmutableTagsReservedTag] == driver.ImmutableTagsReservedValue
}

// CreateTag atomically creates a new tag on the image at digest: the
// existence check and the write happen under one lock acquisition, so two
// concurrent creates of the same not-yet-used tag id cannot both succeed (the
// loser gets AlreadyExists) the way composing a separate read-only check with
// a separately-locked TagImage call would allow. This is a GCP-specific
// extension, not part of the shared driver.ContainerRegistry interface, since
// AWS ECR / Azure ACR have no equivalent "create if absent" tag operation. A
// brand-new tag id is always allowed, even when the repository has
// immutableTags enabled: only mutating an existing tag (patch/delete) is
// blocked.
func (m *Mock) CreateTag(_ context.Context, repository, digest, tag string) error {
	if tag == "" {
		return errors.New(errors.InvalidArgument, "target tag cannot be empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img, ok := rd.images.Get(digest)
	if !ok {
		return errors.Newf(errors.NotFound, "image %q not found in repository %q", digest, repository)
	}

	if hasTag(img.detail.Tags, tag) {
		return errors.Newf(errors.AlreadyExists, "tag %q already exists", tag)
	}

	updateTagIndex(rd, digest, tag)
	m.setImageCount(repository)

	return nil
}

// PatchTag atomically validates a packages.tags.patch request: the image and
// tag must exist, and the repository must not have immutableTags enabled.
// The provider's package/version model allows exactly one version per
// package, so there is nothing further to persist once the wire layer has
// confirmed the requested version resolves to that same version. But the
// immutableTags gate must still be evaluated under the same lock a mutation
// would use, or a concurrent repository patch could flip the flag between the
// wire layer's check and its response. This is a GCP-specific extension, not
// part of the shared driver.ContainerRegistry interface.
func (m *Mock) PatchTag(_ context.Context, repository, digest, tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.findTaggedImage(repository, digest, tag)
	if err != nil {
		return err
	}

	if repoImmutableTags(rd) {
		return errors.Newf(errors.FailedPrecondition,
			"repository %q has immutable tags; tag %q cannot be updated", repository, tag)
	}

	return nil
}

// UntagImage removes a single tag from an image, leaving the image (and its
// other tags) intact. The existence checks, the immutableTags gate, and the
// removal all happen under one lock acquisition, so a concurrent repository
// patch cannot flip immutableTags between the check and the removal. This is
// a GCP-specific extension, not part of the shared driver.ContainerRegistry
// interface: Artifact Registry's native packages.tags.delete removes just the
// tag, whereas the shared interface's DeleteImage removes the whole image
// (AWS ECR / Azure ACR have no equivalent "delete a single tag" operation).
// The GCP wire handler reaches it through an optional interface assertion,
// the same pattern used by UpdateRepository.
func (m *Mock) UntagImage(_ context.Context, repository, digest, tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, err := m.findTaggedImage(repository, digest, tag)
	if err != nil {
		return err
	}

	if repoImmutableTags(rd) {
		return errors.Newf(errors.FailedPrecondition,
			"repository %q has immutable tags; tag %q cannot be deleted", repository, tag)
	}

	_, _ = rd.images.Mutate(digest, func(p **imageData) error {
		(*p).detail.Tags = removeTag((*p).detail.Tags, tag)

		return nil
	})

	return nil
}

// PutLifecyclePolicy sets a cleanup policy on an Artifact Registry repository.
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

// GetLifecyclePolicy retrieves the cleanup policy for an Artifact Registry repository.
func (m *Mock) GetLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return nil, errors.Newf(errors.NotFound, "no cleanup policy for repository %q", repository)
	}

	result := copyLifecyclePolicy(*rd.policy)

	return &result, nil
}

// DeleteLifecyclePolicy removes the cleanup policy from an Artifact Registry
// repository and returns the policy that was deleted.
func (m *Mock) DeleteLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var policy *driver.LifecyclePolicy

	found, err := m.repos.Mutate(repository, func(p **repoData) error {
		if (*p).policy == nil {
			return errors.Newf(errors.NotFound, "no cleanup policy for repository %q", repository)
		}

		// The mutation owns its clone, so the removed policy is the caller's.
		policy, (*p).policy = (*p).policy, nil

		return nil
	})
	if !found {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if err != nil {
		return nil, err
	}

	return policy, nil
}

// EvaluateLifecyclePolicy evaluates the cleanup policy and returns digests to expire.
func (m *Mock) EvaluateLifecyclePolicy(_ context.Context, repository string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return []string{}, nil
	}

	return evaluateRules(rd, m.opts.Clock.Now()), nil
}

// StartImageScan starts a vulnerability scan on an image in an Artifact Registry repository.
func (m *Mock) StartImageScan(
	_ context.Context, repository, reference string,
) (*driver.ScanResult, error) {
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

	scan := generateScanResult(repository, img.detail.Digest, m.opts.Clock.Now())
	rd.scans.Set(img.detail.Digest, scan)

	return scan.Clone(), nil
}

// GetImageScanResults retrieves scan results for an image in an Artifact Registry repository.
func (m *Mock) GetImageScanResults(
	_ context.Context, repository, reference string,
) (*driver.ScanResult, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	scan, ok := rd.scans.Get(img.detail.Digest)
	if !ok {
		return nil, errors.Newf(
			errors.NotFound, "no scan results for image %q in repository %q", reference, repository,
		)
	}

	return scan.Clone(), nil
}

// findImage locates an image by tag or digest.
func findImage(rd *repoData, reference string) *imageData {
	if img, ok := rd.images.Get(reference); ok {
		return img
	}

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

// checkTagMutability validates that a tag can be overwritten.
func checkTagMutability(rd *repoData, tag string) error {
	if tag == "" || rd.tagMutability != immutableTag {
		return nil
	}

	all := rd.images.All()
	for _, img := range all {
		for _, t := range img.detail.Tags {
			if t == tag {
				return errors.Newf(
					errors.FailedPrecondition,
					"tag %q already exists and repository has IMMUTABLE tag mutability",
					tag,
				)
			}
		}
	}

	return nil
}

// resolveDigest returns the image digest. When the client supplies an explicit
// digest it is respected; otherwise the digest is content-addressed as the full
// sha256 of the manifest bytes, so identical manifest content yields the same
// 64-hex digest regardless of tag or push time. When no manifest body is
// supplied it falls back to a stable per-tag input so distinct tags remain
// distinct images.
func resolveDigest(manifest *driver.ImageManifest) string {
	if manifest.Digest != "" {
		return manifest.Digest
	}

	input := manifest.Manifest
	if input == "" {
		input = manifest.Repository + ":" + manifest.Tag
	}

	hash := sha256.Sum256([]byte(input))

	return fmt.Sprintf("sha256:%x", hash)
}

// updateTagIndex removes a tag from any existing image and adds it to the
// target digest. Callers hold the mock's lock.
func updateTagIndex(rd *repoData, digest, tag string) {
	for d, img := range rd.images.All() {
		if d != digest && hasTag(img.detail.Tags, tag) {
			setImageTags(rd, d, removeTag(img.detail.Tags, tag))
		}
	}

	if img, ok := rd.images.Get(digest); ok && !hasTag(img.detail.Tags, tag) {
		setImageTags(rd, digest, append(slices.Clone(img.detail.Tags), tag))
	}
}

// setImageTags replaces the tags of a stored image. Callers hold the mock's
// lock.
func setImageTags(rd *repoData, digest string, tags []string) {
	_, _ = rd.images.Mutate(digest, func(p **imageData) error {
		(*p).detail.Tags = tags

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
		"CRITICAL":      int(hash[0]) % 3,
		"HIGH":          int(hash[1]) % 5,
		"MEDIUM":        int(hash[2]) % 10,
		"LOW":           int(hash[3]) % 15,
		"INFORMATIONAL": int(hash[4]) % 8,
	}

	return &driver.ScanResult{
		Repository:    repository,
		Digest:        digest,
		Status:        scanStatusComplete,
		FindingCounts: findings,
		CompletedAt:   now.UTC().Format(time.RFC3339),
	}
}

// evaluateRules applies lifecycle rules sorted by priority and returns digests to expire.
func evaluateRules(rd *repoData, now time.Time) []string {
	rules := rd.policy.Rules
	sorted := make([]driver.LifecycleRule, len(rules))
	copy(sorted, rules)

	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Priority < sorted[j].Priority })

	expired := make(map[string]bool)

	for idx := range sorted {
		digests := evaluateSingleRule(rd, &sorted[idx], now)
		for _, d := range digests {
			expired[d] = true
		}
	}

	result := make([]string, 0, len(expired))
	for d := range expired {
		result = append(result, d)
	}

	return result
}

// evaluateSingleRule evaluates one lifecycle rule and returns matching digests.
func evaluateSingleRule(rd *repoData, rule *driver.LifecycleRule, now time.Time) []string {
	images := collectMatchingImages(rd, rule)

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

// collectMatchingImages returns images matching the rule's tag status and pattern.
func collectMatchingImages(rd *repoData, rule *driver.LifecycleRule) []*imageData {
	all := rd.images.All()

	var matched []*imageData

	for _, img := range all {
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
		return len(img.detail.Tags) > 0 && matchTagPattern(img.detail.Tags, rule.TagPattern)
	default: // "any"
		return true
	}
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
	copy(rules, p.Rules)

	return driver.LifecyclePolicy{Rules: rules}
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
