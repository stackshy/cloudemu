package secretsmanager

import (
	"context"
	"strings"
	"testing"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCreateSecretValidatesName(t *testing.T) {
	tests := []struct {
		name    string
		secret  string
		invalid bool
	}{
		{"space", "bad name", true},
		{"colon", "bad:name", true},
		{"asterisk", "bad*name", true},
		{"over 512 characters", strings.Repeat("a", 513), true},
		{"exactly 512 characters", strings.Repeat("a", 512), false},
		{"every allowed punctuation character", "app/prod_db+key=1.v2@team-a", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestMock()

			_, err := m.CreateSecret(context.Background(), driver.SecretConfig{Name: tc.secret}, []byte("v"))
			if !tc.invalid {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.True(t, errors.IsInvalidArgument(err))
		})
	}
}
