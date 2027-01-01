package resourcegroups_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/stretchr/testify/require"
)

// TestDeleteMissingResourceGroupIsNotFound checks that deleting a group that
// does not exist fails with 404 ResourceGroupNotFound, as real ARM answers.
func TestDeleteMissingResourceGroupIsNotFound(t *testing.T) {
	ts := newServer(t)
	client := newRGClient(t, ts)

	_, err := client.BeginDelete(context.Background(), "never-created", nil)

	var re *azcore.ResponseError
	require.True(t, errors.As(err, &re), "err = %v", err)
	require.Equal(t, http.StatusNotFound, re.StatusCode)
	require.Equal(t, "ResourceGroupNotFound", re.ErrorCode)
}
