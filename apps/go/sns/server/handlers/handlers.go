// Package handlers implements the OpenSNS API on top of the domain engine
// (pkgs/v1/sns): the AWS SNS Query protocol (form-encoded Action=...
// requests, XML responses) used by the AWS CLI and SDKs, the AWS JSON 1.0
// protocol (X-Amz-Target: AmazonSNS.<Action>), and the /opensns/v1
// extension API (device self-registration with app keys, user targeting,
// delivery log). Health, metrics, auth and the web UI come from the shared
// openaws server components (pkgs/v1/server).
package handlers

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

const (
	// Namespace is the XML namespace of the SNS API.
	Namespace = "http://sns.amazonaws.com/doc/2010-03-31/"
	// TargetPrefix is the X-Amz-Target prefix of the JSON protocol.
	TargetPrefix = "AmazonSNS."
	// JSONContentType is the AWS JSON 1.0 content type.
	JSONContentType = "application/x-amz-json-1.0"
	// ExtensionPrefix is the path prefix of the OpenSNS extension API.
	ExtensionPrefix = "/opensns/v1/"
	// DevicePrefix is the path prefix of the device API, authenticated by
	// app keys instead of SigV4.
	DevicePrefix = "/opensns/v1/device/"
)

// PublicActions are the Query actions anyone may call through a GET link
// sent to subscribers (SubscribeURL, UnsubscribeURL): they are authorized by
// the confirmation token or the unsubscribe signature instead of SigV4.
var PublicActions = map[string]bool{"ConfirmSubscription": true, "Unsubscribe": true}

// maxRequestBodySize limits API request bodies (256 KiB messages x 10 + overhead).
const maxRequestBodySize = 4 << 20

// Options configures the handler.
type Options struct {
	// CORSAllowedOrigins are the browser origins allowed to call the device
	// API. Empty allows any origin.
	CORSAllowedOrigins []string
}

// Handler serves the OpenSNS API.
type Handler struct {
	engine *sns.Engine
	log    logger.LoggerInterface
	opts   Options
	ext    *http.ServeMux
}

// NewHandler creates the API handler.
func NewHandler(engine *sns.Engine, log logger.LoggerInterface, opts Options) *Handler {
	h := &Handler{engine: engine, log: log, opts: opts, ext: http.NewServeMux()}
	h.registerExtensions()
	return h
}

// Actions returns the sorted names of the supported SNS actions.
func Actions() []string {
	out := make([]string, 0, len(actions))
	for name := range actions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, ExtensionPrefix) {
		h.ext.ServeHTTP(w, r)
		return
	}
	requestID := id.NewUUID()
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		h.serveJSON(w, r, target, requestID)
		return
	}
	params, err := readParams(w, r)
	if err != nil {
		h.writeXMLError(w, requestID, &sns.Error{Code: "MalformedQueryString", Message: err.Error(), Status: http.StatusBadRequest})
		return
	}
	name := params.Get("Action")
	if r.Method == http.MethodGet && PublicActions[name] && r.Header.Get("Authorization") == "" && params.Get("X-Amz-Signature") == "" {
		h.servePublicLink(w, name, params, requestID)
		return
	}
	a, ok := actions[name]
	if !ok {
		observeRequest(name, "unknown")
		h.writeXMLError(w, requestID, &sns.Error{Code: "InvalidAction", Message: fmt.Sprintf("Could not find operation %s for version 2010-03-31", name), Status: http.StatusBadRequest})
		return
	}
	out, err := a(h, &queryParams{v: params})
	if err != nil {
		observeRequest(name, "error")
		h.writeXMLError(w, requestID, err)
		return
	}
	observeRequest(name, "success")
	h.writeXMLResult(w, name, requestID, out)
}

func (h *Handler) serveJSON(w http.ResponseWriter, r *http.Request, target, requestID string) {
	name, ok := strings.CutPrefix(target, TargetPrefix)
	if !ok {
		h.writeJSONError(w, requestID, &sns.Error{Code: "UnknownOperationException", Message: "Unknown target " + target, Status: http.StatusBadRequest})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
	if err != nil {
		h.writeJSONError(w, requestID, &sns.Error{Code: "InvalidParameter", Message: "failed to read request body", Status: http.StatusBadRequest})
		return
	}
	a, ok := actions[name]
	if !ok {
		observeRequest(name, "unknown")
		h.writeJSONError(w, requestID, &sns.Error{Code: "UnknownOperationException", Message: fmt.Sprintf("The requested operation %q is not implemented by OpenSNS", name), Status: http.StatusBadRequest})
		return
	}
	var doc map[string]any
	if len(body) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(body)))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			h.writeJSONError(w, requestID, &sns.Error{Code: "SerializationException", Message: "invalid JSON body", Status: http.StatusBadRequest})
			return
		}
	}
	out, err := a(h, &jsonParams{doc: doc})
	if err != nil {
		observeRequest(name, "error")
		h.writeJSONError(w, requestID, err)
		return
	}
	observeRequest(name, "success")
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.WriteHeader(http.StatusOK)
	if out == nil {
		_, _ = io.WriteString(w, "{}")
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

// servePublicLink answers the SubscribeURL / UnsubscribeURL GET links.
func (h *Handler) servePublicLink(w http.ResponseWriter, name string, params url.Values, requestID string) {
	switch name {
	case "ConfirmSubscription":
		s, err := h.engine.ConfirmSubscription(params.Get("TopicArn"), params.Get("Token"), false)
		if err != nil {
			observeRequest(name, "error")
			h.writeXMLError(w, requestID, err)
			return
		}
		observeRequest(name, "success")
		h.writeXMLResult(w, name, requestID, &xmlSubscriptionArn{SubscriptionArn: s.ARN})
	case "Unsubscribe":
		if err := h.engine.UnsubscribeWithSignature(params.Get("SubscriptionArn"), params.Get("Signature")); err != nil {
			observeRequest(name, "error")
			h.writeXMLError(w, requestID, err)
			return
		}
		observeRequest(name, "success")
		h.writeXMLResult(w, name, requestID, nil)
	}
}

// IsPublicLink reports whether r is a SubscribeURL / UnsubscribeURL link
// (an unsigned GET of a public action), which skips SigV4.
func IsPublicLink(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
		return false
	}
	q := r.URL.Query()
	return PublicActions[q.Get("Action")] && q.Get("X-Amz-Signature") == ""
}

// readParams merges the query string and the form body.
func readParams(w http.ResponseWriter, r *http.Request) (url.Values, error) {
	params := r.URL.Query()
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
		if err != nil {
			return nil, fmt.Errorf("failed to read request body")
		}
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return nil, fmt.Errorf("invalid form body")
		}
		for k, v := range form {
			params[k] = v
		}
	}
	return params, nil
}

// ---------------------------------------------------------------------------
// Parameters (Query and JSON protocols)
// ---------------------------------------------------------------------------

// params gives the actions uniform access to both protocols.
type params interface {
	str(name string) string
	list(name string) []string
	// attrs returns an attribute map: Query "Attributes.entry.N.key/value",
	// JSON {"Attributes": {...}}.
	attrs(name string) map[string]string
	tags(name string) map[string]string
	messageAttributes(name string) (map[string]sns.MessageAttribute, error)
	batchEntries(name string) []entry
	has(name string) bool
}

// entry is one PublishBatch entry.
type entry interface {
	params
}

type queryParams struct {
	v      url.Values
	prefix string
}

func (q *queryParams) key(name string) string { return q.prefix + name }

func (q *queryParams) str(name string) string { return q.v.Get(q.key(name)) }

func (q *queryParams) has(name string) bool {
	_, ok := q.v[q.key(name)]
	return ok
}

func (q *queryParams) list(name string) []string {
	var out []string
	for i := 1; ; i++ {
		v, ok := q.v[fmt.Sprintf("%s.member.%d", q.key(name), i)]
		if !ok {
			return out
		}
		out = append(out, v[0])
	}
}

func (q *queryParams) attrs(name string) map[string]string {
	out := map[string]string{}
	for i := 1; ; i++ {
		k, ok := q.v[fmt.Sprintf("%s.entry.%d.key", q.key(name), i)]
		if !ok {
			return out
		}
		out[k[0]] = q.v.Get(fmt.Sprintf("%s.entry.%d.value", q.key(name), i))
	}
}

func (q *queryParams) tags(name string) map[string]string {
	out := map[string]string{}
	for i := 1; ; i++ {
		k, ok := q.v[fmt.Sprintf("%s.member.%d.Key", q.key(name), i)]
		if !ok {
			return out
		}
		out[k[0]] = q.v.Get(fmt.Sprintf("%s.member.%d.Value", q.key(name), i))
	}
}

func (q *queryParams) messageAttributes(name string) (map[string]sns.MessageAttribute, error) {
	out := map[string]sns.MessageAttribute{}
	for i := 1; ; i++ {
		base := fmt.Sprintf("%s.entry.%d", q.key(name), i)
		n, ok := q.v[base+".Name"]
		if !ok {
			return out, nil
		}
		a := sns.MessageAttribute{
			DataType:    q.v.Get(base + ".Value.DataType"),
			StringValue: q.v.Get(base + ".Value.StringValue"),
		}
		if b := q.v.Get(base + ".Value.BinaryValue"); b != "" {
			data, err := base64.StdEncoding.DecodeString(b)
			if err != nil {
				return nil, &sns.Error{Code: "InvalidParameterValue", Message: fmt.Sprintf("The message attribute '%s' has an invalid binary value.", n[0]), Status: http.StatusBadRequest}
			}
			a.BinaryValue = data
		}
		out[n[0]] = a
	}
}

func (q *queryParams) batchEntries(name string) []entry {
	var out []entry
	for i := 1; ; i++ {
		prefix := fmt.Sprintf("%s.member.%d.", q.key(name), i)
		found := false
		for k := range q.v {
			if strings.HasPrefix(k, prefix) {
				found = true
				break
			}
		}
		if !found {
			return out
		}
		out = append(out, &queryParams{v: q.v, prefix: prefix})
	}
}

type jsonParams struct {
	doc map[string]any
}

func (j *jsonParams) has(name string) bool {
	_, ok := j.doc[name]
	return ok
}

func (j *jsonParams) str(name string) string {
	switch v := j.doc[name].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func (j *jsonParams) list(name string) []string {
	arr, _ := j.doc[name].([]any)
	var out []string
	for _, v := range arr {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func (j *jsonParams) attrs(name string) map[string]string {
	out := map[string]string{}
	m, _ := j.doc[name].(map[string]any)
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func (j *jsonParams) tags(name string) map[string]string {
	out := map[string]string{}
	arr, _ := j.doc[name].([]any)
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			k, _ := m["Key"].(string)
			v, _ := m["Value"].(string)
			if k != "" {
				out[k] = v
			}
		}
	}
	return out
}

func (j *jsonParams) messageAttributes(name string) (map[string]sns.MessageAttribute, error) {
	out := map[string]sns.MessageAttribute{}
	m, _ := j.doc[name].(map[string]any)
	for k, v := range m {
		av, _ := v.(map[string]any)
		a := sns.MessageAttribute{}
		a.DataType, _ = av["DataType"].(string)
		a.StringValue, _ = av["StringValue"].(string)
		if b, ok := av["BinaryValue"].(string); ok && b != "" {
			data, err := base64.StdEncoding.DecodeString(b)
			if err != nil {
				return nil, &sns.Error{Code: "InvalidParameterValue", Message: fmt.Sprintf("The message attribute '%s' has an invalid binary value.", k), Status: http.StatusBadRequest}
			}
			a.BinaryValue = data
		}
		out[k] = a
	}
	return out, nil
}

func (j *jsonParams) batchEntries(name string) []entry {
	arr, _ := j.doc[name].([]any)
	var out []entry
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			out = append(out, &jsonParams{doc: m})
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Responses
// ---------------------------------------------------------------------------

type responseMetadata struct {
	RequestID string `xml:"RequestId"`
}

func (h *Handler) writeXMLResult(w http.ResponseWriter, action, requestID string, result any) {
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, xml.Header)
	enc := xml.NewEncoder(w)
	root := xml.StartElement{Name: xml.Name{Local: action + "Response"}, Attr: []xml.Attr{{Name: xml.Name{Local: "xmlns"}, Value: Namespace}}}
	_ = enc.EncodeToken(root)
	if result != nil {
		if err := enc.EncodeElement(result, xml.StartElement{Name: xml.Name{Local: action + "Result"}}); err != nil {
			h.log.Errorf("failed to encode %s result: %v", action, err)
		}
	}
	_ = enc.EncodeElement(responseMetadata{RequestID: requestID}, xml.StartElement{Name: xml.Name{Local: "ResponseMetadata"}})
	_ = enc.EncodeToken(root.End())
	_ = enc.Flush()
}

type xmlErrorResponse struct {
	XMLName   xml.Name `xml:"ErrorResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	Error     xmlErrorDetail
	RequestID string `xml:"RequestId"`
}

type xmlErrorDetail struct {
	Type    string `xml:"Type"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func (h *Handler) writeXMLError(w http.ResponseWriter, requestID string, err error) {
	e := sns.AsError(err)
	if e.Status >= 500 && h.log != nil {
		h.log.Errorf("SNS request failed: %v", err)
	}
	WriteXMLError(w, requestID, e.Status, e.Code, e.Message)
}

// WriteXMLError writes an SNS Query protocol error.
func WriteXMLError(w http.ResponseWriter, requestID string, status int, code, message string) {
	if requestID == "" {
		requestID = id.NewUUID()
	}
	typ := "Sender"
	if status >= 500 {
		typ = "Receiver"
	}
	data, _ := xml.Marshal(xmlErrorResponse{Xmlns: Namespace, Error: xmlErrorDetail{Type: typ, Code: code, Message: message}, RequestID: requestID})
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(data)
}

func (h *Handler) writeJSONError(w http.ResponseWriter, requestID string, err error) {
	e := sns.AsError(err)
	if e.Status >= 500 && h.log != nil {
		h.log.Errorf("SNS request failed: %v", err)
	}
	WriteJSONError(w, requestID, e.Status, e.Code, e.Message)
}

// WriteJSONError writes an AWS JSON 1.0 error.
func WriteJSONError(w http.ResponseWriter, requestID string, status int, code, message string) {
	if requestID == "" {
		requestID = id.NewUUID()
	}
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.Header().Set("X-Amzn-ErrorType", code)
	w.Header().Set("X-Amzn-Query-Error", code+";Sender")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.sns#" + code, "message": message})
}
