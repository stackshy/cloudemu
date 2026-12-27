package pubsubrules

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseUpdateMask(t *testing.T) {
	got, err := Rules{}.ParseUpdateMask("Subscription", " ack_deadline_seconds,,pushConfig.push_endpoint")
	require.NoError(t, err)
	assert.Equal(t, []string{"ackDeadlineSeconds", "pushConfig.pushEndpoint"}, got)

	for _, tc := range []struct{ resource, mask, msg string }{
		{"Topic", " , ", "updateMask must be specified and non-empty"},
		{"Topic", "labels,push_config",
			"Invalid update_mask provided in the UpdateTopicRequest: 'push_config' is not a known Topic field."},
		{"Snapshot", "filter", "Invalid update_mask provided in the UpdateSnapshotRequest: 'filter' is not a known Snapshot field."},
	} {
		_, err = Rules{}.ParseUpdateMask(tc.resource, tc.mask)
		assert.True(t, cerrors.IsInvalidArgument(err), "got %v", err)
		assert.Equal(t, tc.msg, cerrors.Message(err))
	}
}
