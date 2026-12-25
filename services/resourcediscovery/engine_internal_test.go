package resourcediscovery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew(t *testing.T) {
	eng := New(ProviderAWS, "acct", "us-east-1", nil)
	require.NotNil(t, eng)
	assert.Equal(t, ProviderAWS, eng.provider)
}
