// Package statsdudp is the DogStatsD / StatsD UDP listener (default port
// 8125). Lines are parsed and aggregated in memory, then flushed to the
// engine every flush interval (like the gostatsd backend of the reference
// metrics API). UDP carries no credentials, so every metric goes to the
// configured account.
package statsdudp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/intake"
	cwmetrics "github.com/tguidoux/openaws/apps/go/cloudwatch/server/metrics"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/statsd"
)

// Server is the StatsD UDP listener.
type Server struct {
	addr          string
	account       string
	flushInterval time.Duration
	sink          *intake.Sink
	agg           *statsd.Aggregator

	conn  net.PacketConn
	ready chan struct{}
	stop  chan struct{}
	wg    sync.WaitGroup
}

// New creates the listener on host:port.
func New(host string, port int, namespace, account string, flushInterval time.Duration, sink *intake.Sink) *Server {
	if flushInterval <= 0 {
		flushInterval = 10 * time.Second
	}
	return &Server{
		addr:          listenAddr(host, port),
		account:       account,
		flushInterval: flushInterval,
		sink:          sink,
		agg:           statsd.NewAggregator(namespace),
		ready:         make(chan struct{}),
		stop:          make(chan struct{}),
	}
}

// Start listens until Stop.
func (s *Server) Start() error {
	conn, err := net.ListenPacket("udp", s.addr)
	if err != nil {
		return err
	}
	s.conn = conn
	close(s.ready)
	s.wg.Add(1)
	go s.flushLoop()
	buf := make([]byte, 65535)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		s.handlePacket(string(buf[:n]))
	}
}

// Addr returns the listening address once started.
func (s *Server) Addr() string {
	<-s.ready
	return s.conn.LocalAddr().String()
}

func (s *Server) handlePacket(packet string) {
	for _, line := range strings.Split(packet, "\n") {
		samples, err := statsd.ParseLine(line)
		if err != nil {
			if !errors.Is(err, statsd.ErrIgnored) {
				cwmetrics.DroppedPoints.WithLabelValues(intake.StatsD, "invalid").Inc()
			}
			continue
		}
		s.agg.Add(samples)
	}
}

func (s *Server) flushLoop() {
	defer s.wg.Done()
	t := time.NewTicker(s.flushInterval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			s.Flush()
		case <-s.stop:
			s.Flush()
			return
		}
	}
}

// Flush stores the aggregated metrics now.
func (s *Server) Flush() {
	data := s.agg.Flush(time.Now())
	if len(data) == 0 {
		return
	}
	if _, err := s.sink.Store(context.Background(), intake.StatsD, s.account, data); err != nil {
		cwmetrics.IntakeRequests.WithLabelValues(intake.StatsD, "error").Inc()
		s.sink.Log.Errorf("statsd flush: storing %d points: %v", len(data), err)
		return
	}
	cwmetrics.IntakeRequests.WithLabelValues(intake.StatsD, "success").Inc()
}

// Stop closes the socket and flushes pending metrics.
func (s *Server) Stop(ctx context.Context) error {
	select {
	case <-s.ready:
	default:
		return nil
	}
	close(s.stop)
	err := s.conn.Close()
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return err
}

// listenAddr returns host:port, using a dual-stack wildcard (":port") when
// host is 0.0.0.0 or empty, like the HTTP servers.
func listenAddr(host string, port int) string {
	if host == "" || host == "0.0.0.0" || host == "::" {
		return fmt.Sprintf(":%d", port)
	}
	return net.JoinHostPort(host, fmt.Sprint(port))
}
