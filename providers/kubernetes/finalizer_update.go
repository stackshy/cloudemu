package kubernetes

import (
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// newFinalizersError answers 422, as the apiserver does, to an update or
// patch that adds a finalizer to an object already being deleted.
func newFinalizersError(group, kind string, cur, next metav1.Object) error {
	if cur.GetDeletionTimestamp() == nil {
		return nil
	}

	var added []string

	for _, f := range next.GetFinalizers() {
		if !slices.Contains(cur.GetFinalizers(), f) {
			added = append(added, f)
		}
	}

	if len(added) == 0 {
		return nil
	}

	slices.Sort(added)

	errs := field.ErrorList{field.Forbidden(field.NewPath("metadata", "finalizers"), fmt.Sprintf(
		"no new finalizers can be added if the object is being deleted, found new finalizers %#v", added))}

	return statusError(&apierrors.NewInvalid(schema.GroupKind{Group: group, Kind: kind}, cur.GetName(), errs).ErrStatus)
}
