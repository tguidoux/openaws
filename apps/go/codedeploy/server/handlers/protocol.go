package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/fxamacker/cbor/v2"

	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
)

// Protocol is a request wire protocol. Older AWS SDKs and the CLI use AWS
// JSON 1.1 (X-Amz-Target); current AWS SDKs use Smithy RPCv2 CBOR
// (POST /service/CodeDeploy_20141006/operation/<Action>).
type Protocol int

// Wire protocols.
const (
	ProtocolJSON Protocol = iota
	ProtocolCBOR
)

const (
	// RPCv2PathPrefix starts the path of every RPCv2 CBOR request.
	RPCv2PathPrefix = "/service/CodeDeploy_20141006/operation/"
	// CBORContentType is the RPCv2 CBOR content type.
	CBORContentType = "application/cbor"
	// errorNamespace prefixes RPCv2 error __type values (Smithy shape IDs).
	errorNamespace = "com.amazonaws.codedeploy#"
)

// DetectRequest returns the protocol and action of an API request. The
// action is "" when the request carries no valid action.
func DetectRequest(r *http.Request) (Protocol, string) {
	if action, ok := strings.CutPrefix(r.URL.Path, RPCv2PathPrefix); ok {
		if action == "" || strings.Contains(action, "/") {
			return ProtocolCBOR, ""
		}
		return ProtocolCBOR, action
	}
	return ProtocolJSON, ExtractAction(r.Header.Get(TargetHeader))
}

var cborDecMode = func() cbor.DecMode {
	m, err := cbor.DecOptions{
		DefaultMapType: reflect.TypeOf(map[string]any(nil)),
		// Duplicate keys could name one resource for authorization and
		// another for the action.
		DupMapKey:        cbor.DupMapKeyEnforcedAPF,
		MaxNestedLevels:  16,
		MaxArrayElements: 4096,
		MaxMapPairs:      4096,
	}.DecMode()
	if err != nil {
		panic(err)
	}
	return m
}()

var cborEncMode = func() cbor.EncMode {
	m, err := cbor.EncOptions{Sort: cbor.SortCanonical}.EncMode()
	if err != nil {
		panic(err)
	}
	return m
}()

// ToJSON converts a request body to the JSON the action handlers decode.
// CBOR epoch timestamps become RFC 3339 strings (codedeploy.Time accepts
// both).
func ToJSON(p Protocol, body []byte) ([]byte, error) {
	if p != ProtocolCBOR || len(body) == 0 {
		return body, nil
	}
	var v any
	if err := cborDecMode.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("invalid CBOR request body: %w", err)
	}
	return json.Marshal(v)
}

// protocolWriter remembers the protocol of the request being served so
// errors written before dispatch (authentication) use the right encoding.
type protocolWriter struct {
	http.ResponseWriter
	protocol Protocol
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *protocolWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// WithProtocol detects the request protocol and records it on the response
// writer for WriteError.
func WithProtocol(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := DetectRequest(r)
		next.ServeHTTP(&protocolWriter{ResponseWriter: w, protocol: p}, r)
	})
}

// protocolOf returns the protocol recorded by WithProtocol (JSON by default),
// looking through writers that later middlewares (request logging, ...) wrap
// around it.
func protocolOf(w http.ResponseWriter) Protocol {
	for w != nil {
		if pw, ok := w.(*protocolWriter); ok {
			return pw.protocol
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	return ProtocolJSON
}

// WriteResponse writes a successful action response.
func WriteResponse(w http.ResponseWriter, p Protocol, requestID string, body any) {
	w.Header().Set("X-Amzn-RequestId", requestID)
	if p == ProtocolCBOR {
		if body == nil {
			body = map[string]any{}
		}
		data, err := cborEncMode.Marshal(body)
		if err != nil {
			WriteError(w, http.StatusInternalServerError, codedeploy.CodeInternal, "failed to encode response")
			return
		}
		w.Header().Set("Content-Type", CBORContentType)
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", JSONContentType)
	w.WriteHeader(http.StatusOK)
	if body == nil {
		body = struct{}{}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError writes an AWS error in the protocol recorded on w.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("X-Amzn-ErrorType", code)
	if protocolOf(w) == ProtocolCBOR {
		// A map of strings always encodes.
		data, _ := cborEncMode.Marshal(map[string]string{"__type": errorNamespace + code, "message": message})
		w.Header().Set("Content-Type", CBORContentType)
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		w.WriteHeader(status)
		_, _ = w.Write(data)
		return
	}
	w.Header().Set("Content-Type", JSONContentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorBody{Type: code, Message: message})
}
