package kubernetes_test

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"

	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	kubeserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

var errStatusShape = errors.New("wrong Status")

// TestStatusDetails: a missing object answers the message and the details of
// apimachinery's NewNotFound, which client-go and kubectl read.
func TestStatusDetails(t *testing.T) {
	api := k8s.NewAPIServer()
	uid, _ := api.RegisterCluster()

	ts := httptest.NewServer(kubeserver.New(api))
	t.Cleanup(ts.Close)

	cs := clientset(t, ts.URL, uid, "")
	gap := &servetest.Gap{Issues: []string{"F1"}, Symptom: `k8s api: configmap not found.*Details.Name empty`}

	servetest.Expect(t, gap, "configmap", func() error {
		_, err := cs.CoreV1().ConfigMaps("default").Get(t.Context(), "x", metav1.GetOptions{})

		return wantNotFoundStatus(err, "configmaps", "x")
	})
}

// wantNotFoundStatus compares err with the NotFound Status a real apiserver
// answers for resource and name.
func wantNotFoundStatus(err error, resource, name string) error {
	var st kerrors.APIStatus
	if !errors.As(err, &st) || st.Status().Reason != metav1.StatusReasonNotFound {
		return fmt.Errorf("%w: %w, want NotFound", errStatusShape, err)
	}

	d := st.Status().Details
	if d == nil || d.Name == "" {
		return fmt.Errorf("%w: message %q, Details.Name empty", errStatusShape, st.Status().Message)
	}

	if want := fmt.Sprintf("%s %q not found", resource, name); st.Status().Message != want || d.Kind != resource || d.Name != name {
		return fmt.Errorf("%w: message %q, details %+v, want %q", errStatusShape, st.Status().Message, *d, want)
	}

	return nil
}
