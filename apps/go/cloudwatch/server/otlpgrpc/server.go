// Package otlpgrpc serves the OTLP/gRPC MetricsService (default port 4317).
// Requests are authenticated with the same API keys as OTLP/HTTP (gRPC
// metadata "authorization: Bearer <key>" or "api-key").
package otlpgrpc

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strings"

	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/intake"
	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
)

// Ensure the gzip compressor is registered (OTLP exporters default to it).
var _ = gzip.Name

// Server is the OTLP/gRPC listener.
type Server struct {
	collectorpb.UnimplementedMetricsServiceServer
	addr  string
	grpc  *grpc.Server
	proc  *intake.OTLPProcessor
	auth  *intake.Authenticator
	lis   net.Listener
	ready chan struct{}
}

// New creates the server on host:port. tlsCfg is optional.
func New(host string, port int, proc *intake.OTLPProcessor, auth *intake.Authenticator, maxRecvBytes int, tlsCfg *tls.Config) *Server {
	opts := []grpc.ServerOption{grpc.MaxRecvMsgSize(maxRecvBytes), grpc.UnaryInterceptor(recoverPanics)}
	if tlsCfg != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(tlsCfg)))
	}
	s := &Server{
		addr:  listenAddr(host, port),
		grpc:  grpc.NewServer(opts...),
		proc:  proc,
		auth:  auth,
		ready: make(chan struct{}),
	}
	collectorpb.RegisterMetricsServiceServer(s.grpc, s)
	return s
}

// recoverPanics turns a handler panic into an Internal error instead of
// crashing the process (grpc-go does not recover handler panics).
func recoverPanics(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = status.Errorf(codes.Internal, "internal error: %v", r)
		}
	}()
	return handler(ctx, req)
}

// Export implements MetricsServiceServer.
func (s *Server) Export(ctx context.Context, req *collectorpb.ExportMetricsServiceRequest) (*collectorpb.ExportMetricsServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	key := intake.OTLPKey(func(name string) string {
		if v := md.Get(strings.ToLower(name)); len(v) > 0 {
			return v[0]
		}
		return ""
	})
	account, err := s.auth.Account(key)
	if err != nil {
		cwmetrics.IntakeRequests.WithLabelValues(intake.OTLPGRPC, "unauthorized").Inc()
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	resp, err := s.proc.Export(ctx, intake.OTLPGRPC, account, req)
	if err != nil {
		cwmetrics.IntakeRequests.WithLabelValues(intake.OTLPGRPC, "error").Inc()
		return nil, status.Error(codes.Unavailable, "storage error")
	}
	cwmetrics.IntakeRequests.WithLabelValues(intake.OTLPGRPC, "success").Inc()
	return resp, nil
}

// Start listens and serves until Stop.
func (s *Server) Start() error {
	lis, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.lis = lis
	close(s.ready)
	return s.grpc.Serve(lis)
}

// Addr returns the listening address once started (tests use port 0).
func (s *Server) Addr() string {
	<-s.ready
	return s.lis.Addr().String()
}

// Stop gracefully stops the server (or forcefully when ctx expires).
func (s *Server) Stop(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.grpc.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.grpc.Stop()
	}
	return nil
}

// listenAddr returns host:port, using a dual-stack wildcard (":port") when
// host is 0.0.0.0 or empty, like the HTTP servers.
func listenAddr(host string, port int) string {
	if host == "" || host == "0.0.0.0" || host == "::" {
		return fmt.Sprintf(":%d", port)
	}
	return net.JoinHostPort(host, fmt.Sprint(port))
}
