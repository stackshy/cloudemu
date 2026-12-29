package opensearch_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// gateClock blocks the next reader of the time once armed. A search reads the
// time while it holds the cluster, which makes it a search that does not end
// until the test says so.
type gateClock struct {
	config.Clock
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (c *gateClock) Now() time.Time {
	if c.armed.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.release
	}

	return c.Clock.Now()
}

func TestRunningSearchBlocksNothingElse(t *testing.T) {
	clock := &gateClock{Clock: config.NewFakeClock(time.Now()), entered: make(chan struct{}), release: make(chan struct{})}
	m := opensearch.New(config.NewOptions(config.WithClock(clock)))
	ctx := context.Background()
	createDomain(t, m, "dom")

	c, err := m.Cluster(ctx, "dom")
	if err != nil {
		t.Fatal(err)
	}

	if _, err = c.IndexDocument("i", "1", []byte(`{"a":1}`), searchengine.WriteOptions{}); err != nil {
		t.Fatal(err)
	}

	clock.armed.Store(true)

	searched := make(chan error, 1)

	go func() {
		_, serr := c.Search("i", []byte(`{}`), searchengine.ResolveOptions{})
		searched <- serr
	}()

	<-clock.entered

	others := make(chan error, 1)

	go func() { others <- useDomain(ctx, m) }()

	select {
	case err = <-others:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("a request waits for a running search")
	}

	close(clock.release)

	if err = <-searched; err != nil {
		t.Fatal(err)
	}
}

// useDomain reads a document and changes the configuration and the version of
// the domain, and checks that the data plane reports each change at once.
func useDomain(ctx context.Context, m *opensearch.Mock) error {
	c, err := m.Cluster(ctx, "dom")
	if err != nil {
		return err
	}

	if doc, err := c.GetDocument("i", "1"); err != nil || !doc.Found {
		return fmt.Errorf("GetDocument = %+v, %w", doc, err)
	}

	nodes := int32(3)
	if _, _, err = m.UpdateDomainConfig(ctx, driver.UpdateDomainConfigInput{
		DomainName: "dom", ClusterConfig: &driver.ClusterConfigPatch{InstanceCount: &nodes},
	}); err != nil {
		return err
	}

	if _, err = m.UpgradeDomain(ctx, "dom", "OpenSearch_3.1", true, nil); err != nil {
		return err
	}

	if h, err := m.DescribeDomainHealth(ctx, "dom"); err != nil || string(h["DataNodeCount"]) != `"3"` {
		return fmt.Errorf("DescribeDomainHealth = %s, %w", h, err)
	}

	if c, err = m.Cluster(ctx, "dom"); err != nil {
		return err
	}

	return checkProfile(c, 3, 3)
}

func checkProfile(c *searchengine.Cluster, nodes, major int) error {
	h, err := c.Health("")
	if err != nil || h.DataNodes != nodes || c.Version().Major != major {
		return fmt.Errorf("data plane = %+v, version %+v, %w; want %d nodes and version %d", h, c.Version(), err, nodes, major)
	}

	return nil
}

func TestRestoredDomainReportsItsConfig(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()

	if _, err := m.CreateDomain(ctx, driver.CreateDomainInput{
		DomainName: "dom", EngineVersion: "OpenSearch_1.3", ClusterConfig: driver.ClusterConfig{InstanceCount: 2},
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := snapshottest.Take(ctx, m, snapshot.Options{})
	if err != nil {
		t.Fatal(err)
	}

	restored := newMock(t)
	if err = restored.Restore(ctx, raw); err != nil {
		t.Fatal(err)
	}

	c, err := restored.Cluster(ctx, "dom")
	if err != nil {
		t.Fatal(err)
	}

	if err = checkProfile(c, 2, 1); err != nil {
		t.Fatal(err)
	}
}

func TestDeletingDomainRefusesChanges(t *testing.T) {
	m, clock := settling(t)
	ctx := context.Background()
	createDomain(t, m, "gone")
	clock.Advance(time.Minute)

	if _, err := m.DeleteDomain(ctx, "gone"); err != nil {
		t.Fatal(err)
	}

	nodes := int32(3)
	patch := &driver.ClusterConfigPatch{InstanceCount: &nodes}

	for _, dryRun := range []bool{false, true} {
		_, _, err := m.UpdateDomainConfig(ctx, driver.UpdateDomainConfigInput{DomainName: "gone", ClusterConfig: patch, DryRun: dryRun})
		wantException(t, err, driver.ExValidation)
	}

	_, err := m.UpgradeDomain(ctx, "gone", "OpenSearch_3.1", true, nil)
	wantException(t, err, driver.ExValidation)

	st, err := m.DescribeDomain(ctx, "gone")
	if err != nil || st.ClusterConfig.InstanceCount != 1 || st.EngineVersion == "OpenSearch_3.1" {
		t.Fatalf("domain = %+v, %v, want it unchanged", st, err)
	}

	_, err = m.CreateIndex(ctx, "gone", "i", map[string]json.RawMessage{})
	wantException(t, err, driver.ExDependencyFailure)
}
