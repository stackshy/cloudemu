package kubernetes

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
)

// interceptName is the cloud, the service and the native service of every
// engine call on the interceptor chain.
const interceptName = "kubernetes"

// clusterArg names the cluster UID among the arguments of a call.
const clusterArg = "cluster"

// Do runs one request against a cluster. Errors are *cerrors.Error with the
// apiserver's StatusReason as Reason and StatusDetails as Details.
//
//nolint:gocritic // hugeParam: the engine API takes a request by value, so a caller's stays its own.
func (s *APIServer) Do(ctx context.Context, cluster string, req Request) (*Result, error) {
	return intercept.Call1(ctx, s.chain, engineOp(req.operation()), callArgs(cluster, req),
		func(ctx context.Context) (*Result, error) { return s.do(ctx, cluster, &req) })
}

// Watch opens a watch on a collection. A request the kind serves no watch for
// (a single object, a kind that cannot be watched, a missing namespace) gets
// ErrNotWatched: the apiserver answers it as the get or list it also is, so
// the caller sends it to Do. The caller closes the watch. The chain sees the
// opening of the watch, not its events.
//
//nolint:gocritic // hugeParam: the engine API takes a request by value, so a caller's stays its own.
func (s *APIServer) Watch(ctx context.Context, cluster string, req Request) (Watch, error) {
	return intercept.Call1(ctx, s.chain, engineOp(req.operation()), callArgs(cluster, req),
		func(ctx context.Context) (Watch, error) { return s.watch(ctx, cluster, &req) })
}

// Exec runs a session in a Pod. It calls open for the streams once it knows
// the Pod exists, so that a client of a missing Pod gets a plain error, and
// returns when the session is over; the caller then closes the streams. An
// error of open is returned as it is.
func (s *APIServer) Exec(ctx context.Context, cluster string, req ExecRequest, open func() (Streams, error)) error {
	return intercept.CallE(ctx, s.chain, engineOp(req.operation()), callArgs(cluster, req),
		func(ctx context.Context) error { return s.exec(ctx, cluster, &req, open) })
}

// Discovery lists the API groups and resources a cluster serves, and its
// version.
func (s *APIServer) Discovery(ctx context.Context, cluster string) (Discovery, error) {
	return intercept.Call1(ctx, s.chain, engineOp("discovery"), callArgs(cluster, nil),
		func(context.Context) (Discovery, error) { return s.discovery(cluster) })
}

func engineOp(operation string) config.Op {
	return config.Op{Service: interceptName, Native: interceptName, Operation: operation, CanFail: true}
}

// callArgs names the arguments as the methods do. Discovery has no request.
func callArgs(cluster string, req any) func() map[string]any {
	return func() map[string]any {
		args := map[string]any{clusterArg: cluster}
		if req != nil {
			args["req"] = req
		}

		return args
	}
}

// operation is the verb and the resource, as in "get configmaps" and
// "update deployments/scale".
func (r *Request) operation() string {
	if r.Subresource != "" {
		return r.Verb + " " + r.Resource + "/" + r.Subresource
	}

	return r.Verb + " " + r.Resource
}

// operation is the create of the Pod subresource, as the apiserver authorizes
// a session.
func (r *ExecRequest) operation() string {
	if r.Attach {
		return VerbCreate + " pods/" + subresourcePodAttach
	}

	return VerbCreate + " pods/" + subresourcePodExec
}
