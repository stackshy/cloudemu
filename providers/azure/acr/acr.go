// Package acr provides an in-memory mock implementation of Azure Container Registry.
package acr

import (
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
	"github.com/stackshy/cloudemu/v2/internal/containers"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

const (
	registryName         = "cloudemu"
	defaultMediaType     = "application/vnd.docker.distribution.manifest.v2+json"
	mutableTag           = "MUTABLE"
	immutableTag         = "IMMUTABLE"
	scanStatusComplete   = "COMPLETE"
	digestHashFormatByte = 8
	resourceProvider     = "Microsoft.ContainerRegistry"
	resourceType         = "registries"
)

// Compile-time check that Mock implements driver.ContainerRegistry.
var _ driver.ContainerRegistry = (*Mock)(nil)

type imageData struct {
	detail driver.ImageDetail
	layers []driver.LayerInfo
	// attrs is the manifest's changeableAttributes (deleteEnabled/writeEnabled/
	// listEnabled/readEnabled), set via PATCH /acr/v1/{name}/_manifests/{digest}.
	attrs changeableAttrs
}

type repoData struct {
	info          driver.Repository
	images        *memstore.Store[*imageData]         //clonegen:share
	scans         *memstore.Store[*driver.ScanResult] //clonegen:share
	policy        *driver.LifecyclePolicy
	scanOnPush    bool
	tagMutability string
	// attrs is the repository's changeableAttributes, set via PATCH
	// /acr/v1/{name}.
	attrs changeableAttrs
	// tagAttrs holds each tag's changeableAttributes, set via PATCH
	// /acr/v1/{name}/_tags/{tag}. A tag absent from this map is fully enabled.
	tagAttrs map[string]changeableAttrs
}

// Mock is an in-memory mock implementation of the Azure Container Registry service.
type Mock struct {
	containers.Reporter

	mu         sync.Mutex
	repos      *memstore.Store[*repoData]
	opts       *config.Options
	monitoring mondriver.Monitoring

	// registries holds the ARM management-plane registry resources, keyed by
	// "{rg}/{name}". Distinct from repos (the data-plane catalog).
	registries   *memstore.Store[*registryData]
	webhooks     *memstore.Store[*driver.AzureWebhook]
	replications *memstore.Store[*driver.AzureReplication]
	// signingKeys holds the key the registry tokens are signed with.
	signingKeys *memstore.Store[[]byte]

	writes *memstore.Counter // of the whole state, for Generation
}

// SetMonitoring sets the monitoring backend for auto-metric generation.
func (m *Mock) SetMonitoring(mon mondriver.Monitoring) {
	m.monitoring = mon
}

func (m *Mock) emitMetric(ctx context.Context, repoName string, metrics map[string]float64) {
	if m.monitoring == nil {
		return
	}

	now := m.opts.Clock.Now()
	data := make([]mondriver.MetricDatum, 0, len(metrics))

	for name, value := range metrics {
		data = append(data, mondriver.MetricDatum{
			Namespace:  "Microsoft.ContainerRegistry/registries",
			MetricName: name,
			Value:      value,
			Unit:       "Count", // every metric here is a Count in Azure Monitor
			Dimensions: map[string]string{"repositoryName": repoName},
			Timestamp:  now,
		})
	}

	lifecycle.Defer(ctx, func(ctx context.Context) { _ = m.monitoring.PutMetricData(ctx, data) })
}

// New creates a new ACR mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:       writes,
		repos:        memstore.New[*repoData](counted),
		opts:         opts,
		registries:   memstore.New[*registryData](counted),
		webhooks:     memstore.New[*driver.AzureWebhook](counted),
		replications: memstore.New[*driver.AzureReplication](counted),
		signingKeys:  memstore.New[[]byte](counted),
	}
}

// CreateRepository creates a new ACR repository.
func (m *Mock) CreateRepository(_ context.Context, cfg driver.RepositoryConfig) (*driver.Repository, error) {
	if cfg.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "repository name is required")
	}

	mutability := cfg.ImageTagMutability
	if mutability == "" {
		mutability = mutableTag
	}

	tags := copyTags(cfg.Tags)
	uri := fmt.Sprintf("%s.azurecr.io/%s", registryName, cfg.Name)
	azureID := idgen.AzureID(m.opts.AccountID, "cloudemu-rg", resourceProvider, resourceType, cfg.Name)

	info := driver.Repository{
		Name:       azureID,
		URI:        uri,
		CreatedAt:  m.opts.Clock.Now().UTC().Format(time.RFC3339),
		Tags:       tags,
		ImageCount: 0,
	}

	rd := &repoData{
		info:          info,
		images:        memstore.New[*imageData](memstore.WithCounter(m.writes)),
		scans:         memstore.New[*driver.ScanResult](memstore.WithCounter(m.writes)),
		scanOnPush:    cfg.ImageScanOnPush,
		tagMutability: mutability,
		attrs:         defaultChangeableAttrs(),
	}

	if !m.repos.SetIfAbsent(cfg.Name, rd) {
		return nil, errors.Newf(errors.AlreadyExists, "repository %q already exists", cfg.Name)
	}

	result := *info.Clone()

	return &result, nil
}

// DeleteRepository deletes an ACR repository.
func (m *Mock) DeleteRepository(_ context.Context, name string, force bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(name)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	if err := checkRepoDeletable(rd, name); err != nil {
		return err
	}

	if !force && rd.images.Len() > 0 {
		return errors.Newf(errors.FailedPrecondition, "repository %q is not empty; use force to delete", name)
	}

	m.repos.Delete(name)

	return nil
}

// GetRepository retrieves information about an ACR repository.
func (m *Mock) GetRepository(_ context.Context, name string) (*driver.Repository, error) {
	rd, ok := m.repos.Get(name)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", name)
	}

	result := rd.info.Clone()
	result.ImageCount = rd.images.Len()

	return result, nil
}

// ListRepositories lists all ACR repositories whose listEnabled attribute is
// not locked, sorted by name for a stable, deterministic list order across
// calls. A read-locked or write-locked repository still appears here; only
// listEnabled hides a repository from the catalog.
func (m *Mock) ListRepositories(_ context.Context) ([]driver.Repository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	all := m.repos.All()
	repos := make([]driver.Repository, 0, len(all))

	for _, rd := range all {
		if !rd.attrs.listEnabled {
			continue
		}

		repo := rd.info.Clone()
		repo.ImageCount = rd.images.Len()
		repos = append(repos, *repo)
	}

	sort.Slice(repos, func(i, j int) bool { return repos[i].Name < repos[j].Name })

	return repos, nil
}

// PutImage pushes an image manifest to an ACR repository.
func (m *Mock) PutImage(ctx context.Context, manifest *driver.ImageManifest) (*driver.ImageDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Allow empty tag for untagged images (digest-only)

	rd, ok := m.repos.Get(manifest.Repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", manifest.Repository)
	}

	if err := checkRepoWritable(rd, manifest.Repository); err != nil {
		return nil, err
	}

	if err := checkTagMutability(rd, manifest.Tag); err != nil {
		return nil, err
	}

	if err := checkTagWritable(rd, manifest.Tag); err != nil {
		return nil, err
	}

	digest := resolveDigest(manifest, m.opts.Clock.Now())
	now := m.opts.Clock.Now().UTC().Format(time.RFC3339)
	mediaType := resolveMediaType(manifest.MediaType)

	tags := []string{}
	if manifest.Tag != "" {
		tags = append(tags, manifest.Tag)
	}

	// Content-addressing parity: re-pushing the same digest under a new tag must
	// preserve the pre-existing tags on that manifest rather than clobbering them,
	// and a manifest that was already PATCHed keeps its changeableAttributes.
	attrs := defaultChangeableAttrs()

	if existing, ok := rd.images.Get(digest); ok {
		tags = unionTags(existing.detail.Tags, manifest.Tag)
		attrs = existing.attrs
	}

	detail := driver.ImageDetail{
		RegistryID: registryName,
		Repository: manifest.Repository,
		Digest:     digest,
		Tags:       tags,
		SizeBytes:  manifest.SizeBytes,
		PushedAt:   now,
		MediaType:  mediaType,
		Manifest:   manifest.Manifest,
	}

	img := &imageData{detail: detail, layers: manifest.Layers, attrs: attrs}
	rd.images.Set(digest, img)

	if manifest.Tag != "" {
		updateTagIndex(rd, digest, manifest.Tag)
	}

	m.setImageCount(manifest.Repository)

	if rd.scanOnPush {
		autoScan(rd, digest, manifest.Repository, m.opts.Clock.Now())
	}

	m.emitMetric(ctx, manifest.Repository, map[string]float64{"ImagePushCount": 1})

	return detail.Clone(), nil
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
	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	img := findImage(rd, reference)
	if img == nil {
		return nil, errors.Newf(errors.NotFound, "image %q not found in repository %q", reference, repository)
	}

	m.emitMetric(ctx, repository, map[string]float64{"ImagePullCount": 1})

	return img.detail.Clone(), nil
}

// ListImages lists all images in an ACR repository whose listEnabled
// attribute is not locked, sorted by digest for a stable, deterministic list
// order across calls. A read-locked or write-locked manifest still appears
// here; only listEnabled hides a manifest from the listing.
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
		if !img.attrs.listEnabled {
			continue
		}

		images = append(images, *img.detail.Clone())
	}

	sort.Slice(images, func(i, j int) bool { return images[i].Digest < images[j].Digest })

	return images, nil
}

// DeleteImage deletes an image from an ACR repository by reference.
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

	if err := checkManifestDeletable(img); err != nil {
		return err
	}

	rd.images.Delete(img.detail.Digest)
	rd.scans.Delete(img.detail.Digest)
	m.setImageCount(repository)
	m.forgetTags(repository, img.detail.Tags)

	return nil
}

// TagImage adds a new tag to an existing image in an ACR repository.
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

	if err := checkTagWritable(rd, targetTag); err != nil {
		return err
	}

	updateTagIndex(rd, img.detail.Digest, targetTag)
	m.setImageCount(repository)

	return nil
}

// DeleteTag removes a single tag from a repository, leaving the underlying
// manifest and any other tags on it intact. This mirrors ACR's data-plane
// DELETE /acr/v1/{repo}/_tags/{tag}, which untags rather than deleting the
// manifest.
func (m *Mock) DeleteTag(_ context.Context, repository, tag string) error {
	if tag == "" {
		return errors.New(errors.InvalidArgument, "tag cannot be empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	rd, ok := m.repos.Get(repository)
	if !ok {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	attrs, ok := tagAttrsOf(rd, tag)
	if !ok {
		return errors.Newf(errors.NotFound, "tag %q not found in repository %q", tag, repository)
	}

	if !attrs.deleteEnabled {
		return errors.Newf(errors.FailedPrecondition, "tag %q is delete-locked (deleteEnabled=false)", tag)
	}

	all := rd.images.All()
	for d, img := range all {
		if !hasTag(img.detail.Tags, tag) {
			continue
		}

		setImageTags(rd, d, removeTag(img.detail.Tags, tag))
		m.forgetTags(repository, []string{tag})

		return nil
	}

	return errors.Newf(errors.NotFound, "tag %q not found in repository %q", tag, repository)
}

// PutLifecyclePolicy sets a lifecycle policy on an ACR repository.
func (m *Mock) PutLifecyclePolicy(_ context.Context, repository string, policy driver.LifecyclePolicy) error {
	policyCopy := copyLifecyclePolicy(policy)

	if found, _ := m.repos.Mutate(repository, func(p **repoData) error {
		(*p).policy = &policyCopy

		return nil
	}); !found {
		return errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	return nil
}

// GetLifecyclePolicy retrieves the lifecycle policy for an ACR repository.
func (m *Mock) GetLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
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

// DeleteLifecyclePolicy removes the lifecycle policy from an ACR repository and
// returns the policy that was deleted.
func (m *Mock) DeleteLifecyclePolicy(_ context.Context, repository string) (*driver.LifecyclePolicy, error) {
	var result driver.LifecyclePolicy

	found, err := m.repos.Mutate(repository, func(p **repoData) error {
		rd := *p
		if rd.policy == nil {
			return errors.Newf(errors.NotFound, "no lifecycle policy for repository %q", repository)
		}

		result, rd.policy = *rd.policy, nil

		return nil
	})

	switch {
	case !found:
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	case err != nil:
		return nil, err
	}

	return &result, nil
}

// EvaluateLifecyclePolicy evaluates the lifecycle policy and returns digests to expire.
func (m *Mock) EvaluateLifecyclePolicy(_ context.Context, repository string) ([]string, error) {
	rd, ok := m.repos.Get(repository)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "repository %q not found", repository)
	}

	if rd.policy == nil {
		return []string{}, nil
	}

	return evaluateRules(rd, m.opts.Clock.Now()), nil
}

// StartImageScan starts a vulnerability scan on an image in an ACR repository.
func (m *Mock) StartImageScan(_ context.Context, repository, reference string) (*driver.ScanResult, error) {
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

	result := *scan

	return &result, nil
}

// GetImageScanResults retrieves scan results for an image in an ACR repository.
func (m *Mock) GetImageScanResults(
	_ context.Context, repository, reference string,
) (*driver.ScanResult, error) {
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

	result := *scan

	return &result, nil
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

// resolveDigest generates a digest from the manifest if not provided.
func resolveDigest(manifest *driver.ImageManifest, now time.Time) string {
	if manifest.Digest != "" {
		return manifest.Digest
	}

	input := fmt.Sprintf("%s:%s:%s", manifest.Repository, manifest.Tag, now.String())
	hash := sha256.Sum256([]byte(input))

	return fmt.Sprintf("sha256:%x", hash[:digestHashFormatByte])
}

// updateTagIndex removes a tag from any existing image and adds it to the target digest.
func updateTagIndex(rd *repoData, digest, tag string) {
	all := rd.images.All()
	for d, img := range all {
		if d == digest {
			continue
		}

		filtered := removeTag(img.detail.Tags, tag)
		if len(filtered) != len(img.detail.Tags) {
			setImageTags(rd, d, filtered)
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

// unionTags returns existing tags with tag appended if not already present,
// preserving order and de-duplicating.
func unionTags(existing []string, tag string) []string {
	result := make([]string, len(existing))
	copy(result, existing)

	if tag != "" && !hasTag(result, tag) {
		result = append(result, tag)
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
