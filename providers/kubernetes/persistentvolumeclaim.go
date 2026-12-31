package kubernetes

import (
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// preparePVC validates a new PersistentVolumeClaim. It answers 422 for wrong
// access modes or a wrong size, and 400 for a spec that can't be read.
func preparePVC(obj *unstructured.Unstructured) error {
	var pvc corev1.PersistentVolumeClaim

	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &pvc); err != nil {
		return badRequest("PersistentVolumeClaim in version \"v1\" cannot be handled as a PersistentVolumeClaim: " + err.Error())
	}

	errs := validateAccessModes(pvc.Spec.AccessModes)
	errs = append(errs, validateClaimSize(pvc.Spec.Resources.Requests)...)

	return invalidFields(obj.GetKind(), corev1.GroupName, obj.GetName(), errs)
}

// validateAccessModes applies the apiserver's rules (ValidatePersistentVolumeClaimSpec):
// at least one known mode, and ReadWriteOncePod only on its own.
func validateAccessModes(modes []corev1.PersistentVolumeAccessMode) field.ErrorList {
	path := field.NewPath("spec", "accessModes")

	if len(modes) == 0 {
		return field.ErrorList{field.Required(path, "at least 1 access mode is required")}
	}

	// In the order of the apiserver's message.
	known := []corev1.PersistentVolumeAccessMode{
		corev1.ReadOnlyMany, corev1.ReadWriteMany, corev1.ReadWriteOnce, corev1.ReadWriteOncePod,
	}

	var errs field.ErrorList

	alone, shared := false, false

	for _, mode := range modes {
		switch {
		case !slices.Contains(known, mode):
			errs = append(errs, field.NotSupported(path, mode, known))
		case mode == corev1.ReadWriteOncePod:
			alone = true
		default:
			shared = true
		}
	}

	if alone && shared {
		errs = append(errs, field.Forbidden(path, "may not use ReadWriteOncePod with other access modes"))
	}

	return errs
}

// validateClaimSize requires a size above zero.
func validateClaimSize(requests corev1.ResourceList) field.ErrorList {
	path := field.NewPath("spec", "resources").Key(string(corev1.ResourceStorage))

	size, ok := requests[corev1.ResourceStorage]
	if !ok {
		return field.ErrorList{field.Required(path, "")}
	}

	if size.Sign() <= 0 {
		return field.ErrorList{field.Invalid(path, size.String(), "must be greater than zero")}
	}

	return nil
}
