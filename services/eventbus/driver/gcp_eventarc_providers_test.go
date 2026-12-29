package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestFindEventarcProvider(t *testing.T) {
	all := []EventarcProvider{{ID: "a"}, {ID: "b"}}

	p, err := FindEventarcProvider(all, "b", "providers/b")
	assert.NoError(t, err)
	assert.Equal(t, "b", p.ID)

	_, err = FindEventarcProvider(all, "c", "providers/c")
	assert.True(t, cerrors.IsNotFound(err))
	assert.Equal(t, "Resource 'providers/c' was not found", cerrors.Message(err))
}
