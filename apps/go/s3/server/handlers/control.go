package handlers

import (
	"encoding/xml"
	"io"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

// S3 Control API (restXml, https://<account>.s3-control.<region>.amazonaws.com).
// OpenS3 implements the resource tagging operations on general purpose
// bucket ARNs, which Terraform's AWS provider (v6+) uses to manage
// aws_s3_bucket tags. They share the bucket tags of Get/Put/DeleteBucketTagging.
const (
	// ControlPathPrefix is the path prefix of every S3 Control operation.
	ControlPathPrefix = "/v20180820/"
	// ControlXMLNamespace is the S3 Control XML namespace.
	ControlXMLNamespace = "http://awss3control.amazonaws.com/doc/2018-08-20/"

	controlTagsPrefix = ControlPathPrefix + "tags/"
)

// IsControlRequest reports whether a request is an S3 Control API request:
// the /v20180820/ path with the x-amz-account-id header. The SDK sends it to
// <account>.<endpoint host>, which must not be read as a virtual-hosted
// bucket, so the host is ignored.
func IsControlRequest(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, ControlPathPrefix) && r.Header.Get("x-amz-account-id") != ""
}

// controlResourceArn returns the {ResourceArn} of a /v20180820/tags/ request.
func controlResourceArn(r *http.Request) (string, bool) {
	return strings.CutPrefix(r.URL.Path, controlTagsPrefix)
}

// controlBucket returns the bucket an S3 Control tagging request addresses
// ("" when the ARN is not a bucket ARN).
func controlBucket(r *http.Request) string {
	arn, ok := controlResourceArn(r)
	if !ok {
		return ""
	}
	bucket, err := s3.ParseBucketArn(arn)
	if err != nil {
		return ""
	}
	return bucket
}

// controlRoute maps an S3 Control request to its operation.
func (h *Handler) controlRoute(r *http.Request) operation {
	if _, ok := controlResourceArn(r); !ok {
		return notImplemented("ControlOperation")
	}
	return pick(r.Method, map[string]operation{
		http.MethodGet:    {name: "ListTagsForResource", fn: h.listTagsForResource},
		http.MethodPost:   {name: "TagResource", fn: h.tagResource},
		http.MethodDelete: {name: "UntagResource", fn: h.untagResource},
	})
}

// serveControl serves an S3 Control request with S3 Control error documents.
func (h *Handler) serveControl(req *request) {
	op := h.controlRoute(req.r)
	if op.fn == nil {
		observeRequest(op.name, "unknown")
		h.writeControlError(req, &s3.Error{Code: op.errCode, Message: op.errMsg, Status: op.errStatus})
		return
	}
	if err := op.fn(req); err != nil {
		observeRequest(op.name, "error")
		h.writeControlError(req, err)
		return
	}
	observeRequest(op.name, "success")
}

// controlBucketOf parses the bucket ARN of a tagging request.
func controlBucketOf(req *request) (string, error) {
	arn, _ := controlResourceArn(req.r)
	return s3.ParseBucketArn(arn)
}

func (h *Handler) listTagsForResource(req *request) error {
	bucket, err := controlBucketOf(req)
	if err != nil {
		return err
	}
	b, err := h.engine.GetBucket(ctxOf(req), bucket)
	if err != nil {
		return err
	}
	return writeXML(req.w, listTagsForResourceResult{Xmlns: ControlXMLNamespace, Tags: tagsToXML(b.Tags)})
}

func (h *Handler) tagResource(req *request) error {
	bucket, err := controlBucketOf(req)
	if err != nil {
		return err
	}
	var in tagResourceRequest
	if err := readXML(req, &in); err != nil {
		return err
	}
	tags, err := tagMap(in.Tags)
	if err != nil {
		return err
	}
	if err := h.engine.TagBucket(ctxOf(req), bucket, tags); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) untagResource(req *request) error {
	bucket, err := controlBucketOf(req)
	if err != nil {
		return err
	}
	if err := h.engine.UntagBucket(ctxOf(req), bucket, req.r.URL.Query()["tagKeys"]); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

// controlErrorBody is the S3 Control XML error document: the code and
// message are wrapped in <Error>, the request IDs are not.
type controlErrorBody struct {
	XMLName   xml.Name `xml:"ErrorResponse"`
	Code      string   `xml:"Error>Code"`
	Message   string   `xml:"Error>Message"`
	RequestID string   `xml:"RequestId"`
	HostID    string   `xml:"HostId"`
}

// WriteControlError writes an S3 Control XML error response (also used for
// auth errors of S3 Control requests).
func WriteControlError(w http.ResponseWriter, status int, code, message, requestID string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(controlErrorBody{Code: code, Message: message, RequestID: requestID, HostID: requestID})
}

func (h *Handler) writeControlError(req *request, err error) {
	se := mapError(err)
	if se.Status == http.StatusInternalServerError {
		h.log.Errorf("%s %s: %v", req.r.Method, req.r.URL.Path, err)
	}
	WriteControlError(req.w, se.Status, se.Code, se.Message, req.requestID)
}
