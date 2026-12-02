// Package handlers implements the OpenIAM API: the AWS IAM and STS Query
// protocol (form-encoded Action=... requests, XML responses), on top of the
// domain engine (pkgs/v1/iam). Every action is authorized against the
// caller's IAM policies, like AWS IAM itself. Health, metrics, auth and the
// web UI come from the shared openaws server components (pkgs/v1/server).
package handlers

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
)

// XML namespaces of the IAM and STS APIs.
const (
	IAMNamespace = "https://iam.amazonaws.com/doc/2010-05-08/"
	STSNamespace = "https://sts.amazonaws.com/doc/2011-06-15/"
)

// maxRequestBodySize limits request bodies to 1 MiB.
const maxRequestBodySize = 1 << 20

// Handler serves the IAM and STS APIs.
type Handler struct {
	engine  *iam.Engine
	log     logger.LoggerInterface
	actions map[string]action
}

// call is one API request.
type call struct {
	r       *http.Request
	params  url.Values
	caller  *iampolicy.Identity
	service string // "iam" or "sts"
	ctx     iampolicy.Context
}

func (c *call) get(name string) string { return c.params.Get(name) }

func (c *call) int(name string) (int, error) {
	v := c.params.Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, &iam.Error{Code: "ValidationError", Message: fmt.Sprintf("%s must be an integer", name), Status: http.StatusBadRequest}
	}
	return n, nil
}

func (c *call) bool(name string) bool { return strings.EqualFold(c.params.Get(name), "true") }

// list returns a Query protocol list (Name.member.1, Name.member.2, ...).
func (c *call) list(name string) []string {
	var out []string
	for i := 1; ; i++ {
		v, ok := c.params[fmt.Sprintf("%s.member.%d", name, i)]
		if !ok {
			return out
		}
		out = append(out, v[0])
	}
}

// tags returns a Query protocol tag list (Tags.member.N.Key / .Value).
func (c *call) tags(name string) []iam.Tag {
	var out []iam.Tag
	for i := 1; ; i++ {
		k, ok := c.params[fmt.Sprintf("%s.member.%d.Key", name, i)]
		if !ok {
			return out
		}
		out = append(out, iam.Tag{Key: k[0], Value: c.params.Get(fmt.Sprintf("%s.member.%d.Value", name, i))})
	}
}

func (c *call) page() (iam.Page, error) {
	n, err := c.int("MaxItems")
	return iam.Page{Marker: c.get("Marker"), MaxItems: n}, err
}

// action handles one API action. resource returns the ARN the action is
// authorized against (before running it).
type action struct {
	service  string
	resource func(h *Handler, c *call) string
	run      func(h *Handler, c *call) (any, error)
}

// NewHandler creates the API handler.
func NewHandler(engine *iam.Engine, log logger.LoggerInterface) *Handler {
	h := &Handler{engine: engine, log: log, actions: map[string]action{}}
	registerIAM(h)
	registerSTS(h)
	return h
}

// Actions returns the sorted names of the supported actions.
func (h *Handler) Actions() []string {
	out := make([]string, 0, len(h.actions))
	for name := range h.actions {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (h *Handler) register(service, name string, resource func(h *Handler, c *call) string, run func(h *Handler, c *call) (any, error)) {
	h.actions[name] = action{service: service, resource: resource, run: run}
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	requestID := id.NewUUID()
	params, err := readParams(w, r)
	if err != nil {
		h.writeError(w, "iam", requestID, &iam.Error{Code: "MalformedQueryString", Message: err.Error(), Status: http.StatusBadRequest})
		return
	}
	name := params.Get("Action")
	a, ok := h.actions[name]
	if !ok {
		observeRequest(name, "unknown")
		h.writeError(w, serviceOf(r), requestID, &iam.Error{Code: "InvalidAction", Message: fmt.Sprintf("Could not find operation %s for version 2010-05-08", name), Status: http.StatusBadRequest})
		return
	}
	c := &call{r: r, params: params, caller: iampolicy.IdentityFromContext(r.Context()), service: a.service}
	if c.caller == nil && name == "AssumeRoleWithWebIdentity" {
		// Unsigned: the token and the role trust policy are the only checks.
		c.caller = &iampolicy.Identity{Type: "WebIdentityUser", Account: h.engine.AccountID()}
	} else if c.caller == nil {
		// Authentication disabled: act as the account root user.
		c.caller = &iampolicy.Identity{Type: iampolicy.TypeRoot, ARN: h.engine.RootARN(), Account: h.engine.AccountID(), UserID: h.engine.AccountID()}
	}
	c.ctx = iamauth.RequestContext(r, time.Now())

	if a.resource != nil && !h.unauthenticatedSTS(name) {
		resource := a.resource(h, c)
		if err := h.engine.Authorize(c.caller, a.service+":"+name, resource, c.ctx); err != nil {
			observeRequest(name, "denied")
			h.writeError(w, a.service, requestID, err)
			return
		}
	}
	out, err := a.run(h, c)
	if err != nil {
		observeRequest(name, "error")
		h.writeError(w, a.service, requestID, err)
		return
	}
	observeRequest(name, "success")
	h.writeResult(w, a.service, name, requestID, out)
}

// unauthenticatedSTS reports STS actions that never need an identity-based
// Allow (GetCallerIdentity, GetSessionToken; AssumeRole and
// AssumeRoleWithWebIdentity are authorized by the trust policy in the engine).
func (h *Handler) unauthenticatedSTS(name string) bool {
	switch name {
	case "GetCallerIdentity", "GetSessionToken", "AssumeRole", "AssumeRoleWithWebIdentity":
		return true
	}
	return false
}

// AnonymousActions are the actions served without credentials (the SigV4
// middleware lets them through unsigned).
var AnonymousActions = []string{"AssumeRoleWithWebIdentity"}

func serviceOf(r *http.Request) string {
	if strings.Contains(r.Header.Get("Authorization"), "/sts/aws4_request") {
		return "sts"
	}
	return "iam"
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
// XML responses
// ---------------------------------------------------------------------------

type responseMetadata struct {
	RequestID string `xml:"RequestId"`
}

func (h *Handler) writeResult(w http.ResponseWriter, service, action, requestID string, result any) {
	ns := IAMNamespace
	if service == "sts" {
		ns = STSNamespace
	}
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, xml.Header)
	enc := xml.NewEncoder(w)
	root := xml.StartElement{Name: xml.Name{Local: action + "Response"}, Attr: []xml.Attr{{Name: xml.Name{Local: "xmlns"}, Value: ns}}}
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

type errorResponse struct {
	XMLName   xml.Name `xml:"ErrorResponse"`
	Xmlns     string   `xml:"xmlns,attr"`
	Error     errorDetail
	RequestID string `xml:"RequestId"`
}

type errorDetail struct {
	Type    string `xml:"Type"`
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func (h *Handler) writeError(w http.ResponseWriter, service, requestID string, err error) {
	e := iam.AsError(err)
	if e.Status >= 500 {
		h.log.Errorf("IAM request failed: %v", err)
	}
	ns := IAMNamespace
	if service == "sts" {
		ns = STSNamespace
	}
	typ := "Sender"
	if e.Status >= 500 {
		typ = "Receiver"
	}
	data, _ := xml.Marshal(errorResponse{Xmlns: ns, Error: errorDetail{Type: typ, Code: e.Code, Message: e.Message}, RequestID: requestID})
	w.Header().Set("Content-Type", "text/xml")
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.WriteHeader(e.Status)
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(data)
}

// WriteAuthError writes an authentication failure (used by the SigV4
// middleware) as an IAM Query protocol error.
func WriteAuthError(w http.ResponseWriter, code, message string) {
	status := http.StatusForbidden
	if code == "ServiceUnavailable" {
		status = http.StatusServiceUnavailable
	}
	(&Handler{}).writeErrorNoLog(w, &iam.Error{Code: code, Message: message, Status: status})
}

func (h *Handler) writeErrorNoLog(w http.ResponseWriter, e *iam.Error) {
	data, _ := xml.Marshal(errorResponse{Xmlns: IAMNamespace, Error: errorDetail{Type: "Sender", Code: e.Code, Message: e.Message}, RequestID: id.NewUUID()})
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(e.Status)
	_, _ = io.WriteString(w, xml.Header)
	_, _ = w.Write(data)
}

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
