package configservice

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// SnapshotStore writes the files Config delivers. The S3 mock satisfies it.
type SnapshotStore interface {
	PutObject(ctx context.Context, bucket, key string, data []byte, contentType string, metadata map[string]string) error
	// BucketExists reports whether the bucket exists in any Region.
	BucketExists(name string) bool
}

// SetSnapshotStore wires the S3 backend behind a delivery channel's bucket.
// Unwired, any bucket name is accepted and a snapshot delivery fails.
func (m *Mock) SetSnapshotStore(s SnapshotStore) {
	m.snapshotStore = s
}

// Snapshot delivery message types.
const (
	snapshotStarted   = "ConfigurationSnapshotDeliveryStarted"
	snapshotCompleted = "ConfigurationSnapshotDeliveryCompleted"
	snapshotFailed    = "ConfigurationSnapshotDeliveryFailed"
)

type snapshotFile struct {
	FileVersion        string      `json:"fileVersion"`
	ConfigSnapshotID   string      `json:"configSnapshotId"`
	ConfigurationItems []*itemJSON `json:"configurationItems"`
}

type snapshotDeliveryDetail struct {
	ConfigSnapshotID         string `json:"configSnapshotId"`
	S3ObjectKey              string `json:"s3ObjectKey,omitempty"`
	S3Bucket                 string `json:"s3Bucket,omitempty"`
	ErrorCode                string `json:"errorCode,omitempty"`
	ErrorMessage             string `json:"errorMessage,omitempty"`
	NotificationCreationTime string `json:"notificationCreationTime"`
	MessageType              string `json:"messageType"`
	RecordVersion            string `json:"recordVersion"`
}

// DeliverConfigSnapshot writes a gzipped snapshot of every recorded item to the
// channel's bucket and returns its id. The start and the outcome are published
// to EventBridge and to the channel's SNS topic, and the outcome shows in
// DescribeDeliveryChannelStatus. As in Config the call itself succeeds even when
// the delivery then fails.
func (m *Mock) DeliverConfigSnapshot(ctx context.Context, channelName string) (string, error) {
	cd, ok := m.channels.Get(channelName)
	if !ok {
		return "", noSuchDeliveryChannel(channelName)
	}

	if m.recorders.Len() == 0 {
		return "", noAvailableConfigurationRecorder()
	}

	if !m.isRecording() {
		return "", noRunningConfigurationRecorder()
	}

	m.syncResources(ctx)

	ch := copyChannel(&cd.ch)
	id := idgen.UUID()
	m.publishDelivery(ctx, &snapshotDeliveryDetail{ConfigSnapshotID: id, MessageType: snapshotStarted})

	at := m.now()
	key := m.snapshotKey(&ch, id, at)
	outcome := &snapshotDeliveryDetail{
		ConfigSnapshotID: id, S3Bucket: ch.S3BucketName, S3ObjectKey: key, MessageType: snapshotCompleted,
	}

	info := driver.DeliveryInfo{LastStatus: driver.DeliverySuccess, LastAttemptTime: at, LastSuccessfulTime: at}

	if err := m.writeSnapshot(ctx, ch.S3BucketName, key, id); err != nil {
		info = driver.DeliveryInfo{
			LastStatus: driver.DeliveryFailure, LastAttemptTime: at,
			LastErrorCode: s3ErrorCode(err), LastErrorMessage: errors.Message(err),
		}
		outcome = &snapshotDeliveryDetail{
			ConfigSnapshotID: id, MessageType: snapshotFailed,
			ErrorCode: info.LastErrorCode, ErrorMessage: info.LastErrorMessage,
		}
	}

	_ = m.editChannel(cd, func(cur *channelData) error {
		if cur.id != cd.id {
			return noSuchDeliveryChannel(channelName)
		}

		if prev := cur.ch.SnapshotDelivery; prev != nil && info.LastSuccessfulTime.IsZero() {
			info.LastSuccessfulTime = prev.LastSuccessfulTime
		}

		cur.ch.SnapshotDelivery = &info

		return nil
	})

	m.publishDelivery(ctx, outcome)

	return id, nil
}

func (m *Mock) isRecording() bool {
	recs := m.allRecorders()
	for i := range recs {
		if recs[i].Recording {
			return true
		}
	}

	return false
}

// snapshotKey is the object key Config writes a snapshot under. The date in the
// path has no leading zeros. The prefix is used as it is: S3 keys are not paths.
func (m *Mock) snapshotKey(ch *driver.DeliveryChannel, id string, at time.Time) string {
	account, region := m.opts.AccountID, m.opts.Region

	key := fmt.Sprintf("AWSLogs/%s/Config/%s/%s/ConfigSnapshot/%s_Config_%s_ConfigSnapshot_%s_%s.json.gz",
		account, region, at.Format("2006/1/2"), account, region, at.Format("20060102T150405Z"), id)
	if ch.S3KeyPrefix == "" {
		return key
	}

	return ch.S3KeyPrefix + "/" + key
}

func (m *Mock) writeSnapshot(ctx context.Context, bucket, key, id string) error {
	if m.snapshotStore == nil {
		return noSuchBucket(bucket)
	}

	items := m.allItems()
	file := snapshotFile{
		FileVersion: messageVersion, ConfigSnapshotID: id, ConfigurationItems: make([]*itemJSON, 0, len(items)),
	}

	for i := range items {
		file.ConfigurationItems = append(file.ConfigurationItems, toItemJSON(&items[i]))
	}

	var buf bytes.Buffer

	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(file); err != nil {
		return err
	}

	if err := zw.Close(); err != nil {
		return err
	}

	return m.snapshotStore.PutObject(ctx, bucket, key, buf.Bytes(), "application/json", nil)
}

func (m *Mock) publishDelivery(ctx context.Context, d *snapshotDeliveryDetail) {
	verbs := map[string]string{snapshotStarted: "Started", snapshotCompleted: "Completed", snapshotFailed: "Failed"}

	d.RecordVersion = "1.1"
	d.NotificationCreationTime = eventTime(m.now())

	m.events.Emit(ctx, eventSource, eventSnapshotDelivery, d)
	m.notify(ctx, "Configuration Snapshot Delivery "+verbs[d.MessageType]+" for Account "+m.opts.AccountID, d)
}
