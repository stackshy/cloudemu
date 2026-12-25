package kubernetes

import (
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1validation "k8s.io/apimachinery/pkg/apis/meta/v1/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// dryRunQueryValue is the value kubectl / client-go send for a server-side
// dry-run (`?dryRun=All`, from `kubectl apply|create|delete --dry-run=server`).
const dryRunQueryValue = "All"

const queryDryRun = "dryRun"

// isDryRun reports whether the request is a server-side dry-run. A dry-run write
// runs the same name/namespace/conflict validation and defaulting as a real
// write, then echoes the object the server would have stored WITHOUT persisting
// it, bumping any resourceVersion counter, running reconcile, or emitting watch
// events. Controllers do not run during a real apiserver dry-run either, so
// skipping reconcile keeps the echoed object faithful (no synthetic status).
func isDryRun(r *http.Request) bool {
	return r.URL.Query().Get(queryDryRun) == dryRunQueryValue
}

// validWriteDryRun answers 422, as the apiserver does, to a create, update or
// patch whose dryRun is anything but "All", which would otherwise really write.
// Deletes are checked with the rest of their DeleteOptions.
func validWriteDryRun(w http.ResponseWriter, r *http.Request) bool {
	var kind string

	switch r.Method {
	case http.MethodPost:
		kind = "CreateOptions"
	case http.MethodPut:
		kind = "UpdateOptions"
	case http.MethodPatch:
		kind = "PatchOptions"
	default:
		return true
	}

	errs := metav1validation.ValidateDryRun(field.NewPath(queryDryRun), r.URL.Query()[queryDryRun])
	if len(errs) == 0 {
		return true
	}

	writeInvalidOptions(w, kind, errs)

	return false
}

func writeInvalidOptions(w http.ResponseWriter, kind string, errs field.ErrorList) {
	status := apierrors.NewInvalid(schema.GroupKind{Group: metav1.GroupName, Kind: kind}, "", errs).ErrStatus
	status.TypeMeta = metav1.TypeMeta{Kind: kindStatus, APIVersion: apiVersionV1}
	k8sstatus.WriteJSON(w, http.StatusUnprocessableEntity, &status)
}
