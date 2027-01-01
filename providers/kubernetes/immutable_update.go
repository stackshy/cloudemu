package kubernetes

import (
	"bytes"
	"maps"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// A ConfigMap or Secret with immutable: true keeps its data until it is deleted
// (ValidateConfigMapUpdate and ValidateSecretUpdate in pkg/apis/core/validation).
// Its metadata may still change.

// configMapImmutableError answers 422 to an update or patch that changes an
// immutable ConfigMap.
func configMapImmutableError(cur, next *corev1.ConfigMap) error {
	binaryChanged := !maps.EqualFunc(cur.BinaryData, next.BinaryData, bytes.Equal)

	return immutableError("ConfigMap", cur.Name, cur.Immutable, next.Immutable, !maps.Equal(cur.Data, next.Data), binaryChanged)
}

// secretImmutableError answers 422 to an update or patch that changes an
// immutable Secret. The stringData of next must already be merged.
func secretImmutableError(cur, next *corev1.Secret) error {
	return immutableError("Secret", cur.Name, cur.Immutable, next.Immutable, !maps.EqualFunc(cur.Data, next.Data, bytes.Equal), false)
}

// immutableError reports what an update changes in an object whose immutable
// field is true now: that field itself, data or binaryData.
func immutableError(kind, name string, cur, next *bool, dataChanged, binaryChanged bool) error {
	if cur == nil || !*cur {
		return nil
	}

	var errs field.ErrorList

	for _, f := range []struct {
		name    string
		changed bool
	}{
		{"immutable", next == nil || !*next},
		{"data", dataChanged},
		{"binaryData", binaryChanged},
	} {
		if f.changed {
			errs = append(errs, field.Forbidden(field.NewPath(f.name), "field is immutable when `immutable` is set"))
		}
	}

	if len(errs) == 0 {
		return nil
	}

	return statusError(&apierrors.NewInvalid(schema.GroupKind{Kind: kind}, name, errs).ErrStatus)
}
