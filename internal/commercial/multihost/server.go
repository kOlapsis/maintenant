// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: LicenseRef-Maintenant-Commercial
// See internal/commercial/LICENSE.

// Package multihost implements the gRPC Ingest service that remote agents
// connect to for enrollment and event streaming.
package multihost

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	grpcstatus "google.golang.org/grpc/status"

	"github.com/kolapsis/maintenant/internal/agentpb"
	"github.com/kolapsis/maintenant/internal/ratelimit"
	"github.com/kolapsis/maintenant/internal/store"
)

const (
	maxRecvMsgSize        = 1 << 20
	maxConcurrentStreams  = 32
	connectionTimeout     = 30 * time.Second
	attemptsPerMinute     = 10
	attemptsBurst         = 10
	authenticationTimeout = 30 * time.Second
)

var errTooManyAttempts = grpcstatus.Error(codes.ResourceExhausted, "too many connection attempts from this address")

// EventBroadcaster is the minimal interface required to publish SSE events to connected clients.
type EventBroadcaster interface {
	BroadcastEvent(eventType string, data any)
}

// Deps groups the dependencies required by the agent gRPC server.
type Deps struct {
	AgentStore  *store.AgentStore
	Broadcaster EventBroadcaster
	Sessions    *Sessions
	Limiter     *Limiter
	Dispatcher  *Dispatcher
	Logger      *slog.Logger
	DemoMode    bool
}

// Server wraps the gRPC server lifecycle for the Ingest service.
type Server struct {
	grpc *grpc.Server
	impl *ingestImpl
	deps Deps
}

var (
	serverKeepalive = keepalive.ServerParameters{
		MaxConnectionIdle: 5 * time.Minute,
		Time:              20 * time.Second,
		Timeout:           10 * time.Second,
	}
	serverKeepalivePolicy = keepalive.EnforcementPolicy{
		MinTime:             10 * time.Second,
		PermitWithoutStream: true,
	}
)

// New creates a Server. Call Start to begin accepting connections.
func New(deps Deps) *Server {
	if deps.Sessions != nil && deps.Dispatcher != nil {
		deps.Sessions.rejectedEvents = deps.Dispatcher.RejectedEvents
	}
	return &Server{
		impl: &ingestImpl{deps: deps, perIP: ratelimit.New(attemptsPerMinute/60.0, attemptsBurst, nil)},
		deps: deps,
	}
}

// Start binds to listen and registers the Ingest service, then serves in the
// background. It returns as soon as the bind succeeds or fails, so call it
// synchronously and check the error; the server then runs and stops on its
// own as ctx allows.
// If tlsCfg is nil the server listens in h2c (plaintext) — only safe behind a
// trusted reverse proxy (MAINTENANT_GRPC_TLS_INSECURE=true).
func (s *Server) Start(ctx context.Context, listen string, tlsCfg *tls.Config) error {
	lis, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("agentserver: listen %s: %w", listen, err)
	}

	// Recovery interceptors turn any handler panic into a gRPC Internal error
	// instead of crashing the process. gRPC does not recover panics by default,
	// so without this a single malformed request in any handler is a full DoS.
	opts := []grpc.ServerOption{
		grpc.KeepaliveParams(serverKeepalive),
		grpc.KeepaliveEnforcementPolicy(serverKeepalivePolicy),
		grpc.ChainUnaryInterceptor(recoveryUnaryInterceptor(s.deps.Logger)),
		grpc.ChainStreamInterceptor(recoveryStreamInterceptor(s.deps.Logger)),
		grpc.MaxRecvMsgSize(maxRecvMsgSize),
		grpc.MaxConcurrentStreams(maxConcurrentStreams),
		grpc.ConnectionTimeout(connectionTimeout),
		grpc.WaitForHandlers(true),
	}
	if s.deps.DemoMode {
		opts = append(opts,
			grpc.ChainUnaryInterceptor(demoModeUnaryInterceptor),
			grpc.ChainStreamInterceptor(demoModeStreamInterceptor),
		)
	}
	if tlsCfg != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(tlsCfg)))
	}
	s.grpc = grpc.NewServer(opts...)
	agentpb.RegisterIngestServer(s.grpc, s.impl)

	s.deps.Logger.Info("agent gRPC server starting", "listen", listen)
	go s.impl.perIP.Start(ctx)

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.grpc.Serve(lis)
	}()

	go func() {
		select {
		case <-ctx.Done():
			s.grpc.GracefulStop()
		case err := <-errCh:
			if err != nil {
				s.deps.Logger.Error("agentserver: serve", "err", err)
			}
		}
	}()

	return nil
}

// Stop closes every agent stream and waits, within ctx, for their handlers to return.
func (s *Server) Stop(ctx context.Context) {
	if s.grpc == nil {
		return
	}
	stopped := make(chan struct{})
	go func() {
		s.grpc.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		s.deps.Logger.Warn("agentserver: agent handlers still running at shutdown")
	}
}

var errDemoMode = grpcstatus.Error(codes.PermissionDenied, "demo mode: this server does not accept agents")

func demoModeUnaryInterceptor(context.Context, any, *grpc.UnaryServerInfo, grpc.UnaryHandler) (any, error) {
	return nil, errDemoMode
}

func demoModeStreamInterceptor(any, grpc.ServerStream, *grpc.StreamServerInfo, grpc.StreamHandler) error {
	return errDemoMode
}

// recoveryUnaryInterceptor recovers any panic raised by a unary handler,
// logs it with a stack trace, and returns a generic Internal error.
func recoveryUnaryInterceptor(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("agentserver: recovered from panic",
					"method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = grpcstatus.Error(codes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}

// recoveryStreamInterceptor is the streaming counterpart of
// recoveryUnaryInterceptor: it keeps a panic in a stream handler from taking
// the whole server down.
func recoveryStreamInterceptor(logger *slog.Logger) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
		defer func() {
			if r := recover(); r != nil {
				logger.Error("agentserver: recovered from panic",
					"method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = grpcstatus.Error(codes.Internal, "internal error")
			}
		}()
		return handler(srv, ss)
	}
}

// StartTokenGC purges stale enrollment tokens every hour until ctx is cancelled.
func (s *Server) StartTokenGC(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := s.deps.AgentStore.GcExpiredTokens(ctx); err != nil {
					s.deps.Logger.Error("enrollment token GC failed", "err", err)
				}
			}
		}
	}()
}

// peerIP returns the source address of the call without its port, so every connection from one host shares a quota.
func peerIP(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return p.Addr.String()
	}
	return host
}
