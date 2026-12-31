package grpc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/server/wire/grpcstatus"
)

// Pipeline runs every call of a cloud's gRPC services through the stages of
// that cloud's server, so gRPC and REST share the gates and the audit log. The
// health and reflection services of the transport itself stay open.
type Pipeline struct{ current func() *server.Server }

// NewPipeline returns the interceptors for the server current returns. It is
// asked on every call, so a call after a reset meets the new gates.
func NewPipeline(current func() *server.Server) *Pipeline { return &Pipeline{current: current} }

// Unary runs a unary call through the stages.
func (p *Pipeline) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if isTransportMethod(info.FullMethod) {
		return handler(ctx, req)
	}

	var resp any

	err := p.run(ctx, info.FullMethod, resourceOf(req), func(ctx context.Context) error {
		var err error
		resp, err = handler(ctx, req)

		return err
	})
	if err != nil {
		return nil, err
	}

	return resp, nil
}

// Stream runs a streaming call through the stages when it opens, before its
// first message, so the call names no resource.
func (p *Pipeline) Stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if isTransportMethod(info.FullMethod) {
		return handler(srv, ss)
	}

	return p.run(ss.Context(), info.FullMethod, "", func(ctx context.Context) error {
		return handler(srv, &gatedStream{ServerStream: ss, ctx: ctx})
	})
}

// gatedStream hands the context of the stages to the handler.
type gatedStream struct {
	grpc.ServerStream

	ctx context.Context
}

func (s *gatedStream) Context() context.Context { return s.ctx }

// run takes a call through the stages, then calls handle, and ends the audit
// record with the status of the call.
func (p *Pipeline) run(ctx context.Context, fullMethod, resource string, handle func(context.Context) error) error {
	srv := p.current()
	if srv == nil {
		return status.Error(codes.Unavailable, "the GCP server is not running")
	}

	r, c, finish, err := srv.Pipeline().Run(newRequest(ctx, fullMethod, resource))

	switch {
	case errors.Is(err, server.ErrUnknownRoute):
		err = status.Errorf(codes.Unimplemented, "unknown method %s", fullMethod)
	case err != nil:
		err = grpcstatus.FromError(grpcstatus.Errors(), err)
	default:
		err = handle(r.Context())
	}

	finish(resultOf(err, c.Stage))

	return err
}

// isTransportMethod reports whether a method belongs to a service New
// registers on every server.
func isTransportMethod(fullMethod string) bool {
	return strings.HasPrefix(fullMethod, "/grpc.health.") || strings.HasPrefix(fullMethod, "/grpc.reflection.")
}

// newRequest is the HTTP request gRPC sends for a call: a POST to the full
// method, with the metadata as its headers.
func newRequest(ctx context.Context, fullMethod, resource string) *http.Request {
	service, method, _ := strings.Cut(strings.TrimPrefix(fullMethod, "/"), "/")
	md, _ := metadata.FromIncomingContext(ctx)

	r := &http.Request{
		Method: http.MethodPost, URL: &url.URL{Path: fullMethod}, RequestURI: fullMethod,
		Proto: "HTTP/2.0", ProtoMajor: 2, Header: http.Header{}, Body: http.NoBody,
	}

	for key, values := range md {
		if strings.HasPrefix(key, ":") {
			continue
		}

		for _, v := range values {
			r.Header.Add(key, v)
		}
	}

	if host := md.Get(":authority"); len(host) > 0 {
		r.Host = host[0]
	}

	return r.WithContext(server.WithGRPCCall(ctx, server.GRPCCall{Service: service, Method: method, Resource: resource}))
}

// resourceOf returns the resource a request message acts on: its name, its
// parent, the resource of an IAM call, or the name of the resource an update
// carries. See https://google.aip.dev/122.
func resourceOf(req any) string {
	msg, ok := req.(proto.Message)
	if !ok {
		return ""
	}

	m := msg.ProtoReflect()

	for _, field := range []protoreflect.Name{"name", "parent", "resource"} {
		if v := stringField(m, field); v != "" {
			return v
		}
	}

	fields := m.Descriptor().Fields()
	for i := range fields.Len() {
		f := fields.Get(i)
		if f.Kind() != protoreflect.MessageKind || f.IsList() || f.IsMap() || !m.Has(f) {
			continue
		}

		if v := stringField(m.Get(f).Message(), "name"); v != "" {
			return v
		}
	}

	return ""
}

func stringField(m protoreflect.Message, name protoreflect.Name) string {
	f := m.Descriptor().Fields().ByName(name)
	if f == nil || f.Kind() != protoreflect.StringKind || f.IsList() {
		return ""
	}

	return m.Get(f).String()
}

// resultOf is how a call ended, in the terms of the Google REST APIs: the audit
// log of a gRPC call then reads like the one of its REST twin.
func resultOf(err error, stage server.Stage) server.Result {
	st, _ := status.FromError(err)
	if st.Code() == codes.OK {
		return server.Result{Status: http.StatusOK, Stage: stage}
	}

	e := gcprest.Errors().Codes[grpcstatus.CodeOf(grpcstatus.Errors(), st.Code())]

	return server.Result{Status: e.HTTP, ErrorCode: e.Status, ErrorMessage: st.Message(), Stage: stage}
}
