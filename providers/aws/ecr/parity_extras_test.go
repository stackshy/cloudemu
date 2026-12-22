package ecr

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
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
	assert.Equal(t, excLimitExceeded, ecrException(err))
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
	assert.Equal(t, excRepositoryNotFound, ecrException(err), "no template applies to pull through")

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
		ResourceTags: map[string]string{"a": "b"},
	})
	require.NoError(t, err)

	data, err := m.Snapshot(ctx, false)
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
	assert.Equal(t, excScanNotFound, ecrException(err))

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
	assert.Equal(t, "LifecyclePolicyPreviewNotFoundException", ecrException(err))

	_, status, err := m.StartLifecyclePolicyPreview(ctx, "scn", nil)
	require.NoError(t, err)
	assert.Equal(t, scanStatusInProgress, status)

	_, _, err = m.StartLifecyclePolicyPreview(ctx, "scn", nil)
	assert.Equal(t, "LifecyclePolicyPreviewInProgressException", ecrException(err))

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
	assert.Equal(t, "LifecyclePolicyPreviewNotFoundException", ecrException(err))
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
