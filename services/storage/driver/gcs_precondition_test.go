package driver

import (
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestGCSPreconditionCheckRead(t *testing.T) {
	const gen, metagen = 7, 2

	n := func(v int64) *int64 { return &v }

	for name, tc := range map[string]struct {
		pre         GCSPrecondition
		notModified bool
		fails       bool
	}{
		"none":                    {},
		"generation matches":      {pre: GCSPrecondition{IfGenerationMatch: n(gen)}},
		"other generation":        {pre: GCSPrecondition{IfGenerationMatch: n(1)}, fails: true},
		"other metageneration":    {pre: GCSPrecondition{IfMetagenerationMatch: n(1)}, fails: true},
		"same generation":         {pre: GCSPrecondition{IfGenerationNotMatch: n(gen)}, notModified: true},
		"same metageneration":     {pre: GCSPrecondition{IfMetagenerationNotMatch: n(metagen)}, notModified: true},
		"failed match goes first": {pre: GCSPrecondition{IfGenerationMatch: n(1), IfGenerationNotMatch: n(gen)}, fails: true},
	} {
		notModified, err := tc.pre.CheckRead(gen, metagen)
		if notModified != tc.notModified || (cerrors.ReasonOf(err) == GCSReasonConditionNotMet) != tc.fails {
			t.Errorf("%s: notModified = %v, err = %v", name, notModified, err)
		}
	}
}
