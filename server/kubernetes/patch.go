package kubernetes

import (
	"io"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// readBody fills the body of a create or update, in JSON, or of a patch, with
// the patch's media type, which picks merge, strategic-merge, JSON patch or apply.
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

	if req.Verb == k8s.VerbPatch {
		req.Body, req.PatchType = body, r.Header.Get("Content-Type")

		return nil
	}

	req.Body, err = jsonBody(body)

	return err
}

func badRequest(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonBadRequest), msg)
}
