package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

func TestPodExec_EngineSession(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, _ := api.RegisterCluster()

	if _, err := api.Do(ctx, uid, Request{
		Verb: VerbCreate, Version: "v1", Resource: "pods", Namespace: "default",
		Body: []byte(`{"metadata":{"name":"p"},"spec":{"containers":[{"name":"c","image":"nginx"}]}}`),
	}); err != nil {
		t.Fatalf("create pod: %v", err)
	}

	for _, tc := range []struct {
		name string
		req  ExecRequest
		want []string
	}{
		{"exec", ExecRequest{Namespace: "default", Pod: "p", Command: []string{"ls", "-l"}}, []string{"synthetic exec session for pod default/p", "exec ls -l"}},
		{"attach", ExecRequest{Namespace: "default", Pod: "p", Attach: true}, []string{"synthetic attach session for pod default/p"}},
	} {
		var stdout, stderr bytes.Buffer

		err := api.Exec(ctx, uid, tc.req, func() (Streams, error) {
			return Streams{Stdin: strings.NewReader("x"), Resize: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr}, nil
		})
		if err != nil || stderr.Len() != 0 {
			t.Fatalf("%s: %v, stderr %q", tc.name, err, stderr.String())
		}

		for _, want := range tc.want {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%s: stdout %q has no %q", tc.name, stdout.String(), want)
			}
		}
	}
}

// The streams are opened only for a Pod that exists, so a client of a missing
// one gets a 404 instead of an upgraded connection.
func TestPodExec_EngineErrors(t *testing.T) {
	ctx := context.Background()
	api := NewAPIServer()
	uid, state := api.RegisterCluster()

	mustNotOpen := func() (Streams, error) {
		t.Error("opened the streams of a missing pod")

		return Streams{}, nil
	}

	for _, cluster := range []string{uid, "none"} {
		if err := api.Exec(ctx, cluster, ExecRequest{Namespace: "default", Pod: "p"}, mustNotOpen); !cerrors.IsNotFound(err) {
			t.Errorf("cluster %s: %v, want NotFound", cluster, err)
		}
	}

	state.mu.RLock()
	key := ""
	for k := range state.pods {
		key = k
	}
	state.mu.RUnlock()

	ns, pod, _ := strings.Cut(key, "/")
	refused := errors.New("refused")

	if err := api.Exec(ctx, uid, ExecRequest{Namespace: ns, Pod: pod}, func() (Streams, error) {
		return Streams{}, refused
	}); !errors.Is(err, refused) {
		t.Errorf("open error: %v, want it as it is", err)
	}
}
