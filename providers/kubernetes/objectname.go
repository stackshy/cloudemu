package kubernetes

import "fmt"

// The apiserver's own wording for a body whose identity doesn't match the
// request URL (staging/src/k8s.io/apiserver/pkg/endpoints/handlers/rest.go
// checkName and rest.BeforeCreate).
const msgNamespaceMismatch = "the namespace of the provided object does not match the namespace sent on the request"

// urlMismatch answers 400 when the body sets a name or namespace that
// differs from the URL's. An empty body value takes the URL's, and an empty
// URL value (cluster-scoped kinds, or a create with no name in the URL) skips
// that check.
func urlMismatch(bodyName, bodyNamespace, urlName, urlNamespace string) error {
	if urlName != "" && bodyName != "" && bodyName != urlName {
		return badRequest(fmt.Sprintf("the name of the object (%s) does not match the name on the URL (%s)", bodyName, urlName))
	}

	if urlNamespace != "" && bodyNamespace != "" && bodyNamespace != urlNamespace {
		return badRequest(msgNamespaceMismatch)
	}

	return nil
}

// updateMismatch is the PUT form: as upstream checkName, the body must carry
// exactly the URL's name (an empty name is rejected too), and a set namespace
// must match.
func updateMismatch(bodyName, bodyNamespace, urlName, urlNamespace string) error {
	if bodyName != urlName {
		return badRequest(fmt.Sprintf("the name of the object (%s) does not match the name on the URL (%s)", bodyName, urlName))
	}

	return urlMismatch(bodyName, bodyNamespace, urlName, urlNamespace)
}
