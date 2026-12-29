package ec2tags

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stackshy/cloudemu/v2/errors"
)

func tagMap(n int) map[string]string {
	out := make(map[string]string, n)
	for i := range n {
		out[strconv.Itoa(i)] = "v"
	}

	return out
}

func TestCheck(t *testing.T) {
	assert.NoError(t, Check(tagMap(MaxPerResource)))
	assert.NoError(t, Check(map[string]string{"k": "aws:v"}))
	assert.NoError(t, Check(map[string]string{strings.Repeat("é", maxKeyLen): strings.Repeat("é", maxValueLen)}))

	assert.Equal(t, "TagLimitExceeded", errors.ReasonOf(Check(tagMap(MaxPerResource+1))))
	assert.Equal(t, "InvalidTagKey.Malformed", errors.ReasonOf(Check(map[string]string{"aws:x": "v"})))
	assert.True(t, errors.IsInvalidArgument(Check(map[string]string{strings.Repeat("k", maxKeyLen+1): "v"})))
	assert.True(t, errors.IsInvalidArgument(Check(map[string]string{"k": strings.Repeat("v", maxValueLen+1)})))
}

func TestCheckCount(t *testing.T) {
	full := tagMap(MaxPerResource)

	assert.NoError(t, CheckCount(full, map[string]string{"1": "other"}))
	assert.NoError(t, CheckCount(map[string]string{"aws:x": "v"}, full))
	assert.Equal(t, "TagLimitExceeded", errors.ReasonOf(CheckCount(full, map[string]string{"new": "v"})))
}

func TestRefused(t *testing.T) {
	assert.True(t, Refused(Check(map[string]string{"aws:x": "v"})))
	assert.True(t, Refused(Check(map[string]string{strings.Repeat("k", maxKeyLen+1): "v"})))
	assert.True(t, Refused(Check(map[string]string{"k": strings.Repeat("v", maxValueLen+1)})))
	assert.True(t, Refused(CheckCount(tagMap(MaxPerResource), map[string]string{"new": "v"})))
	assert.False(t, Refused(nil))
	assert.False(t, Refused(errors.New(errors.NotFound, "no such resource")))
}
