package kubernetes_test

import (
	"net/http/httptest"
	"testing"

	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/features/inject"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
)

// TestInterceptedErrorIsAStatus: an error an injector puts on one engine call
// reaches client-go as the Status of its code; other calls still work.
func TestInterceptedErrorIsAStatus(t *testing.T) {
	injector := inject.NewInjector()
	injector.Set(inject.Rule{Native: "kubernetes", Operation: "get configmaps"},
		cerrors.New(cerrors.Throttled, "injected throttle"), inject.Always{})

	api := k8s.NewAPIServer(config.WithInterceptors(injector))
	uid, _ := api.RegisterCluster()
	ts := httptest.NewServer(k8sserver.New(api))
	t.Cleanup(ts.Close)

	// No retries: client-go repeats a 429 that carries Retry-After.
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL + k8s.PathPrefix + uid})
	if err != nil {
		t.Fatal(err)
	}

	configMaps := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault)

	if _, err = configMaps.Get(t.Context(), "settings", metav1.GetOptions{}); !kerrors.IsTooManyRequests(err) ||
		err.Error() != "injected throttle" {
		t.Errorf("get: %v, want TooManyRequests with the injected message", err)
	}

	if _, err = configMaps.List(t.Context(), metav1.ListOptions{}); err != nil {
		t.Errorf("list: %v, want no error", err)
	}
}
