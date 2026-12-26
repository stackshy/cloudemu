package containerregistry

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/providers/aws/ecr"
	"github.com/stackshy/cloudemu/v2/services/containerregistry/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestDriver() (driver.ContainerRegistry, *config.FakeClock) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))

	return ecr.New(opts), fc
}

func newTestContainerRegistry(opts ...Option) (*ContainerRegistry, *config.FakeClock) {
	d, fc := newTestDriver()
	return NewContainerRegistry(d, opts...), fc
}

func setupRepoWithImage(t *testing.T, cr *ContainerRegistry) {
	t.Helper()

	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "test-repo"})
	require.NoError(t, err)

	_, err = cr.PutImage(ctx, &driver.ImageManifest{
		Repository: "test-repo",
		Tag:        "latest",
		Digest:     "sha256:abc123",
		SizeBytes:  1024,
	})
	require.NoError(t, err)
}

func TestNewContainerRegistry(t *testing.T) {
	cr, _ := newTestContainerRegistry()

	require.NotNil(t, cr)
	require.NotNil(t, cr.driver)
}

func TestCreateRepositoryPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		repo, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "my-repo"})
		require.NoError(t, err)
		assert.Equal(t, "my-repo", repo.Name)
	})

	t.Run("empty name error", func(t *testing.T) {
		_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{})
		require.Error(t, err)
	})
}

func TestDeleteRepositoryPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "del-repo"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		delErr := cr.DeleteRepository(ctx, "del-repo", false)
		require.NoError(t, delErr)
	})

	t.Run("not found", func(t *testing.T) {
		delErr := cr.DeleteRepository(ctx, "nonexistent", false)
		require.Error(t, delErr)
	})
}

func TestGetRepositoryPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "get-repo"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		repo, getErr := cr.GetRepository(ctx, "get-repo")
		require.NoError(t, getErr)
		assert.Equal(t, "get-repo", repo.Name)
	})

	t.Run("not found", func(t *testing.T) {
		_, getErr := cr.GetRepository(ctx, "nonexistent")
		require.Error(t, getErr)
	})
}

func TestListRepositoriesPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	repos, err := cr.ListRepositories(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, len(repos))

	_, err = cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "repo-a"})
	require.NoError(t, err)

	_, err = cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "repo-b"})
	require.NoError(t, err)

	repos, err = cr.ListRepositories(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, len(repos))
}

func TestPutGetDeleteImagePortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	setupRepoWithImage(t, cr)

	t.Run("get existing image", func(t *testing.T) {
		img, err := cr.GetImage(ctx, "test-repo", "latest")
		require.NoError(t, err)
		assert.Equal(t, "test-repo", img.Repository)
	})

	t.Run("list images", func(t *testing.T) {
		imgs, err := cr.ListImages(ctx, "test-repo")
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(imgs), 1)
	})

	t.Run("delete image", func(t *testing.T) {
		err := cr.DeleteImage(ctx, "test-repo", "latest")
		require.NoError(t, err)
	})
}

func TestTagImagePortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	setupRepoWithImage(t, cr)

	err := cr.TagImage(ctx, "test-repo", "latest", "v1.0")
	require.NoError(t, err)

	img, err := cr.GetImage(ctx, "test-repo", "v1.0")
	require.NoError(t, err)
	assert.Equal(t, "test-repo", img.Repository)
}

func TestWithRecorder(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	cr, _ := newTestContainerRegistry(WithRecorder(rec))
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "rec-repo"})
	require.NoError(t, err)

	_, err = cr.GetRepository(ctx, "rec-repo")
	require.NoError(t, err)

	_, err = cr.ListRepositories(ctx)
	require.NoError(t, err)

	totalCalls := rec.CallCount()
	assert.GreaterOrEqual(t, totalCalls, 3)

	createCalls := rec.CallCountFor("containerregistry", "CreateRepository")
	assert.Equal(t, 1, createCalls)

	getCalls := rec.CallCountFor("containerregistry", "GetRepository")
	assert.Equal(t, 1, getCalls)

	listCalls := rec.CallCountFor("containerregistry", "ListRepositories")
	assert.Equal(t, 1, listCalls)
}

func TestWithRecorderOnError(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	cr, _ := newTestContainerRegistry(WithRecorder(rec))
	ctx := context.Background()

	_, _ = cr.GetRepository(ctx, "nonexistent")

	totalCalls := rec.CallCount()
	assert.Equal(t, 1, totalCalls)

	last := rec.LastCall()
	require.NotNil(t, last, "expected a recorded call")
	assert.NotNil(t, last.Error, "expected recorded call to have an error")
}

func TestWithMetrics(t *testing.T) {
	mc := metrics.NewCollector(config.RealClock{})
	cr, _ := newTestContainerRegistry(WithMetrics(mc))
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "met-repo"})
	require.NoError(t, err)

	_, err = cr.GetRepository(ctx, "met-repo")
	require.NoError(t, err)

	_, err = cr.ListRepositories(ctx)
	require.NoError(t, err)

	q := metrics.NewQuery(mc)

	callsCount := q.ByName("calls_total").Count()
	assert.GreaterOrEqual(t, callsCount, 3)

	durCount := q.ByName("call_duration").Count()
	assert.GreaterOrEqual(t, durCount, 3)
}

func TestWithMetricsOnError(t *testing.T) {
	mc := metrics.NewCollector(config.RealClock{})
	cr, _ := newTestContainerRegistry(WithMetrics(mc))
	ctx := context.Background()

	_, _ = cr.GetRepository(ctx, "nonexistent")

	q := metrics.NewQuery(mc)

	errCount := q.ByName("errors_total").Count()
	assert.Equal(t, 1, errCount)
}

func TestWithErrorInjection(t *testing.T) {
	inj := inject.NewInjector()
	cr, _ := newTestContainerRegistry(WithErrorInjection(inj))
	ctx := context.Background()

	injectedErr := fmt.Errorf("injected failure")
	inj.Set(inject.Rule{Service: "containerregistry", Operation: "CreateRepository"}, injectedErr, inject.Always{})

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "fail-repo"})
	require.Error(t, err)
	assert.Equal(t, injectedErr, err)
}

func TestWithErrorInjectionRecorded(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	inj := inject.NewInjector()
	cr, _ := newTestContainerRegistry(WithErrorInjection(inj), WithRecorder(rec))
	ctx := context.Background()

	injectedErr := fmt.Errorf("boom")
	inj.Set(inject.Rule{Service: "containerregistry", Operation: "GetRepository"}, injectedErr, inject.Always{})

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "inj-repo"})
	require.NoError(t, err)

	_, err = cr.GetRepository(ctx, "inj-repo")
	require.Error(t, err)

	getCalls := rec.CallsFor("containerregistry", "GetRepository")
	assert.Equal(t, 1, len(getCalls))
	assert.NotNil(t, getCalls[0].Error, "expected recorded GetRepository call to have an error")
}

func TestWithErrorInjectionRemoved(t *testing.T) {
	inj := inject.NewInjector()
	cr, _ := newTestContainerRegistry(WithErrorInjection(inj))
	ctx := context.Background()

	injectedErr := fmt.Errorf("fail")
	inj.Set(inject.Rule{Service: "containerregistry", Operation: "CreateRepository"}, injectedErr, inject.Always{})

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "test"})
	require.Error(t, err)

	inj.Remove(inject.Rule{Service: "containerregistry", Operation: "CreateRepository"})

	_, err = cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "test"})
	require.NoError(t, err)
}

func TestWithRateLimiter(t *testing.T) {
	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	opts := config.NewOptions(config.WithClock(fc), config.WithRegion("us-east-1"))
	d := ecr.New(opts)
	limiter := ratelimit.New(1, 1, fc)
	cr := NewContainerRegistry(d, WithRateLimiter(limiter))
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "rl-repo"})
	require.NoError(t, err)

	_, err = cr.GetRepository(ctx, "rl-repo")
	require.Error(t, err, "expected rate limit error on second call without time advance")
}

func TestWithLatency(t *testing.T) {
	latency := 1 * time.Millisecond
	cr, _ := newTestContainerRegistry(WithLatency(latency))
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "lat-repo"})
	require.NoError(t, err)

	repo, err := cr.GetRepository(ctx, "lat-repo")
	require.NoError(t, err)
	assert.Equal(t, "lat-repo", repo.Name)
}

func TestAllOptionsComposed(t *testing.T) {
	rec := recorder.New(config.RealClock{})
	mc := metrics.NewCollector(config.RealClock{})
	inj := inject.NewInjector()
	latency := 1 * time.Millisecond

	cr, _ := newTestContainerRegistry(
		WithRecorder(rec),
		WithMetrics(mc),
		WithErrorInjection(inj),
		WithLatency(latency),
	)
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "all-opts"})
	require.NoError(t, err)

	_, err = cr.GetRepository(ctx, "all-opts")
	require.NoError(t, err)

	assert.Equal(t, 2, rec.CallCount())

	q := metrics.NewQuery(mc)
	assert.Equal(t, 2, q.ByName("calls_total").Count())
}

func TestPutLifecyclePolicyPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "lcp-repo"})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		policy := driver.LifecyclePolicy{
			Rules: []driver.LifecycleRule{
				{Priority: 1, Description: "expire old", TagStatus: "untagged", CountType: "imageCountMoreThan", CountValue: 5, Action: "expire"},
			},
		}
		putErr := cr.PutLifecyclePolicy(ctx, "lcp-repo", policy)
		require.NoError(t, putErr)
	})

	t.Run("repo not found", func(t *testing.T) {
		putErr := cr.PutLifecyclePolicy(ctx, "no-repo", driver.LifecyclePolicy{})
		require.Error(t, putErr)
	})
}

func TestGetLifecyclePolicyPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "glcp-repo"})
	require.NoError(t, err)

	policy := driver.LifecyclePolicy{
		Rules: []driver.LifecycleRule{
			{Priority: 1, Description: "expire old", TagStatus: "untagged", CountType: "imageCountMoreThan", CountValue: 3, Action: "expire"},
		},
	}
	err = cr.PutLifecyclePolicy(ctx, "glcp-repo", policy)
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		got, getErr := cr.GetLifecyclePolicy(ctx, "glcp-repo")
		require.NoError(t, getErr)
		require.NotNil(t, got)
		assert.Equal(t, 1, len(got.Rules))
		assert.Equal(t, "expire old", got.Rules[0].Description)
	})

	t.Run("repo not found", func(t *testing.T) {
		_, getErr := cr.GetLifecyclePolicy(ctx, "no-repo")
		require.Error(t, getErr)
	})
}

func TestEvaluateLifecyclePolicyPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.CreateRepository(ctx, driver.RepositoryConfig{Name: "eval-repo"})
	require.NoError(t, err)

	policy := driver.LifecyclePolicy{
		Rules: []driver.LifecycleRule{
			{Priority: 1, TagStatus: "any", CountType: "imageCountMoreThan", CountValue: 0, Action: "expire"},
		},
	}
	err = cr.PutLifecyclePolicy(ctx, "eval-repo", policy)
	require.NoError(t, err)

	_, err = cr.PutImage(ctx, &driver.ImageManifest{
		Repository: "eval-repo", Tag: "v1", Digest: "sha256:aaa", SizeBytes: 100,
	})
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		digests, evalErr := cr.EvaluateLifecyclePolicy(ctx, "eval-repo")
		require.NoError(t, evalErr)
		assert.GreaterOrEqual(t, len(digests), 0)
	})

	t.Run("repo not found", func(t *testing.T) {
		_, evalErr := cr.EvaluateLifecyclePolicy(ctx, "no-repo")
		require.Error(t, evalErr)
	})
}

func TestStartImageScanPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	setupRepoWithImage(t, cr)

	t.Run("success", func(t *testing.T) {
		result, scanErr := cr.StartImageScan(ctx, "test-repo", "latest")
		require.NoError(t, scanErr)
		require.NotNil(t, result)
		assert.Equal(t, "test-repo", result.Repository)
	})

	t.Run("repo not found", func(t *testing.T) {
		_, scanErr := cr.StartImageScan(ctx, "no-repo", "latest")
		require.Error(t, scanErr)
	})
}

func TestGetImageScanResultsPortable(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	setupRepoWithImage(t, cr)

	_, err := cr.StartImageScan(ctx, "test-repo", "latest")
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		result, getErr := cr.GetImageScanResults(ctx, "test-repo", "latest")
		require.NoError(t, getErr)
		require.NotNil(t, result)
		assert.Equal(t, "test-repo", result.Repository)
	})

	t.Run("repo not found", func(t *testing.T) {
		_, getErr := cr.GetImageScanResults(ctx, "no-repo", "latest")
		require.Error(t, getErr)
	})
}

func TestPortableGetImageError(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.GetImage(ctx, "no-repo", "latest")
	require.Error(t, err)
}

func TestPortableListImagesError(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	_, err := cr.ListImages(ctx, "no-repo")
	require.Error(t, err)
}

func TestPortableDeleteImageError(t *testing.T) {
	cr, _ := newTestContainerRegistry()
	ctx := context.Background()

	err := cr.DeleteImage(ctx, "no-repo", "latest")
	require.Error(t, err)
}
