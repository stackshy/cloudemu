package loadbalancer

import (
	"bytes"
	"context"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/internal/snapshot/snapshottest"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedLB populates a mock across all of its serialized state so a round-trip has
// to carry every store and map.
func seedLB(t *testing.T, m *Mock) (lbARN, tgARN string) {
	t.Helper()
	ctx := context.Background()

	lb, err := m.CreateLoadBalancer(ctx, driver.LBConfig{Name: "web-lb", Type: "application"})
	require.NoError(t, err)
	lbARN = lb.ARN

	tg, err := m.CreateTargetGroup(ctx, driver.TargetGroupConfig{
		Name: "web-tg", Protocol: "HTTP", Port: 80, TargetType: "instance",
	})
	require.NoError(t, err)
	tgARN = tg.ARN

	_, err = m.CreateListener(ctx, driver.ListenerConfig{
		LBARN: lbARN, Protocol: "HTTP", Port: 80, TargetGroupARN: tgARN,
	})
	require.NoError(t, err)

	require.NoError(t, m.RegisterTargets(ctx, tgARN, []driver.Target{
		{ID: "inst-aaaa", Port: 80}, {ID: "inst-bbbb", Port: 8080},
	}))

	require.NoError(t, m.PutLBAttributes(ctx, lbARN, driver.LBAttributes{DeletionProtection: true}))

	return lbARN, tgARN
}

// TestSnapshotRestoreRoundTrip proves the Cloud Load Balancing mock serializes
// its entire state and restores it into a fresh mock identity-preservingly.
func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()
	lbARN, tgARN := seedLB(t, src)

	data, err := snapshottest.Take(ctx, src, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	if !bytes.Equal(data.State, data2.State) {
		t.Fatalf("snapshot not stable across restore:\n first=%s\nsecond=%s", data.State, data2.State)
	}

	lbs, err := dst.DescribeLoadBalancers(ctx, []string{lbARN})
	require.NoError(t, err)
	require.Len(t, lbs, 1)
	assert.Equal(t, lbARN, lbs[0].ARN)

	health, err := dst.DescribeTargetHealth(ctx, tgARN)
	require.NoError(t, err)
	assert.Len(t, health, 2)

	attrs, err := dst.GetLBAttributes(ctx, lbARN)
	require.NoError(t, err)
	require.NotNil(t, attrs)
	assert.True(t, attrs.DeletionProtection)
}

// TestSnapshotEmpty confirms a fresh mock snapshots and restores without error.
func TestSnapshotEmpty(t *testing.T) {
	ctx := context.Background()

	src := newTestMock()

	data, err := snapshottest.Take(ctx, src, snapshot.Options{})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))

	data2, err := snapshottest.Take(ctx, dst, snapshot.Options{})
	require.NoError(t, err)

	assert.True(t, bytes.Equal(data.State, data2.State))
}

// A rule and a listener that name no protocol or tier are stored with the
// defaults, and those of an old snapshot get them when it is restored.
func TestRuleDefaultsStored(t *testing.T) {
	ctx := context.Background()
	m := newTestMock()
	arn := seedFR(t, m, "fr")

	check := func(m *Mock) {
		assert.Equal(t, "TCP", storedTag(t, m, arn, driver.GCPRuleProtocolTag))
		assert.Equal(t, "PREMIUM", storedTag(t, m, arn, driver.GCPRuleNetworkTierTag))

		listeners, err := m.DescribeListeners(ctx, arn)
		require.NoError(t, err)
		require.Len(t, listeners, 1)
		assert.Equal(t, "TCP", listeners[0].Protocol)
	}

	li, err := m.CreateListener(ctx, driver.ListenerConfig{LBARN: arn, Port: 80})
	require.NoError(t, err)
	check(m)

	m.lbs.Update(arn, func(lb driver.LBInfo) driver.LBInfo {
		lb.Tags = nil
		return lb
	})
	m.listeners.Update(li.ARN, func(l driver.ListenerInfo) driver.ListenerInfo {
		l.Protocol = ""
		return l
	})

	data, err := snapshottest.Take(ctx, m, snapshot.Options{IncludeBodies: true})
	require.NoError(t, err)

	dst := newTestMock()
	require.NoError(t, dst.Restore(ctx, data))
	check(dst)
}
