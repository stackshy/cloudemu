package kubernetes

import (
	"io"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// readBody fills the body of a create, update or patch, and the media type
// of a patch, which picks merge, strategic-merge, JSON patch or apply.
func readBody(r *http.Request, req *k8s.Request) error {
	switch req.Verb {
	case k8s.VerbCreate, k8s.VerbUpdate, k8s.VerbPatch:
	default:
		return nil
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return badRequest("k8s api: read body: " + err.Error())
	}

	req.Body = body

	if req.Verb == k8s.VerbPatch {
		req.PatchType = r.Header.Get("Content-Type")
	}

	return nil
}

func badRequest(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonBadRequest), msg)
}
