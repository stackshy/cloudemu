package ecr

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
)

func newAsyncMock() (*Mock, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"), config.WithAsyncSettle())

	return New(opts), fc
}

func TestRepositoryCreationTemplateValidationAndLimits(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	base := func() *driver.RepositoryCreationTemplate {
		return &driver.RepositoryCreationTemplate{Prefix: "a", AppliedFor: []string{appliedForCreateOnPush}}
	}

	tests := []struct {
		name   string
		mutate func(*driver.RepositoryCreationTemplate)
	}{
		{"bad prefix", func(t *driver.RepositoryCreationTemplate) { t.Prefix = "A B" }},
		{"empty prefix", func(t *driver.RepositoryCreationTemplate) { t.Prefix = "" }},
		{"no appliedFor", func(t *driver.RepositoryCreationTemplate) { t.AppliedFor = nil }},
		{"bad appliedFor", func(t *driver.RepositoryCreationTemplate) { t.AppliedFor = []string{"NOPE"} }},
		{"bad mutability", func(t *driver.RepositoryCreationTemplate) { t.ImageTagMutability = "SOMETIMES" }},
		{"long description", func(t *driver.RepositoryCreationTemplate) { t.Description = string(make([]byte, 257)) }},
		{"too many filters", func(t *driver.RepositoryCreationTemplate) {
			t.ImageTagMutabilityExclusionFilters = make([]driver.TagMutabilityExclusionFilter, 6)
		}},
		{"bad encryption", func(t *driver.RepositoryCreationTemplate) {
			t.Encryption = &driver.EncryptionConfig{Type: "ROT13"}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tpl := base()
			tt.mutate(tpl)
			_, err := m.CreateRepositoryCreationTemplate(ctx, tpl)
			require.Error(t, err)
		})
	}

	for i := 0; i < maxTemplates; i++ {
		_, err := m.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{
			Prefix: fmt.Sprintf("p%d", i), AppliedFor: []string{appliedForReplication},
		})
		require.NoError(t, err)
	}

	_, err := m.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{Prefix: "extra", AppliedFor: []string{appliedForReplication}})
	assert.Equal(t, excLimitExceeded, cerrors.ReasonOf(err))
}

func TestRepositoryCreationTemplateMatching(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	for _, tpl := range []driver.RepositoryCreationTemplate{
		{Prefix: templateRootPrefix, AppliedFor: []string{appliedForCreateOnPush}, ImageTagMutability: mutableTag, Description: "root"},
		{Prefix: "team", AppliedFor: []string{appliedForCreateOnPush}, ImageTagMutability: immutableTag, Description: "team"},
		{Prefix: "team/api", AppliedFor: []string{appliedForReplication}, Description: "api"},
	} {
		_, err := m.CreateRepositoryCreationTemplate(ctx, &tpl)
		require.NoError(t, err)
	}

	// The longest prefix that applies to the path wins; team/api is replication
	// only, so create-on-push falls back to team, then ROOT.
	repo, err := m.CreateRepositoryFromTemplate(ctx, "team/api", appliedForCreateOnPush)
	require.NoError(t, err)
	assert.Equal(t, immutableTag, repo.ImageTagMutability)

	repo, err = m.CreateRepositoryFromTemplate(ctx, "teamwork/x", appliedForCreateOnPush)
	require.NoError(t, err)
	assert.Equal(t, mutableTag, repo.ImageTagMutability, "teamwork/ is not under the team/ prefix")

	_, err = m.CreateRepositoryFromTemplate(ctx, "x/y", appliedForPullThrough)
	assert.Equal(t, excRepositoryNotFound, cerrors.ReasonOf(err), "no template applies to pull through")

	// Creating again returns the existing repository rather than failing.
	again, err := m.CreateRepositoryFromTemplate(ctx, "team/api", appliedForCreateOnPush)
	require.NoError(t, err)
	assert.Equal(t, "team/api", again.Name)
}

func TestRepositoryCreationTemplatePersistsAndAppliesPolicies(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{
		Prefix: "svc", AppliedFor: []string{appliedForCreateOnPush},
		LifecyclePolicy: `{"rules":[]}`, RepositoryPolicy: `{"Version":"2012-10-17"}`,
		ResourceTags: map[string]string{"a": "b"}, CustomRoleARN: "arn:aws:iam::123456789012:role/r",
	})
	require.NoError(t, err)

	data, err := snapshottest.Take(ctx, m, snapshot.Options{})
	require.NoError(t, err)

	restored, _ := newTestMock()
	require.NoError(t, restored.Restore(ctx, data))

	tpls, id, err := restored.DescribeRepositoryCreationTemplates(ctx, nil)
	require.NoError(t, err)
	require.Len(t, tpls, 1)
	assert.Equal(t, "123456789012", id)
	assert.Equal(t, "svc", tpls[0].Prefix)

	_, err = restored.CreateRepositoryFromTemplate(ctx, "svc/web", appliedForCreateOnPush)
	require.NoError(t, err)

	pol, err := restored.GetLifecyclePolicy(ctx, "svc/web")
	require.NoError(t, err)
	assert.Equal(t, `{"rules":[]}`, pol.Document)
}

func TestImageScanFindingsMatchCounts(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()
	createTestRepo(t, m, "fnd")
	pushTestImage(t, m, "fnd", "v1")

	_, err := m.ImageScanFindings(ctx, "fnd", "v1")
	require.Error(t, err, "no scan yet")
	assert.Equal(t, excScanNotFound, cerrors.ReasonOf(err))

	_, err = m.StartImageScan(ctx, "fnd", "v1")
	require.NoError(t, err)

	res, err := m.ImageScanFindings(ctx, "fnd", "v1")
	require.NoError(t, err)

	per := map[string]int{}
	for _, f := range res.Findings {
		per[f.Severity]++

		assert.Regexp(t, `^CVE-\d{4}-\d+$`, f.Name)
	}

	for sev, n := range res.SeverityCounts {
		assert.Equal(t, n, per[sev], sev)
	}

	// Enhanced scanning lists enhanced findings with the same counts.
	_, _, err = m.PutRegistryScanningConfiguration(ctx, driver.RegistryScanningConfiguration{ScanType: scanTypeEnhanced})
	require.NoError(t, err)

	enh, err := m.ImageScanFindings(ctx, "fnd", "v1")
	require.NoError(t, err)
	assert.True(t, enh.Enhanced)
	assert.Empty(t, enh.Findings)
	assert.Len(t, enh.EnhancedFindings, len(res.Findings))
}

func TestScanAndPreviewSettleWithClock(t *testing.T) {
	ctx := context.Background()
	m, fc := newAsyncMock()
	createTestRepo(t, m, "scn")
	pushTestImage(t, m, "scn", "v1")

	started, err := m.StartImageScan(ctx, "scn", "v1")
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, started.Status)

	cur, err := m.GetImageScanResults(ctx, "scn", "v1")
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, cur.Status)

	fc.Advance(time.Minute)

	cur, err = m.GetImageScanResults(ctx, "scn", "v1")
	require.NoError(t, err)
	assert.Equal(t, scanStatusComplete, cur.Status)

	require.NoError(t, m.PutLifecyclePolicy(ctx, "scn", driver.LifecyclePolicy{
		Document: `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		Rules:    []driver.LifecycleRule{{Priority: 1, TagStatus: "any", CountType: "imageCountMoreThan", CountValue: 1, Action: "expire"}},
	}))

	_, _, _, err = m.GetLifecyclePolicyPreview(ctx, "scn")
	require.Error(t, err)
	assert.Equal(t, "LifecyclePolicyPreviewNotFoundException", cerrors.ReasonOf(err))

	_, status, err := m.StartLifecyclePolicyPreview(ctx, "scn", nil)
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, status)

	_, _, err = m.StartLifecyclePolicyPreview(ctx, "scn", nil)
	assert.Equal(t, "LifecyclePolicyPreviewInProgressException", cerrors.ReasonOf(err))

	_, _, status, err = m.GetLifecyclePolicyPreview(ctx, "scn")
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, status)

	fc.Advance(time.Minute)

	_, _, status, err = m.GetLifecyclePolicyPreview(ctx, "scn")
	require.NoError(t, err)
	assert.Equal(t, scanStatusComplete, status)

	// Deleting the repository drops its preview.
	require.NoError(t, m.DeleteRepository(ctx, "scn", true))
	createTestRepo(t, m, "scn")
	_, _, _, err = m.GetLifecyclePolicyPreview(ctx, "scn")
	assert.Equal(t, "LifecyclePolicyPreviewNotFoundException", cerrors.ReasonOf(err))
}

func TestRecordPullOnGetImage(t *testing.T) {
	ctx := context.Background()
	m, fc := newTestMock()
	createTestRepo(t, m, "pul")
	img := pushTestImage(t, m, "pul", "v1")

	got, err := m.LookupImage(ctx, "pul", "v1")
	require.NoError(t, err)
	assert.Empty(t, got.LastPulledAt, "a lookup is not a pull")

	fc.Advance(time.Hour)

	_, err = m.GetImage(ctx, "pul", img.Digest)
	require.NoError(t, err)

	got, err = m.LookupImage(ctx, "pul", "v1")
	require.NoError(t, err)
	assert.Equal(t, fc.Now().UTC().Format(time.RFC3339), got.LastPulledAt)
}

func TestScanningConfigurationWildcard(t *testing.T) {
	assert.True(t, wildcardMatch("*", "a/b"))
	assert.True(t, wildcardMatch("prod*", "prod/web"))
	assert.False(t, wildcardMatch("prod*", "dev/prod"))
	assert.True(t, wildcardMatch("a.b", "a.b"))
	assert.False(t, wildcardMatch("a.b", "axb"))
}

func TestDeleteRepositoryClearsAsyncWindows(t *testing.T) {
	ctx := context.Background()
	m, _ := newAsyncMock()
	createTestRepo(t, m, "win")
	pushTestImage(t, m, "win", "v1")
	require.NoError(t, m.PutLifecyclePolicy(ctx, "win", previewPolicy()))

	_, err := m.StartImageScan(ctx, "win", "v1")
	require.NoError(t, err)

	_, _, err = m.StartLifecyclePolicyPreview(ctx, "win", nil)
	require.NoError(t, err)

	require.NoError(t, m.DeleteRepository(ctx, "win", true))
	createTestRepo(t, m, "win")
	pushTestImage(t, m, "win", "v1")
	require.NoError(t, m.PutLifecyclePolicy(ctx, "win", previewPolicy()))

	_, _, err = m.StartLifecyclePolicyPreview(ctx, "win", nil)
	require.NoError(t, err, "a recreated repository must not inherit the old preview's IN_PROGRESS window")

	// The new image's scan is not inheriting the deleted one's window either.
	_, err = m.StartImageScan(ctx, "win", "v1")
	require.NoError(t, err)
}

func previewPolicy() driver.LifecyclePolicy {
	return driver.LifecyclePolicy{
		Document: `{"rules":[]}`,
		Rules:    []driver.LifecycleRule{{Priority: 1, TagStatus: "any", CountType: "imageCountMoreThan", CountValue: 1, Action: "expire"}},
	}
}

func TestConcurrentStartLifecyclePolicyPreviewAllowsOne(t *testing.T) {
	ctx := context.Background()
	m, _ := newAsyncMock()
	createTestRepo(t, m, "race")
	pushTestImage(t, m, "race", "v1")
	require.NoError(t, m.PutLifecyclePolicy(ctx, "race", previewPolicy()))

	const workers = 16

	var (
		wg      sync.WaitGroup
		ok      atomic.Int32
		blocked atomic.Int32
	)

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, _, err := m.StartLifecyclePolicyPreview(ctx, "race", nil)

			switch {
			case err == nil:
				ok.Add(1)
			case cerrors.ReasonOf(err) == "LifecyclePolicyPreviewInProgressException":
				blocked.Add(1)
			}
		}()
	}

	wg.Wait()
	assert.Equal(t, int32(1), ok.Load())
	assert.Equal(t, int32(workers-1), blocked.Load())
}

func TestSnapshotPersistsPreviewsAndReplacesTemplates(t *testing.T) {
	ctx := context.Background()
	src, _ := newTestMock()
	createTestRepo(t, src, "snap")
	pushTestImage(t, src, "snap", "v1")
	pushTestImage(t, src, "snap", "v2")
	require.NoError(t, src.PutLifecyclePolicy(ctx, "snap", previewPolicy()))

	_, _, err := src.StartLifecyclePolicyPreview(ctx, "snap", nil)
	require.NoError(t, err)

	want, _, _, err := src.GetLifecyclePolicyPreview(ctx, "snap")
	require.NoError(t, err)
	require.NotEmpty(t, want)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	// The target holds a template the snapshot does not have; restore replaces it.
	dst, _ := newTestMock()
	_, err = dst.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{
		Prefix: "stale", AppliedFor: []string{appliedForCreateOnPush},
	})
	require.NoError(t, err)
	require.NoError(t, dst.Restore(ctx, data))

	tpls, _, err := dst.DescribeRepositoryCreationTemplates(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, tpls, "restore must replace templates with the snapshot's (none)")

	got, _, status, err := dst.GetLifecyclePolicyPreview(ctx, "snap")
	require.NoError(t, err)
	assert.Equal(t, scanStatusComplete, status)
	assert.Equal(t, want, got)
}

func TestRetagOfScannedImageKeepsScanComplete(t *testing.T) {
	ctx := context.Background()
	m, fc := newAsyncMock()

	_, err := m.CreateRepository(ctx, driver.RepositoryConfig{Name: "retag", ImageScanOnPush: true})
	require.NoError(t, err)

	first, err := m.PutImage(ctx, &driver.ImageManifest{Repository: "retag", Tag: "v1", SizeBytes: 1, Manifest: `{"a":1}`})
	require.NoError(t, err)

	scan, err := m.GetImageScanResults(ctx, "retag", "v1")
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, scan.Status)

	fc.Advance(time.Minute)

	_, err = m.PutImage(ctx, &driver.ImageManifest{Repository: "retag", Tag: "v2", Digest: first.Digest, SizeBytes: 1, Manifest: `{"a":1}`})
	require.NoError(t, err)

	scan, err = m.GetImageScanResults(ctx, "retag", "v2")
	require.NoError(t, err)
	assert.Equal(t, scanStatusComplete, scan.Status, "re-tagging a scanned digest must not restart its scan")
}

func TestCreateRepositoryFromTemplateIsAtomicAndNeedsRole(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestMock()

	_, err := m.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{
		Prefix: "kms", AppliedFor: []string{appliedForCreateOnPush},
		Encryption: &driver.EncryptionConfig{Type: "KMS"},
	})
	require.NoError(t, err)

	_, err = m.CreateRepositoryFromTemplate(ctx, "kms/app", appliedForCreateOnPush)
	require.Error(t, err)
	assert.True(t, cerrors.IsPermissionDenied(err))

	_, err = m.GetRepository(ctx, "kms/app")
	require.Error(t, err, "a failed creation leaves no repository")

	_, err = m.CreateRepositoryCreationTemplate(ctx, &driver.RepositoryCreationTemplate{
		Prefix: "pol", AppliedFor: []string{appliedForCreateOnPush}, RepositoryPolicy: `{"Version":"2012-10-17"}`,
		LifecyclePolicy: `{"rules":[]}`,
	})
	require.NoError(t, err)

	// A reader racing the create sees either no repository or one that already
	// carries both policies.
	var wg sync.WaitGroup

	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; i < 200; i++ {
			if _, gerr := m.GetRepository(ctx, "pol/app"); gerr != nil {
				continue
			}

			m.mu.Lock()
			rd, _ := m.repos.Get("pol/app")
			complete := rd.repoPolicy != "" && rd.policy != nil
			m.mu.Unlock()

			assert.True(t, complete, "repository visible without its template policies")

			return
		}
	}()

	_, err = m.CreateRepositoryFromTemplate(ctx, "pol/app", appliedForCreateOnPush)
	require.NoError(t, err)
	wg.Wait()
}
