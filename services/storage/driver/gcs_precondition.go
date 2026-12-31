package driver

import cerrors "github.com/stackshy/cloudemu/v2/errors"

// CheckRead evaluates the preconditions of a read of a resource at generation gen
// and metageneration metagen. A match condition that fails is the error, a
// not-match condition that fails means the caller's copy is still current.
// https://cloud.google.com/storage/docs/request-preconditions
func (p GCSPrecondition) CheckRead(gen, metagen int64) (notModified bool, err error) {
	differs := func(want *int64, have int64) bool { return want != nil && *want != have }
	equals := func(want *int64, have int64) bool { return want != nil && *want == have }

	if differs(p.IfGenerationMatch, gen) || differs(p.IfMetagenerationMatch, metagen) {
		return false, cerrors.NewReason(cerrors.FailedPrecondition, GCSReasonConditionNotMet, GCSReasonConditionNotMet)
	}

	return equals(p.IfGenerationNotMatch, gen) || equals(p.IfMetagenerationNotMatch, metagen), nil
}
