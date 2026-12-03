// Package handlers implements the OpenS3 API: the Amazon S3 REST protocol
// (restXml). Requests are routed by method, path (path-style
// /<bucket>/<key> or virtual-hosted <bucket>.<domain>/<key>) and
// sub-resource query parameters (?versioning, ?uploads, ...). Health,
// metrics, SigV4 auth and the web UI come from the shared openaws server
// components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// XMLNamespace is the S3 XML namespace.
const XMLNamespace = "http://s3.amazonaws.com/doc/2006-03-01/"

// maxXMLBodySize bounds XML request bodies (DeleteObjects allows 1000 keys).
const maxXMLBodySize = 2 << 20

// Options configures the handler.
type Options struct {
	// BaseDomains enables virtual-hosted-style addressing: a request to
	// <bucket>.<domain> addresses <bucket> (e.g. "s3.localhost").
	BaseDomains []string
}

// Handler serves the S3 REST API.
type Handler struct {
	engine *s3.Engine
	log    logger.LoggerInterface
	opts   Options
}

// NewHandler creates an API handler on the engine.
func NewHandler(engine *s3.Engine, log logger.LoggerInterface, opts Options) *Handler {
	return &Handler{engine: engine, log: log, opts: opts}
}

// request is a routed S3 request.
type request struct {
	r         *http.Request
	w         http.ResponseWriter
	bucket    string
	key       string
	requestID string
	chunked   *middleware.ChunkedReader
}

// Target returns the bucket and key a request addresses (path-style or
// virtual-hosted-style). It is shared with the OpenIAM mapper.
func Target(r *http.Request, baseDomains []string) (bucket, key string) {
	if IsControlRequest(r) {
		return controlBucket(r), ""
	}
	host := r.Host
	if h, _, ok := strings.Cut(host, ":"); ok {
		host = h
	}
	host = strings.ToLower(host)
	path := strings.TrimPrefix(r.URL.Path, "/")
	for _, d := range baseDomains {
		if b, ok := strings.CutSuffix(host, "."+strings.ToLower(d)); ok && b != "" {
			return b, path
		}
	}
	bucket, key, _ = strings.Cut(path, "/")
	return bucket, key
}

type hideMissingKeysKey struct{}

// WithHiddenMissingKeys marks a request whose caller may not list the
// bucket: like AWS, a missing key is then reported as 403 AccessDenied
// instead of 404 NoSuchKey, so callers cannot probe which keys exist. The
// anonymous authorizer sets it when the bucket policy does not grant
// s3:ListBucket to everyone.
func WithHiddenMissingKeys(ctx context.Context) context.Context {
	return context.WithValue(ctx, hideMissingKeysKey{}, true)
}

func missingKeysHidden(ctx context.Context) bool {
	hidden, _ := ctx.Value(hideMissingKeysKey{}).(bool)
	return hidden
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqID := w.Header().Get("x-amz-request-id")
	if reqID == "" {
		reqID = strings.ToUpper(id.NewHexID()[:16])
	}
	req := &request{r: r, w: w, requestID: reqID}
	req.bucket, req.key = Target(r, h.opts.BaseDomains)
	w.Header().Set("x-amz-request-id", req.requestID)
	w.Header().Set("x-amz-id-2", req.requestID)
	w.Header().Set("Server", "OpenS3")

	if IsControlRequest(r) {
		h.serveControl(req)
		return
	}
	op := h.route(req)
	if op.fn == nil {
		observeRequest(op.name, "unknown")
		h.writeError(req, &s3.Error{Code: op.errCode, Message: op.errMsg, Status: op.errStatus})
		return
	}
	if req.bucket != "" && op.name != "CreateBucket" && op.name != "PreflightCORS" {
		h.applyCORS(req)
	}
	if err := op.fn(req); err != nil {
		observeRequest(op.name, "error")
		h.writeError(req, err)
		return
	}
	observeRequest(op.name, "success")
}

// Operation returns the S3 action name of a request (s3:<Action> for IAM).
func Operation(r *http.Request, baseDomains []string) string {
	if IsControlRequest(r) {
		return (&Handler{}).controlRoute(r).name
	}
	req := &request{r: r}
	req.bucket, req.key = Target(r, baseDomains)
	return (&Handler{}).route(req).name
}

type operation struct {
	name      string
	fn        func(*request) error
	errCode   string
	errMsg    string
	errStatus int
}

func notImplemented(name string) operation {
	return operation{name: name, errCode: s3.CodeNotImplemented, errStatus: http.StatusNotImplemented,
		errMsg: "A header or query you provided requested a function that is not implemented by OpenS3."}
}

func methodNotAllowed(name string) operation {
	return operation{name: name, errCode: s3.CodeMethodNotAllowed, errStatus: http.StatusMethodNotAllowed,
		errMsg: "The specified method is not allowed against this resource."}
}

// route maps a request to its S3 operation.
func (h *Handler) route(req *request) operation {
	q := req.r.URL.Query()
	has := func(k string) bool { _, ok := q[k]; return ok }
	m := req.r.Method

	if m == http.MethodOptions {
		return operation{name: "PreflightCORS", fn: h.preflightCORS}
	}
	if req.bucket == "" {
		if m == http.MethodGet {
			return operation{name: "ListBuckets", fn: h.listBuckets}
		}
		return methodNotAllowed("ListBuckets")
	}

	if req.key == "" {
		switch {
		case has("versioning"):
			return pick(m, map[string]operation{
				http.MethodGet: {name: "GetBucketVersioning", fn: h.getBucketVersioning},
				http.MethodPut: {name: "PutBucketVersioning", fn: h.putBucketVersioning},
			})
		case has("tagging"):
			return pick(m, map[string]operation{
				http.MethodGet:    {name: "GetBucketTagging", fn: h.getBucketTagging},
				http.MethodPut:    {name: "PutBucketTagging", fn: h.putBucketTagging},
				http.MethodDelete: {name: "DeleteBucketTagging", fn: h.deleteBucketTagging},
			})
		case has("policy"):
			return pick(m, map[string]operation{
				http.MethodGet:    {name: "GetBucketPolicy", fn: h.getBucketPolicy},
				http.MethodPut:    {name: "PutBucketPolicy", fn: h.putBucketPolicy},
				http.MethodDelete: {name: "DeleteBucketPolicy", fn: h.deleteBucketPolicy},
			})
		case has("cors"):
			return pick(m, map[string]operation{
				http.MethodGet:    {name: "GetBucketCors", fn: h.getBucketCORS},
				http.MethodPut:    {name: "PutBucketCors", fn: h.putBucketCORS},
				http.MethodDelete: {name: "DeleteBucketCors", fn: h.deleteBucketCORS},
			})
		case has("location"):
			return pick(m, map[string]operation{http.MethodGet: {name: "GetBucketLocation", fn: h.getBucketLocation}})
		case has("uploads"):
			return pick(m, map[string]operation{http.MethodGet: {name: "ListMultipartUploads", fn: h.listMultipartUploads}})
		case has("versions"):
			return pick(m, map[string]operation{http.MethodGet: {name: "ListObjectVersions", fn: h.listObjectVersions}})
		case has("delete"):
			return pick(m, map[string]operation{http.MethodPost: {name: "DeleteObjects", fn: h.deleteObjects}})
		case has("acl"):
			return pick(m, map[string]operation{
				http.MethodGet: {name: "GetBucketAcl", fn: h.getBucketACL},
				http.MethodPut: {name: "PutBucketAcl", fn: h.putACL},
			})
		case has("ownershipControls"):
			return pick(m, map[string]operation{http.MethodGet: {name: "GetBucketOwnershipControls", fn: h.getOwnershipControls}})
		case has("encryption"):
			return pick(m, map[string]operation{http.MethodGet: {name: "GetBucketEncryption", fn: h.getBucketEncryption}})
		case has("publicAccessBlock"):
			return pick(m, map[string]operation{http.MethodGet: {name: "GetPublicAccessBlock", fn: h.getPublicAccessBlock}})
		case has("lifecycle"), has("replication"), has("website"), has("logging"), has("notification"),
			has("accelerate"), has("requestPayment"), has("object-lock"), has("analytics"), has("metrics"),
			has("inventory"), has("intelligent-tiering"), has("metadataTable"):
			return notImplemented("BucketSubresource")
		}
		return pick(m, map[string]operation{
			http.MethodPut:    {name: "CreateBucket", fn: h.createBucket},
			http.MethodHead:   {name: "HeadBucket", fn: h.headBucket},
			http.MethodDelete: {name: "DeleteBucket", fn: h.deleteBucket},
			http.MethodGet:    {name: listName(q.Get("list-type")), fn: h.listObjects},
			http.MethodPost:   {name: "PostObject", fn: nil, errCode: s3.CodeNotImplemented, errStatus: http.StatusNotImplemented, errMsg: "Browser-based POST uploads are not implemented by OpenS3."},
		})
	}

	switch {
	case has("uploadId"):
		if m == http.MethodPut {
			if req.r.Header.Get("x-amz-copy-source") != "" {
				return operation{name: "UploadPartCopy", fn: h.uploadPartCopy}
			}
			return operation{name: "UploadPart", fn: h.uploadPart}
		}
		return pick(m, map[string]operation{
			http.MethodPost:   {name: "CompleteMultipartUpload", fn: h.completeMultipartUpload},
			http.MethodDelete: {name: "AbortMultipartUpload", fn: h.abortMultipartUpload},
			http.MethodGet:    {name: "ListParts", fn: h.listParts},
		})
	case has("uploads"):
		return pick(m, map[string]operation{http.MethodPost: {name: "CreateMultipartUpload", fn: h.createMultipartUpload}})
	case has("tagging"):
		return pick(m, map[string]operation{
			http.MethodGet:    {name: "GetObjectTagging", fn: h.getObjectTagging},
			http.MethodPut:    {name: "PutObjectTagging", fn: h.putObjectTagging},
			http.MethodDelete: {name: "DeleteObjectTagging", fn: h.deleteObjectTagging},
		})
	case has("attributes"):
		return pick(m, map[string]operation{http.MethodGet: {name: "GetObjectAttributes", fn: h.getObjectAttributes}})
	case has("acl"):
		return pick(m, map[string]operation{
			http.MethodGet: {name: "GetObjectAcl", fn: h.getObjectACL},
			http.MethodPut: {name: "PutObjectAcl", fn: h.putACL},
		})
	case has("retention"), has("legal-hold"), has("restore"), has("select"), has("torrent"), has("renameObject"):
		return notImplemented("ObjectSubresource")
	}
	if m == http.MethodPut && req.r.Header.Get("x-amz-copy-source") != "" {
		return operation{name: "CopyObject", fn: h.copyObject}
	}
	return pick(m, map[string]operation{
		http.MethodPut:    {name: "PutObject", fn: h.putObject},
		http.MethodGet:    {name: "GetObject", fn: h.getObject},
		http.MethodHead:   {name: "HeadObject", fn: h.headObject},
		http.MethodDelete: {name: "DeleteObject", fn: h.deleteObject},
	})
}

func listName(listType string) string {
	if listType == "2" {
		return "ListObjectsV2"
	}
	return "ListObjects"
}

func pick(method string, ops map[string]operation) operation {
	if op, ok := ops[method]; ok {
		return op
	}
	for _, op := range ops {
		return methodNotAllowed(op.name)
	}
	return methodNotAllowed("")
}

// errorBody is the S3 XML error document.
type errorBody struct {
	XMLName    xml.Name `xml:"Error"`
	Code       string   `xml:"Code"`
	Message    string   `xml:"Message"`
	Resource   string   `xml:"Resource,omitempty"`
	BucketName string   `xml:"BucketName,omitempty"`
	Key        string   `xml:"Key,omitempty"`
	RequestID  string   `xml:"RequestId"`
	HostID     string   `xml:"HostId"`
}

// WriteError writes an S3 XML error response (also used for auth errors).
func WriteError(w http.ResponseWriter, status int, code, message, requestID string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(errorBody{Code: code, Message: message, RequestID: requestID, HostID: requestID})
}

func (h *Handler) writeError(req *request, err error) {
	se := mapError(err)
	if se.Code == s3.CodeNoSuchKey && missingKeysHidden(req.r.Context()) {
		se = &s3.Error{Code: "AccessDenied", Status: http.StatusForbidden, Message: "Access Denied"}
	}
	if se.Status == http.StatusInternalServerError {
		h.log.Errorf("%s %s: %v", req.r.Method, req.r.URL.Path, err)
	}
	if se.Code == s3.CodeNotModified {
		req.w.WriteHeader(http.StatusNotModified)
		return
	}
	if req.r.Method == http.MethodHead {
		// HEAD responses carry no body.
		req.w.Header().Set("x-amz-error-code", se.Code)
		req.w.WriteHeader(se.Status)
		return
	}
	body := errorBody{Code: se.Code, Message: se.Message, RequestID: req.requestID, HostID: req.requestID}
	switch se.Code {
	case s3.CodeNoSuchBucket, s3.CodeBucketAlreadyOwnedByYou, s3.CodeBucketNotEmpty, s3.CodeInvalidBucketName, s3.CodeNoSuchBucketPolicy, s3.CodeNoSuchTagSet:
		body.BucketName = req.bucket
	case s3.CodeNoSuchKey:
		body.Key = req.key
	}
	body.Resource = req.r.URL.Path
	req.w.Header().Set("Content-Type", "application/xml")
	req.w.WriteHeader(se.Status)
	_, _ = io.WriteString(req.w, xml.Header)
	_ = xml.NewEncoder(req.w).Encode(body)
}

// mapError converts body-read and engine errors to S3 errors.
func mapError(err error) *s3.Error {
	switch {
	case errors.Is(err, middleware.ErrContentSHA256Mismatch):
		return &s3.Error{Code: s3.CodeXAmzContentSHA256Mismatch, Status: http.StatusBadRequest,
			Message: "The provided 'x-amz-content-sha256' header does not match what was computed."}
	case errors.Is(err, middleware.ErrChunkSignature):
		return &s3.Error{Code: "SignatureDoesNotMatch", Status: http.StatusForbidden,
			Message: "The request signature we calculated does not match the signature you provided."}
	case errors.Is(err, middleware.ErrMalformedChunk), errors.Is(err, io.ErrUnexpectedEOF):
		return &s3.Error{Code: "IncompleteBody", Status: http.StatusBadRequest,
			Message: "You did not provide the number of bytes specified by the Content-Length HTTP header."}
	}
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return &s3.Error{Code: s3.CodeEntityTooLarge, Status: http.StatusBadRequest, Message: "Your proposed upload exceeds the maximum allowed size"}
	}
	return s3.AsError(err)
}

// writeXML writes a 200 XML response.
func writeXML(w http.ResponseWriter, v any) error {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, xml.Header)
	return xml.NewEncoder(w).Encode(v)
}

// readXML decodes a bounded XML request body.
func readXML(req *request, v any) error {
	body, err := bodyReader(req)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, maxXMLBodySize+1))
	if err != nil {
		return err
	}
	if len(data) > maxXMLBodySize {
		return &s3.Error{Code: s3.CodeMalformedXML, Status: http.StatusBadRequest, Message: "The XML you provided was too large."}
	}
	if err := xml.Unmarshal(data, v); err != nil {
		return &s3.Error{Code: s3.CodeMalformedXML, Status: http.StatusBadRequest,
			Message: "The XML you provided was not well-formed or did not validate against our published schema"}
	}
	return nil
}

func ctxOf(req *request) context.Context { return req.r.Context() }
