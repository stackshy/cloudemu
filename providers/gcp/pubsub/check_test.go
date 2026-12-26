package pubsub

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseUpdateMask(t *testing.T) {
	m, _ := newTestMock()

	got, err := m.ParseUpdateMask("Subscription", " ack_deadline_seconds,,pushConfig.push_endpoint")
	require.NoError(t, err)
	assert.Equal(t, []string{"ackDeadlineSeconds", "pushConfig.pushEndpoint"}, got)

	for _, tc := range []struct{ resource, mask, msg string }{
		{"Topic", " , ", "updateMask must be specified and non-empty"},
		{"Topic", "labels,push_config",
			"Invalid update_mask provided in the UpdateTopicRequest: 'push_config' is not a known Topic field."},
		{"Snapshot", "filter", "Invalid update_mask provided in the UpdateSnapshotRequest: 'filter' is not a known Snapshot field."},
	} {
		_, err = m.ParseUpdateMask(tc.resource, tc.mask)
		wantErr(t, err, cerrors.InvalidArgument, tc.msg)
	}
}
