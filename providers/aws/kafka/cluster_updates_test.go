package kafka_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/stackshy/cloudemu/v2/providers/aws/kafka"
	"github.com/stackshy/cloudemu/v2/services/kafka/driver"
)

const staleVersion = "stale-version"

func newVolumeCluster(t *testing.T, m *kafka.Mock, name string, size int) *driver.Cluster {
	t.Helper()

	c, err := m.CreateCluster(context.Background(), driver.CreateClusterInput{
		ClusterName:         name,
		NumberOfBrokerNodes: 3,
		KafkaVersion:        "3.5.1",
		BrokerNodeGroupInfo: &driver.BrokerNodeGroupInfo{
			InstanceType: "kafka.m5.large",
			RawFields: map[string]json.RawMessage{
				"storageInfo": json.RawMessage(fmt.Sprintf(`{"ebsStorageInfo":{"volumeSize":%d}}`, size)),
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateCluster: %v", err)
	}

	return c
}

type updateCall struct {
	name   string
	opType string
	// run invokes the op; version is the currentVersion to present.
	run func(m *kafka.Mock, arn, version string) (*driver.ClusterOperation, error)
	// missing is the exception a missing cluster maps to.
	missing string
	// noVersion marks ops with no currentVersion parameter.
	noVersion bool
}

func updateCalls() []updateCall {
	ctx := context.Background()
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }

	return []updateCall{
		{"UpdateBrokerCount", "UPDATE_BROKER_COUNT", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateBrokerCount(ctx, a, v, 6)
		}, driver.ExBadRequest, false},
		{"UpdateBrokerStorage", "UPDATE_BROKER_STORAGE", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateBrokerStorage(ctx, a, v, raw(`{"targetBrokerEBSVolumeInfo":[{"kafkaBrokerNodeId":"ALL","volumeSizeGB":200}]}`))
		}, driver.ExBadRequest, false},
		{"UpdateBrokerType", "UPDATE_BROKER_TYPE", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateBrokerType(ctx, a, v, "kafka.m5.xlarge")
		}, driver.ExNotFound, false},
		{"UpdateStorage", "UPDATE_STORAGE", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateStorage(ctx, a, v, raw(`{"storageMode":"TIERED","volumeSizeGB":150}`))
		}, driver.ExNotFound, false},
		{"UpdateClusterConfiguration", "UPDATE_CLUSTER_CONFIGURATION", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateClusterConfiguration(ctx, a, v, raw(`{"configurationInfo":{"arn":"arn:cfg","revision":1}}`))
		}, driver.ExNotFound, false},
		{"UpdateClusterKafkaVersion", "UPDATE_CLUSTER_KAFKA_VERSION", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateClusterKafkaVersion(ctx, a, v, raw(`{"targetKafkaVersion":"3.6.0"}`))
		}, driver.ExNotFound, false},
		{"UpdateConnectivity", "UPDATE_CONNECTIVITY", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateConnectivity(ctx, a, v, raw(`{"connectivityInfo":{"publicAccess":{"type":"DISABLED"}}}`))
		}, driver.ExNotFound, false},
		{"UpdateMonitoring", "UPDATE_MONITORING", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateMonitoring(ctx, a, v, raw(`{"enhancedMonitoring":"PER_BROKER"}`))
		}, driver.ExBadRequest, false},
		{"UpdateSecurity", "UPDATE_SECURITY", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateSecurity(ctx, a, v, raw(`{"clientAuthentication":{"unauthenticated":{"enabled":true}}}`))
		}, driver.ExNotFound, false},
		{"UpdateRebalancing", "UPDATE_REBALANCING", func(m *kafka.Mock, a, v string) (*driver.ClusterOperation, error) {
			return m.UpdateRebalancing(ctx, a, v, raw(`{"rebalancing":{"status":"PAUSED"}}`))
		}, driver.ExNotFound, false},
		{"RebootBroker", "REBOOT_NODE", func(m *kafka.Mock, a, _ string) (*driver.ClusterOperation, error) {
			return m.RebootBroker(ctx, a, []string{"2"})
		}, driver.ExNotFound, true},
	}
}

// TestUpdateOpsRecordOperation drives every update op and asserts the recorded
// operation, the version bump and the ListClusterOperations/Describe surface.
func TestUpdateOpsRecordOperation(t *testing.T) {
	for _, tc := range updateCalls() {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock(t)
			ctx := context.Background()
			c := newVolumeCluster(t, m, "ops", 100)

			op, err := tc.run(m, c.ClusterARN, c.CurrentVersion)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}

			if op.OperationType != tc.opType || op.OperationState != "UPDATE_COMPLETE" || op.ClusterARN != c.ClusterARN {
				t.Fatalf("operation = %+v, want type %s UPDATE_COMPLETE", op, tc.opType)
			}

			if op.SourceClusterInfo == nil || op.TargetClusterInfo == nil {
				t.Fatalf("missing source/target snapshot: %+v", op)
			}

			d, _ := m.DescribeCluster(ctx, c.ClusterARN)
			if d.CurrentVersion == c.CurrentVersion {
				t.Fatal("CurrentVersion not bumped")
			}

			ops, _, err := m.ListClusterOperations(ctx, c.ClusterARN, driver.Page{})
			if err != nil || len(ops) != 1 || ops[0].OperationARN != op.OperationARN {
				t.Fatalf("ListClusterOperations = %v %+v", err, ops)
			}

			if _, err := m.DescribeClusterOperationV2(ctx, op.OperationARN); err != nil {
				t.Fatalf("DescribeClusterOperationV2: %v", err)
			}
		})
	}
}

// TestUpdateOpsStaleVersionAndMissing asserts a stale currentVersion is a
// BadRequestException that leaves the cluster untouched, and that a missing
// cluster maps to the exception the SDK models for the op. RebootBroker has no
// currentVersion, so it has no stale-version case.
func TestUpdateOpsStaleVersionAndMissing(t *testing.T) {
	missingARN := "arn:aws:kafka:us-east-1:123456789012:cluster/none/00000000-0000-0000-0000-000000000000-1"

	for _, tc := range updateCalls() {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock(t)
			c := newVolumeCluster(t, m, "stale", 100)

			if !tc.noVersion {
				_, err := tc.run(m, c.ClusterARN, staleVersion)
				wantException(t, err, driver.ExBadRequest)

				d, _ := m.DescribeCluster(context.Background(), c.ClusterARN)
				if d.CurrentVersion != c.CurrentVersion {
					t.Fatal("rejected update bumped the version")
				}

				if ops, _, _ := m.ListClusterOperations(context.Background(), c.ClusterARN, driver.Page{}); len(ops) != 0 {
					t.Fatalf("rejected update recorded an operation: %+v", ops)
				}
			}

			_, err := tc.run(m, missingARN, c.CurrentVersion)
			wantException(t, err, tc.missing)
		})
	}
}

func TestUpdateBrokerTypeApplied(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "bt", 100)

	op, err := m.UpdateBrokerType(ctx, c.ClusterARN, c.CurrentVersion, "kafka.m5.xlarge")
	if err != nil {
		t.Fatal(err)
	}

	if op.SourceClusterInfo.InstanceType != "kafka.m5.large" || op.TargetClusterInfo.InstanceType != "kafka.m5.xlarge" {
		t.Fatalf("snapshots = %+v -> %+v", op.SourceClusterInfo, op.TargetClusterInfo)
	}

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	if d.BrokerNodeGroupInfo.InstanceType != "kafka.m5.xlarge" {
		t.Fatalf("instance type = %s", d.BrokerNodeGroupInfo.InstanceType)
	}
}

func TestUpdateBrokerTypeValidation(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "btv", 100)

	for _, bad := range []string{"", "m5.large", "t3.micro"} {
		_, err := m.UpdateBrokerType(ctx, c.ClusterARN, c.CurrentVersion, bad)
		wantException(t, err, driver.ExBadRequest)
	}

	_, err := m.UpdateBrokerType(ctx, "arn:aws:kafka:us-east-1:1:cluster/none/x", "", "m5.large")
	wantException(t, err, driver.ExNotFound)

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	if d.BrokerNodeGroupInfo.InstanceType != "kafka.m5.large" || d.CurrentVersion != c.CurrentVersion {
		t.Fatalf("rejected update changed the cluster: %+v", d)
	}
}

// TestUpdateBrokerStorageNodeIDCase asserts the ALL broker id is matched
// case-insensitively; the Terraform AWS provider sends "All".
func TestUpdateBrokerStorageNodeIDCase(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "case", 100)

	_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion,
		json.RawMessage(`{"targetBrokerEBSVolumeInfo":[{"kafkaBrokerNodeId":"All","volumeSizeGB":120}]}`))
	if err != nil {
		t.Fatal(err)
	}

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	if got := storageVolumeSize(t, d.BrokerNodeGroupInfo); got != 120 {
		t.Fatalf("volume = %d, want 120", got)
	}
}

func TestUpdateStorageApplied(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "st", 100)

	op, err := m.UpdateStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"storageMode":"TIERED","volumeSizeGB":150}`))
	if err != nil {
		t.Fatal(err)
	}

	if op.TargetClusterInfo.StorageMode != "TIERED" || op.TargetClusterInfo.EBSVolumeSizeGB != 150 || op.SourceClusterInfo.EBSVolumeSizeGB != 100 {
		t.Fatalf("snapshots = %+v -> %+v", op.SourceClusterInfo, op.TargetClusterInfo)
	}

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	if d.StorageMode != "TIERED" || storageVolumeSize(t, d.BrokerNodeGroupInfo) != 150 {
		t.Fatalf("describe = mode %s size %d", d.StorageMode, storageVolumeSize(t, d.BrokerNodeGroupInfo))
	}

	// Mode-only update leaves the volume alone.
	if _, err := m.UpdateStorage(ctx, c.ClusterARN, d.CurrentVersion, json.RawMessage(`{"storageMode":"LOCAL"}`)); err != nil {
		t.Fatal(err)
	}

	d, _ = m.DescribeCluster(ctx, c.ClusterARN)
	if d.StorageMode != "LOCAL" || storageVolumeSize(t, d.BrokerNodeGroupInfo) != 150 {
		t.Fatalf("mode-only update changed volume: %s %d", d.StorageMode, storageVolumeSize(t, d.BrokerNodeGroupInfo))
	}
}

func TestStorageValidation(t *testing.T) {
	ctx := context.Background()
	brokerBody := func(size int) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"targetBrokerEBSVolumeInfo":[{"kafkaBrokerNodeId":"ALL","volumeSizeGB":%d}]}`, size))
	}

	tests := []struct {
		name string
		run  func(m *kafka.Mock, c *driver.Cluster) error
		ok   bool
	}{
		{"broker storage decrease", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion, brokerBody(50))
			return err
		}, false},
		{"broker storage equal is a no-op", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion, brokerBody(100))
			return err
		}, true},
		{"broker storage above max", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion, brokerBody(16385))
			return err
		}, false},
		{"broker storage zero", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion, brokerBody(0))
			return err
		}, false},
		{"broker storage missing volume info", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateBrokerStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{}`))
			return err
		}, false},
		{"update storage decrease", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"volumeSizeGB":10}`))
			return err
		}, false},
		{"update storage above max", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"volumeSizeGB":20000}`))
			return err
		}, false},
		{"update storage bad mode", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"storageMode":"COLD"}`))
			return err
		}, false},
		{"update storage max", func(m *kafka.Mock, c *driver.Cluster) error {
			_, err := m.UpdateStorage(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"volumeSizeGB":16384}`))
			return err
		}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock(t)
			c := newVolumeCluster(t, m, "sv", 100)
			err := tc.run(m, c)

			if tc.ok {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				return
			}

			wantException(t, err, driver.ExBadRequest)

			d, _ := m.DescribeCluster(ctx, c.ClusterARN)
			if d.CurrentVersion != c.CurrentVersion || storageVolumeSize(t, d.BrokerNodeGroupInfo) != 100 {
				t.Fatalf("rejected update changed the cluster: %+v", d)
			}
		})
	}
}

// TestStorageMissingClusterBeforeValidation checks the missing-cluster error
// wins over validation of a bad target.
func TestStorageMissingClusterBeforeValidation(t *testing.T) {
	m := newMock(t)
	missing := "arn:aws:kafka:us-east-1:1:cluster/none/x"
	ctx := context.Background()

	_, err := m.UpdateBrokerStorage(ctx, missing, "", json.RawMessage(`{}`))
	wantException(t, err, driver.ExBadRequest)

	_, err = m.UpdateStorage(ctx, missing, "", json.RawMessage(`{"storageMode":"TIERED","volumeSizeGB":1}`))
	wantException(t, err, driver.ExNotFound)

	_, err = m.UpdateBrokerType(ctx, missing, "", "bad")
	wantException(t, err, driver.ExNotFound)

	_, err = m.UpdateClusterKafkaVersion(ctx, missing, "", json.RawMessage(`{}`))
	wantException(t, err, driver.ExNotFound)

	_, err = m.RebootBroker(ctx, missing, nil)
	wantException(t, err, driver.ExNotFound)
}

// TestConcurrentStorageIncreases runs two increases at once under -race: both
// validate against the state under the cluster lock, so the final size is the
// larger one and no rejected request leaves a record.
func TestConcurrentStorageIncreases(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "race", 100)

	var wg sync.WaitGroup

	sizes := []int{300, 200}
	errs := make([]error, len(sizes))

	for i, size := range sizes {
		wg.Add(1)

		go func() {
			defer wg.Done()

			_, errs[i] = m.UpdateBrokerStorage(ctx, c.ClusterARN, "",
				json.RawMessage(fmt.Sprintf(`{"targetBrokerEBSVolumeInfo":[{"kafkaBrokerNodeId":"ALL","volumeSizeGB":%d}]}`, size)))
		}()
	}

	wg.Wait()

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	got := storageVolumeSize(t, d.BrokerNodeGroupInfo)
	ops, _, _ := m.ListClusterOperations(ctx, c.ClusterARN, driver.Page{})

	switch {
	case errs[0] != nil:
		t.Fatalf("300 GiB increase failed: %v", errs[0])
	case got != 300:
		t.Fatalf("final size = %d, want 300", got)
	case errs[1] == nil && len(ops) != 2, errs[1] != nil && len(ops) != 1:
		t.Fatalf("ops = %d with 200GiB err = %v", len(ops), errs[1])
	}

	if errs[1] != nil {
		wantException(t, errs[1], driver.ExBadRequest)
	}
}

func TestUpdateClusterKafkaVersionRequiresTarget(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "kv", 100)

	for _, body := range []string{`{}`, `{"targetKafkaVersion":""}`, ``} {
		_, err := m.UpdateClusterKafkaVersion(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(body))
		wantException(t, err, driver.ExBadRequest)
	}

	op, err := m.UpdateClusterKafkaVersion(ctx, c.ClusterARN, c.CurrentVersion, json.RawMessage(`{"targetKafkaVersion":"3.6.0"}`))
	if err != nil || op.SourceClusterInfo.KafkaVersion != "3.5.1" || op.TargetClusterInfo.KafkaVersion != "3.6.0" {
		t.Fatalf("op = %+v err = %v", op, err)
	}
}

func TestRebootBrokerValidation(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name string
		ids  []string
		ok   bool
	}{
		{"nil", nil, false},
		{"empty", []string{}, false},
		{"two ids", []string{"1", "2"}, false},
		{"zero", []string{"0"}, false},
		{"out of range", []string{"4"}, false},
		{"negative", []string{"-1"}, false},
		{"not a number", []string{"abc"}, false},
		{"huge", []string{"99999999999999999999"}, false},
		{"first", []string{"1"}, true},
		{"last", []string{"3"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newMock(t)
			c := newVolumeCluster(t, m, "rb", 100)
			op, err := m.RebootBroker(ctx, c.ClusterARN, tc.ids)

			if tc.ok {
				if err != nil || op.OperationType != "REBOOT_NODE" {
					t.Fatalf("op = %+v err = %v", op, err)
				}

				return
			}

			wantException(t, err, driver.ExBadRequest)

			if ops, _, _ := m.ListClusterOperations(ctx, c.ClusterARN, driver.Page{}); len(ops) != 0 {
				t.Fatalf("rejected reboot recorded an operation: %+v", ops)
			}
		})
	}
}

func TestUpdateOpsRawOptionsReflected(t *testing.T) {
	m := newMock(t)
	ctx := context.Background()
	c := newVolumeCluster(t, m, "raw", 100)
	v := c.CurrentVersion

	steps := []struct {
		key string
		run func(version string) (*driver.ClusterOperation, error)
	}{
		{"configurationInfo", func(v string) (*driver.ClusterOperation, error) {
			return m.UpdateClusterConfiguration(ctx, c.ClusterARN, v, json.RawMessage(`{"configurationInfo":{"arn":"arn:cfg","revision":2}}`))
		}},
		{"connectivityInfo", func(v string) (*driver.ClusterOperation, error) {
			return m.UpdateConnectivity(ctx, c.ClusterARN, v, json.RawMessage(`{"connectivityInfo":{"publicAccess":{"type":"SERVICE_PROVIDED_EIPS"}}}`))
		}},
		{"securityUpdate", func(v string) (*driver.ClusterOperation, error) {
			return m.UpdateSecurity(ctx, c.ClusterARN, v, json.RawMessage(`{"encryptionInfo":{}}`))
		}},
		{"rebalancing", func(v string) (*driver.ClusterOperation, error) {
			return m.UpdateRebalancing(ctx, c.ClusterARN, v, json.RawMessage(`{"rebalancing":{"status":"ACTIVE"}}`))
		}},
		{"monitoringUpdate", func(v string) (*driver.ClusterOperation, error) {
			return m.UpdateMonitoring(ctx, c.ClusterARN, v, json.RawMessage(`{"enhancedMonitoring":"PER_TOPIC_PER_BROKER"}`))
		}},
	}

	for _, s := range steps {
		if _, err := s.run(v); err != nil {
			t.Fatalf("%s: %v", s.key, err)
		}

		d, _ := m.DescribeCluster(ctx, c.ClusterARN)
		if len(d.RawOptions[s.key]) == 0 {
			t.Fatalf("%s not reflected in RawOptions: %v", s.key, d.RawOptions)
		}

		v = d.CurrentVersion
	}

	d, _ := m.DescribeCluster(ctx, c.ClusterARN)
	if d.EnhancedMonitoring != "PER_TOPIC_PER_BROKER" {
		t.Fatalf("enhancedMonitoring = %s", d.EnhancedMonitoring)
	}

	if ops, _, _ := m.ListClusterOperations(ctx, c.ClusterARN, driver.Page{}); len(ops) != len(steps) {
		t.Fatalf("ops = %d, want %d", len(ops), len(steps))
	}

	_, err := m.UpdateMonitoring(ctx, c.ClusterARN, v, json.RawMessage(`{"enhancedMonitoring":"LOUD"}`))
	wantException(t, err, driver.ExBadRequest)
}

// TestUpdateOpsRejectedWhileCreating asserts every update op is rejected until
// the async create window closes, then accepted. No transient update state is
// modeled: a cluster stays ACTIVE across an update.
func TestUpdateOpsRejectedWhileCreating(t *testing.T) {
	for _, tc := range updateCalls() {
		t.Run(tc.name, func(t *testing.T) {
			m, fc := newSettleMock(t)
			c := newVolumeCluster(t, m, "settle", 100)

			_, err := tc.run(m, c.ClusterARN, c.CurrentVersion)
			wantException(t, err, driver.ExBadRequest)

			fc.Advance(settleWindow)

			if _, err := tc.run(m, c.ClusterARN, c.CurrentVersion); err != nil {
				t.Fatalf("after settle: %v", err)
			}

			d, _ := m.DescribeCluster(context.Background(), c.ClusterARN)
			if d.State != driver.ClusterStateActive {
				t.Fatalf("state = %s, want ACTIVE", d.State)
			}
		})
	}
}
