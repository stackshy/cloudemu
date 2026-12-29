package kubernetes_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	k8sserver "github.com/stackshy/cloudemu/v2/server/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire"
)

// TestWatchEndsOnShutdown: a client-go watch ends without an error when the
// server begins to shut down, so it does not hold up the stop.
func TestWatchEndsOnShutdown(t *testing.T) {
	shutdown, begin := context.WithCancel(context.Background())
	defer begin()

	api := k8s.NewAPIServer()
	uid, _ := api.RegisterCluster()

	ts := httptest.NewUnstartedServer(k8sserver.New(api))
	ts.Config.BaseContext = func(net.Listener) context.Context { return wire.WithShutdown(context.Background(), shutdown) }
	ts.Start()
	t.Cleanup(ts.Close)

	cs, err := kubernetes.NewForConfigAndClient(&rest.Config{Host: ts.URL + "/k8s/" + uid}, http.DefaultClient)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	w, err := cs.CoreV1().ConfigMaps(metav1.NamespaceDefault).Watch(ctx, metav1.ListOptions{ResourceVersion: "1"})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	begin()

	select {
	case ev, open := <-w.ResultChan():
		if open {
			t.Fatalf("event %v, want the end of the watch", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the watch is still open after the shutdown began")
	}
}
