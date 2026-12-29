package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGCPMessageTopic(t *testing.T) {
	assert.Equal(t, "news", GCPMessageTopic("news"))
	assert.Equal(t, "_fcm_token_target", GCPMessageTopic(""))
}
