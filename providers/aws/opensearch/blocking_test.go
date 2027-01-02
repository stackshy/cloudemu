package opensearch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/providers/aws/opensearch"
	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// gateClock blocks the next search that reads the time once armed. A search
// reads the time while it holds the cluster, which makes it a search that does
// not end until the test says so.
type gateClock struct {
	config.Clock
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (c *gateClock) Now() time.Time {
	if bytes.Contains(debug.Stack(), []byte("searchcluster.(*Cluster).Search")) && c.armed.CompareAndSwap(true, false) {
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

	putDoc(t, m, "dom", "i", "1", `{"a":1}`)

	clock.armed.Store(true)

	searched := make(chan error, 1)

	go func() {
		_, serr := m.SearchDocuments(ctx, "dom", driver.SearchInput{IndexSelector: driver.IndexSelector{Names: "i"}})
		searched <- serr
	}()

	<-clock.entered

	others := make(chan error, 1)

	go func() { others <- useDomain(ctx, m) }()

	select {
	case err := <-others:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("a request waits for a running search")
	}

	close(clock.release)

	if err := <-searched; err != nil {
		t.Fatal(err)
	}
}

// useDomain reads a document and changes the configuration and the version of
// the domain, and checks that the data plane reports each change at once.
func useDomain(ctx context.Context, m *opensearch.Mock) error {
	doc, err := m.GetDocument(ctx, "dom", &driver.GetDocumentInput{Index: "i", ID: "1"})
	if err != nil || !doc.Found {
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

	return checkProfile(ctx, m, 3, "3.1.0")
}

func checkProfile(ctx context.Context, m *opensearch.Mock, nodes int, version string) error {
	h, err := m.GetClusterHealth(ctx, "dom", driver.ClusterHealthInput{})
	if err != nil || h.DataNodes != nodes {
		return fmt.Errorf("health = %+v, %w; want %d nodes", h, err, nodes)
	}

	info, err := m.GetClusterInfo(ctx, "dom")
	if v, _ := info["version"].(map[string]any); err != nil || v["number"] != version {
		return fmt.Errorf("info = %v, %w; want version %s", info, err, version)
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

	if err = checkProfile(ctx, restored, 2, "1.3.0"); err != nil {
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
