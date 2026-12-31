package kubernetes_test

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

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

	_, err := cs.CoreV1().ConfigMaps("default").Get(t.Context(), "x", metav1.GetOptions{})
	if err := wantNotFoundStatus(err, "configmaps", "x"); err != nil {
		t.Fatal(err)
	}
}

// TestInvalidDeploymentStatus: a selector that doesn't match the pods answers
// the Status of apimachinery's NewInvalid, and the stored Deployment stays.
func TestInvalidDeploymentStatus(t *testing.T) {
	api := k8s.NewAPIServer()
	uid, _ := api.RegisterCluster()

	ts := httptest.NewServer(kubeserver.New(api))
	t.Cleanup(ts.Close)

	deployments := clientset(t, ts.URL, uid, "").AppsV1().Deployments("default")

	labels := map[string]string{"app": "web"}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "web"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "nginx"}}},
			},
		},
	}

	stored, err := deployments.Create(t.Context(), dep, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}

	other := map[string]string{"app": "api"}
	wrong := stored.DeepCopy()
	wrong.Spec.Template.Labels = other

	_, err = deployments.Update(t.Context(), wrong, metav1.UpdateOptions{})

	var got *kerrors.StatusError
	if !errors.As(err, &got) {
		t.Fatalf("update: %v, want a Status", err)
	}

	want := kerrors.NewInvalid(schema.GroupKind{Group: "apps", Kind: "Deployment"}, "web", field.ErrorList{
		field.Invalid(field.NewPath("spec", "template", "metadata", "labels"), other,
			"`selector` does not match template `labels`"),
	}).Status()

	if st := got.Status(); st.Message != want.Message || st.Code != want.Code || !reflect.DeepEqual(st.Details, want.Details) {
		t.Errorf("got %+v with details %+v, want %+v with details %+v", st, st.Details, want, want.Details)
	}

	now, err := deployments.Get(t.Context(), "web", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if now.ResourceVersion != stored.ResourceVersion || !reflect.DeepEqual(now.Spec.Template.Labels, labels) {
		t.Errorf("the refused update changed the Deployment: %+v", now)
	}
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
