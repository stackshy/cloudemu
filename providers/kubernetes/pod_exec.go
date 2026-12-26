package kubernetes

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// ExecRequest asks for a session in a Pod: an exec of Command, or an attach
// to the running container.
type ExecRequest struct {
	Namespace string
	Pod       string
	Attach    bool
	Command   []string
}

// Streams are the standard streams of an exec or attach session. Resize
// carries the client's terminal sizes.
type Streams struct {
	Stdin, Resize  io.Reader
	Stdout, Stderr io.Writer
}

// Exec runs a session in a Pod. It calls open for the streams once it knows
// the Pod exists, so that a client of a missing Pod gets a plain error, and
// returns when the session is over; the caller then closes the streams. An
// error of open is returned as it is.
func (a *APIServer) Exec(ctx context.Context, cluster string, req ExecRequest, open func() (Streams, error)) error {
	s, err := a.cluster(cluster)
	if err != nil {
		return err
	}

	return s.exec(ctx, &req, open)
}

func (s *ClusterState) exec(ctx context.Context, req *ExecRequest, open func() (Streams, error)) error {
	s.settleVersion()
	s.settle()

	key := podKey(req.Namespace, req.Pod)

	s.mu.RLock()
	_, ok := s.pods[key]
	s.mu.RUnlock()

	if !ok {
		return notFound("k8s api: pod not found: " + key)
	}

	streams, err := open()
	if err != nil {
		return err
	}

	// The session writes no state and lasts as long as the client keeps it
	// open, so the request's write scope stays parked to the end.
	_ = snapshot.Park(ctx)

	runSyntheticExecSession(ctx, req, &streams)

	return nil
}

// runSyntheticExecSession is an exec or attach session. cloudemu has no
// container runtime, so it is a deterministic fake: a self-describing banner
// (mirroring the pods/log synthetic marker) and, for exec, the echoed command
// on stdout, so the session is visibly emulated rather than passing as a real
// container exec. The bytes written are identical on every run.
func runSyntheticExecSession(ctx context.Context, req *ExecRequest, streams *Streams) {
	// Drain stdin and resize so an interactive client isn't blocked; there is no
	// container to receive them. Both end when the caller closes the streams,
	// before the request does.
	drains := lifecycle.NewGroup()

	context.AfterFunc(ctx, func() { _ = drains.Close() })

	for _, in := range []io.Reader{streams.Stdin, streams.Resize} {
		drains.Start(func(context.Context) { _, _ = io.Copy(io.Discard, in) })
	}

	session := subresourcePodExec
	if req.Attach {
		session = subresourcePodAttach
	}

	_, _ = fmt.Fprintf(streams.Stdout,
		"cloudemu: synthetic %s session for pod %s/%s (no real container runtime; command echoed, no on-disk state)\n",
		session, req.Namespace, req.Pod)

	if !req.Attach && len(req.Command) > 0 {
		_, _ = fmt.Fprintf(streams.Stdout, "cloudemu: exec %s\n", strings.Join(req.Command, " "))
	}
}
