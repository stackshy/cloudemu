package serverkit

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/stackshy/cloudemu/v2/features/intercept"
)

// grpcOptions is the chain of every gRPC call, outermost first like
// wrapListener: latency, then the state scope.
func (a *App) grpcOptions() []grpc.ServerOption {
	unary := []grpc.UnaryServerInterceptor{a.scopeUnary}
	stream := []grpc.StreamServerInterceptor{a.scopeStream}

	if a.cfg.Latency > 0 {
		unary = append([]grpc.UnaryServerInterceptor{a.latencyUnary}, unary...)
		stream = append([]grpc.StreamServerInterceptor{a.latencyStream}, stream...)
	}

	return []grpc.ServerOption{grpc.ChainUnaryInterceptor(unary...), grpc.ChainStreamInterceptor(stream...)}
}

// latencyUnary delays a unary call once by --latency.
func (a *App) latencyUnary(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	ctx, err := intercept.Delay(ctx, a.clock, a.cfg.Latency)
	if err != nil {
		return nil, status.FromContextError(err).Err()
	}

	return handler(ctx, req)
}

// latencyStream delays a streaming call once, when it opens.
func (a *App) latencyStream(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	ctx, err := intercept.Delay(ss.Context(), a.clock, a.cfg.Latency)
	if err != nil {
		return status.FromContextError(err).Err()
	}

	return handler(srv, &delayedStream{ServerStream: ss, ctx: ctx})
}

// delayedStream hands the marked ctx to the handler.
type delayedStream struct {
	grpc.ServerStream

	ctx context.Context
}

func (s *delayedStream) Context() context.Context { return s.ctx }
