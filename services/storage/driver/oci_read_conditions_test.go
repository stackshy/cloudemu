package driver

import (
	"testing"

	"github.com/stretchr/testify/assert"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestOCIReadConditions(t *testing.T) {
	for name, tc := range map[string]struct {
		cond        OCIReadConditions
		notModified bool
		refused     bool
	}{
		"none":                 {},
		"if-match":             {cond: OCIReadConditions{IfMatch: "now"}},
		"if-match any":         {cond: OCIReadConditions{IfMatch: "*"}},
		"if-match stale":       {cond: OCIReadConditions{IfMatch: "old"}, refused: true},
		"if-none-match":        {cond: OCIReadConditions{IfNoneMatch: "old"}},
		"if-none-match any":    {cond: OCIReadConditions{IfNoneMatch: "*"}, notModified: true},
		"if-none-match hit":    {cond: OCIReadConditions{IfNoneMatch: "now"}, notModified: true},
		"if-match goes before": {cond: OCIReadConditions{IfMatch: "old", IfNoneMatch: "now"}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			notModified, err := tc.cond.Check("now")
			assert.Equal(t, tc.notModified, notModified)

			if !tc.refused {
				assert.NoError(t, err)
				return
			}

			assert.Equal(t, OCIReasonETagMismatch, cerrors.ReasonOf(err))
			assert.Equal(t, `the if-match ETag "old" does not match the current ETag`, cerrors.Message(err))
		})
	}
}
