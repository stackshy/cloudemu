package kubernetes

import (
	"fmt"
	"net/http"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// rejectNewFinalizers answers 422, as the apiserver does, to an update or patch
// that adds a finalizer to an object already being deleted.
func rejectNewFinalizers(w http.ResponseWriter, group, kind string, cur, next metav1.Object) bool {
	if cur.GetDeletionTimestamp() == nil {
		return false
	}

	var added []string

	for _, f := range next.GetFinalizers() {
		if !slices.Contains(cur.GetFinalizers(), f) {
			added = append(added, f)
		}
	}

	if len(added) == 0 {
		return false
	}

	slices.Sort(added)

	errs := field.ErrorList{field.Forbidden(field.NewPath("metadata", "finalizers"), fmt.Sprintf(
		"no new finalizers can be added if the object is being deleted, found new finalizers %#v", added))}
	status := apierrors.NewInvalid(schema.GroupKind{Group: group, Kind: kind}, cur.GetName(), errs).ErrStatus
	status.TypeMeta = metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}
	k8sstatus.WriteJSON(w, http.StatusUnprocessableEntity, &status)

	return true
}
