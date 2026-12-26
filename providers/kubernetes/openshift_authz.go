package kubernetes

import "encoding/json"

// OpenShift authorization reviews. `oc login` (and `oc policy`, the console)
// POST these non-persisted "review" verbs to ask "can I do X?". They are not
// registry kinds: each is a create-only RPC with a bespoke response shape.
//
// cloudemu is an unauthenticated, allow-all backend, so every review resolves
// permissively: access reviews return allowed=true, rules reviews return a
// full-access rule. This is what lets `oc login` finish (it checks whether the
// user may list projectrequests) instead of erroring on a 404.

// openShiftReviewPlurals are the authorization.openshift.io/v1 review verbs
// answered permissively.
//
//nolint:gochecknoglobals // immutable lookup set.
var openShiftReviewPlurals = map[string]bool{
	"subjectaccessreviews":       true,
	"localsubjectaccessreviews":  true,
	"resourceaccessreviews":      true,
	"localresourceaccessreviews": true,
	"selfsubjectrulesreviews":    true,
	"subjectrulesreviews":        true,
}

// isOpenShiftReview reports a create of a review.
func isOpenShiftReview(req *Request) bool {
	return req.Verb == VerbCreate && req.Group == apiGroupOSAuthorization && openShiftReviewPlurals[req.Resource]
}

// openShiftReview answers an authorization.openshift.io review permissively.
func openShiftReview(req *Request) (*Result, error) {
	ns := reviewNamespace(req)

	const gv = apiGroupOSAuthorization + "/v1"

	switch req.Resource {
	case "subjectaccessreviews", "localsubjectaccessreviews":
		return &Result{Object: map[string]any{
			"kind": "SubjectAccessReviewResponse", "apiVersion": gv,
			"namespace": ns, "allowed": true, "reason": "cloudemu allows all",
		}}, nil
	case "resourceaccessreviews", "localresourceaccessreviews":
		return &Result{Object: map[string]any{
			"kind": "ResourceAccessReviewResponse", "apiVersion": gv,
			"namespace": ns, "users": []any{req.user()}, fieldGroups: []any{groupAuthenticated},
		}}, nil
	default: // selfsubjectrulesreviews, subjectrulesreviews
		return &Result{Object: map[string]any{
			"kind": "SelfSubjectRulesReview", "apiVersion": gv,
			"status": map[string]any{
				"rules": []any{
					map[string]any{"verbs": []any{"*"}, "apiGroups": []any{"*"}, "resources": []any{"*"}},
				},
			},
		}}, nil
	}
}

// apiGroupAuthentication is the group of the self-review `oc whoami` probes;
// answering it avoids oc's noisy fallback path.
const apiGroupAuthentication = "authentication.k8s.io"

// selfSubjectReview answers the authentication.k8s.io SelfSubjectReview
// `oc whoami` posts, echoing the caller's identity.
func selfSubjectReview(req *Request) (*Result, error) {
	return &Result{Object: map[string]any{
		"kind": "SelfSubjectReview", "apiVersion": apiGroupAuthentication + "/v1",
		"status": map[string]any{
			"userInfo": map[string]any{
				"username":  req.user(),
				fieldGroups: oauthGroups(),
			},
		},
	}}, nil
}

// reviewNamespace is the namespace a review targets: the request's own for a
// local review, else the body's namespace field.
func reviewNamespace(req *Request) string {
	if req.Namespace != "" {
		return req.Namespace
	}

	var probe struct {
		Namespace string `json:"namespace"`
	}

	_ = json.Unmarshal(req.Body, &probe)

	return probe.Namespace
}
