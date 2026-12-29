package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestCheckOCIKeyVault(t *testing.T) {
	require.NoError(t, CheckOCIKeyVault("key", "own", "own"))

	for _, endpoint := range []string{"other", ""} {
		assert.True(t, cerrors.IsNotFound(CheckOCIKeyVault("key", "own", endpoint)), endpoint)
	}
}
