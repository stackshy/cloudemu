package kubernetes

import (
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// dryRunQueryValue is the value kubectl / client-go send for a server-side
// dry-run (`?dryRun=All`, from `kubectl apply|create|delete --dry-run=server`).
const dryRunQueryValue = "All"

const queryDryRun = "dryRun"

// dryRunAll reports whether the request is a server-side dry-run. A dry-run
// write runs the same name/namespace/conflict validation and defaulting as a
// real write, then echoes the object the server would have stored WITHOUT
// persisting it, bumping any resourceVersion counter, running reconcile, or
// emitting watch events. Controllers do not run during a real apiserver
// dry-run either, so skipping reconcile keeps the echoed object faithful (no
// synthetic status).
func dryRunAll(values []string) bool {
	return len(values) > 0 && values[0] == dryRunQueryValue
}

// validateWriteDryRun answers 422, as the apiserver does, to a create,
// update or patch whose dryRun is anything but "All", which would otherwise
// really write. Deletes are checked with the rest of their DeleteOptions.
func validateWriteDryRun(verb string, values []string) error {
	var kind string

	switch verb {
	case VerbCreate:
		kind = "CreateOptions"
	case VerbUpdate:
		kind = "UpdateOptions"
	case VerbPatch:
		kind = "PatchOptions"
	default:
		return nil
	}

	errs := metav1validation.ValidateDryRun(field.NewPath(queryDryRun), values)
	if len(errs) == 0 {
		return nil
	}

	return invalidOptions(kind, errs)
}

func invalidOptions(kind string, errs field.ErrorList) error {
	return statusError(&apierrors.NewInvalid(schema.GroupKind{Group: metav1.GroupName, Kind: kind}, "", errs).ErrStatus)
}
