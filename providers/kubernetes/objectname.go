package kubernetes

import (
	"fmt"
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// The apiserver's own wording for a body whose identity doesn't match the
// request URL (staging/src/k8s.io/apiserver/pkg/endpoints/handlers/rest.go
// checkName and rest.BeforeCreate).
const msgNamespaceMismatch = "the namespace of the provided object does not match the namespace sent on the request"

// rejectURLMismatch writes a 400 and returns true when the body sets a name or
// namespace that differs from the URL's. An empty body value takes the URL's,
// and an empty URL value (cluster-scoped kinds, or a create with no name in
// the URL) skips that check.
func rejectURLMismatch(w http.ResponseWriter, bodyName, bodyNamespace, urlName, urlNamespace string) bool {
	if urlName != "" && bodyName != "" && bodyName != urlName {
		k8sstatus.WriteBadRequest(w, fmt.Sprintf("the name of the object (%s) does not match the name on the URL (%s)", bodyName, urlName))

		return true
	}

	if urlNamespace != "" && bodyNamespace != "" && bodyNamespace != urlNamespace {
		k8sstatus.WriteBadRequest(w, msgNamespaceMismatch)

		return true
	}

	return false
}

// rejectUpdateMismatch is the PUT form: as upstream checkName, the body must
// carry exactly the URL's name (an empty name is rejected too), and a set
// namespace must match.
func rejectUpdateMismatch(w http.ResponseWriter, bodyName, bodyNamespace, urlName, urlNamespace string) bool {
	if bodyName != urlName {
		k8sstatus.WriteBadRequest(w, fmt.Sprintf("the name of the object (%s) does not match the name on the URL (%s)", bodyName, urlName))

		return true
	}

	return rejectURLMismatch(w, bodyName, bodyNamespace, urlName, urlNamespace)
}
