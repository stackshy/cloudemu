package searchcluster

import (
	"testing"
	"time"
)

func TestWithProfileDoesNotWaitForASearch(t *testing.T) {
	c, _ := newTestCluster(t)

	c.mu.RLock() // a running search
	defer c.mu.RUnlock()

	done := make(chan struct{})

	go func() {
		defer close(done)
		c = c.WithProfile(&Profile{ClusterName: "1:d", EngineVersion: "OpenSearch_3.1", DataNodes: 1})
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("WithProfile waits for a running search")
	}

	if v := c.Version(); v.Major != 3 {
		t.Fatalf("version = %+v, want 3", v)
	}
}
