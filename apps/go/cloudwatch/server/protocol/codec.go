package protocol

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/fxamacker/cbor/v2"
)

// Kind is a wire protocol.
type Kind int

// Wire protocols.
const (
	Query Kind = iota
	JSON
	CBOR
)

func (k Kind) String() string {
	return [...]string{"query", "json", "rpcv2cbor"}[k]
}

// Detect returns the protocol and action of a CloudWatch API request, or
// ok=false when the request is not a CloudWatch API call.
func Detect(r *http.Request) (kind Kind, action string, ok bool) {
	if strings.HasPrefix(r.URL.Path, RPCv2PathStart) {
		return CBOR, strings.TrimPrefix(r.URL.Path, RPCv2PathStart), true
	}
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		a, found := strings.CutPrefix(target, TargetPrefix+".")
		return JSON, a, found
	}
	if r.URL.Path != "/" {
		return 0, "", false
	}
	if a := r.URL.Query().Get("Action"); a != "" {
		return Query, a, true
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		return Query, "", true
	}
	return 0, "", false
}

// Request is a decoded API request body.
type Request struct {
	Kind   Kind
	Action string
	body   []byte
	form   url.Values
}

// ReadRequest reads (at most limit bytes of) the body of a request already
// identified by Detect.
func ReadRequest(r *http.Request, kind Kind, action string, limit int64) (*Request, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, &Error{Code: "RequestEntityTooLarge", Message: fmt.Sprintf("Request size exceeds %d bytes.", limit), Status: http.StatusRequestEntityTooLarge}
	}
	req := &Request{Kind: kind, Action: action, body: body}
	if kind == Query {
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, &Error{Code: "MalformedQueryString", Message: err.Error(), Status: http.StatusBadRequest}
		}
		for k, v := range r.URL.Query() {
			if _, exists := form[k]; !exists {
				form[k] = v
			}
		}
		req.form = form
		req.Action = form.Get("Action")
		if req.Action == "" {
			return nil, &Error{Code: "MissingAction", Message: "Missing Action parameter.", Status: http.StatusBadRequest}
		}
	}
	return req, nil
}

// Decode unmarshals the request input into out.
func (r *Request) Decode(out any) error {
	var err error
	switch r.Kind {
	case Query:
		err = DecodeQuery(r.form, out)
	case JSON:
		if len(bytes.TrimSpace(r.body)) == 0 {
			return nil
		}
		err = json.Unmarshal(r.body, out)
	case CBOR:
		if len(r.body) == 0 {
			return nil
		}
		err = cbor.Unmarshal(r.body, out)
	}
	if err != nil {
		return &Error{Code: "SerializationException", Message: "Failed to parse request: " + err.Error(), Status: http.StatusBadRequest}
	}
	return nil
}

// WriteResponse writes a successful response. out is nil for actions
// without output.
func WriteResponse(w http.ResponseWriter, kind Kind, action, requestID string, out any) {
	w.Header().Set("X-Amzn-RequestId", requestID)
	switch kind {
	case Query:
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(http.StatusOK)
		writeXMLResponse(w, action, requestID, out)
	case JSON:
		w.Header().Set("Content-Type", JSONType)
		w.WriteHeader(http.StatusOK)
		if out == nil {
			out = struct{}{}
		}
		_ = json.NewEncoder(w).Encode(out)
	case CBOR:
		w.Header().Set("Content-Type", CBORType)
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		if out == nil {
			out = map[string]any{}
		}
		b, err := cborEncMode.Marshal(out)
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
	}
}

var cborEncMode = func() cbor.EncMode {
	m, err := cbor.EncOptions{Sort: cbor.SortCanonical}.EncMode()
	if err != nil {
		panic(err)
	}
	return m
}()

func writeXMLResponse(w io.Writer, action, requestID string, out any) {
	_, _ = fmt.Fprintf(w, `<%sResponse xmlns="%s">`, action, XMLNamespace)
	if out != nil {
		var buf bytes.Buffer
		if err := xml.NewEncoder(&buf).EncodeElement(out, xml.StartElement{Name: xml.Name{Local: action + "Result"}}); err == nil {
			_, _ = w.Write(buf.Bytes())
		}
	}
	_, _ = fmt.Fprintf(w, "<ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>", xmlEscape(requestID), action)
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
