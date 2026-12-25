package pagination

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestEncodeDecodeKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{name: "simple", key: "bucket-a"},
		{name: "object path", key: "photos/2026/12/25/img 01.png"},
		{name: "unicode", key: "dossier/été/ß"},
		{name: "token-like", key: "k:k:"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			token := EncodeKey(tc.key)
			require.NotEmpty(t, token)
			assert.Equal(t, base64.RawURLEncoding.EncodeToString([]byte(keyPrefix+tc.key)), token, "URL-safe, no padding")

			got, err := DecodeKey(token)
			require.NoError(t, err)
			assert.Equal(t, tc.key, got)
		})
	}

	assert.Empty(t, EncodeKey(""), "no position is no token")

	got, err := DecodeKey("")
	require.NoError(t, err)
	assert.Empty(t, got, "no token starts at the first key")
}

func TestDecodeKeyBadToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{name: "not base64", token: "!!!"},
		{name: "padded standard base64", token: base64.StdEncoding.EncodeToString([]byte("k:ab"))},
		{name: "an offset token", token: EncodeToken(10)},
		{name: "no prefix", token: base64.RawURLEncoding.EncodeToString([]byte("bucket-a"))},
		{name: "prefix only", token: base64.RawURLEncoding.EncodeToString([]byte("k:"))},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeKey(tc.token)
			require.Error(t, err)
			assert.True(t, cerrors.IsInvalidArgument(err), "a bad token is InvalidArgument, got %v", err)
			assert.Empty(t, got)
		})
	}
}
