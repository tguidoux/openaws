package intake

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	collectorpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/cumulative"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/otlp"
)

// OTLPKey extracts the API key of an OTLP request from header values:
// "Authorization: Bearer <key>", "api-key", "x-api-key" or "dd-api-key".
// A SigV4 Authorization header is not a key.
func OTLPKey(get func(name string) string) string {
	if a := get("authorization"); a != "" && !strings.HasPrefix(a, "AWS4-HMAC-SHA256") {
		if k, ok := strings.CutPrefix(a, "Bearer "); ok {
			return k
		}
		if k, ok := strings.CutPrefix(a, "bearer "); ok {
			return k
		}
		return a
	}
	for _, h := range []string{"api-key", "x-api-key", "dd-api-key"} {
		if k := get(h); k != "" {
			return k
		}
	}
	return ""
}

// OTLPProcessor converts and stores OTLP export requests (shared by OTLP/HTTP and OTLP/gRPC).
type OTLPProcessor struct {
	Sink      *Sink
	Converter otlp.Converter
}

// NewOTLPProcessor creates a processor with its own cumulative-to-delta state.
func NewOTLPProcessor(sink *Sink, namespace string, resourceDims []string) *OTLPProcessor {
	return &OTLPProcessor{Sink: sink, Converter: otlp.Converter{
		Namespace:          namespace,
		ResourceDimensions: resourceDims,
		Cumulative:         cumulative.New(0),
	}}
}

// Export converts and stores a request, returning the OTLP response
// (partial_success is set when points were rejected).
func (p *OTLPProcessor) Export(ctx context.Context, intake, account string, req *collectorpb.ExportMetricsServiceRequest) (*collectorpb.ExportMetricsServiceResponse, error) {
	res := p.Converter.Convert(account, req)
	stored, err := p.Sink.Store(ctx, intake, account, res.Data)
	if err != nil {
		return nil, err
	}
	rejected := res.Rejected + stored.Dropped
	resp := &collectorpb.ExportMetricsServiceResponse{}
	if rejected > 0 {
		msg := strings.Join(res.Errors, "; ")
		if stored.Dropped > 0 {
			msg = strings.TrimPrefix(msg+fmt.Sprintf("; %d points outside the retention window", stored.Dropped), "; ")
		}
		resp.PartialSuccess = &collectorpb.ExportMetricsPartialSuccess{RejectedDataPoints: int64(rejected), ErrorMessage: msg}
	}
	return resp, nil
}

func registerOTLP(mux *http.ServeMux, opts Options) {
	proc := NewOTLPProcessor(opts.Sink, opts.OTLPNamespace, opts.OTLPResourceDims)
	mux.HandleFunc("POST /v1/metrics", func(w http.ResponseWriter, r *http.Request) {
		isJSON := strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json")
		fail := func(code int, msg string) {
			writeOTLPStatus(w, isJSON, code, msg)
		}
		r, account, err := opts.Auth.Request(r, WriteAction, false, OTLPKey(r.Header.Get))
		if err != nil {
			observe(OTLPHTTP, "unauthorized")
			fail(http.StatusUnauthorized, err.Error())
			return
		}
		body, err := readBody(r, opts.MaxBodyBytes, opts.MaxDecompressedBytes)
		if err != nil {
			observe(OTLPHTTP, "invalid")
			if errors.Is(err, errTooLarge) {
				fail(http.StatusRequestEntityTooLarge, err.Error())
				return
			}
			fail(http.StatusBadRequest, err.Error())
			return
		}
		var req *collectorpb.ExportMetricsServiceRequest
		if isJSON {
			req, err = otlp.DecodeJSON(body)
		} else {
			req, err = otlp.DecodeProto(body)
		}
		if err != nil {
			observe(OTLPHTTP, "invalid")
			fail(http.StatusBadRequest, err.Error())
			return
		}
		resp, err := proc.Export(r.Context(), OTLPHTTP, account, req)
		if err != nil {
			observe(OTLPHTTP, "error")
			opts.Sink.Log.Errorf("otlp intake: %v", err)
			fail(http.StatusServiceUnavailable, "storage error")
			return
		}
		observe(OTLPHTTP, "success")
		writeOTLP(w, isJSON, http.StatusOK, resp)
	})
}

func writeOTLP(w http.ResponseWriter, isJSON bool, code int, m proto.Message) {
	var b []byte
	if isJSON {
		w.Header().Set("Content-Type", "application/json")
		b, _ = protojson.Marshal(m)
	} else {
		w.Header().Set("Content-Type", "application/x-protobuf")
		b, _ = proto.Marshal(m)
	}
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

// writeOTLPStatus writes an OTLP/HTTP error (a google.rpc.Status message).
func writeOTLPStatus(w http.ResponseWriter, isJSON bool, code int, msg string) {
	grpcCode := int32(3) // INVALID_ARGUMENT
	switch code {
	case http.StatusUnauthorized:
		grpcCode = 16 // UNAUTHENTICATED
	case http.StatusServiceUnavailable:
		grpcCode = 14 // UNAVAILABLE
	case http.StatusRequestEntityTooLarge:
		grpcCode = 8 // RESOURCE_EXHAUSTED
	}
	writeOTLP(w, isJSON, code, &status.Status{Code: grpcCode, Message: msg})
}
