package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

func (h *Handler) owner() ownerXML {
	o := h.engine.Owner()
	return ownerXML{ID: o.ID, DisplayName: o.DisplayName}
}

func (h *Handler) listBuckets(req *request) error {
	q := req.r.URL.Query()
	buckets, err := h.engine.ListBuckets(ctxOf(req), q.Get("prefix"))
	if err != nil {
		return err
	}
	start := q.Get("continuation-token")
	max := 10000
	if v, err := strconv.Atoi(q.Get("max-buckets")); err == nil && v > 0 && v < max {
		max = v
	}
	out := listAllMyBucketsResult{Xmlns: XMLNamespace, Owner: h.owner(), Prefix: q.Get("prefix")}
	for _, b := range buckets {
		if b.Name <= start {
			continue
		}
		if len(out.Buckets) == max {
			out.ContinuationToken = out.Buckets[len(out.Buckets)-1].Name
			break
		}
		out.Buckets = append(out.Buckets, bucketXML{Name: b.Name, CreationDate: isoTime(b.CreationDate), BucketRegion: b.Region})
	}
	return writeXML(req.w, out)
}

func (h *Handler) createBucket(req *request) error {
	var cfg createBucketConfiguration
	if req.r.ContentLength != 0 {
		body, err := bodyReader(req)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(body, maxXMLBodySize))
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(data)) > 0 {
			if err := xmlUnmarshal(data, &cfg); err != nil {
				return err
			}
		}
	}
	tags, err := tagMap(cfg.Tags)
	if err != nil {
		return err
	}
	if _, err := h.engine.CreateBucketWithTags(ctxOf(req), req.bucket, cfg.LocationConstraint, tags); err != nil {
		return err
	}
	req.w.Header().Set("Location", "/"+req.bucket)
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) headBucket(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	req.w.Header().Set("x-amz-bucket-region", b.Region)
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) deleteBucket(req *request) error {
	if err := h.engine.DeleteBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) getBucketLocation(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	loc := b.Region
	if loc == "us-east-1" {
		loc = ""
	}
	return writeXML(req.w, locationConstraint{Xmlns: XMLNamespace, Value: loc})
}

func (h *Handler) getBucketVersioning(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	return writeXML(req.w, versioningConfiguration{Xmlns: XMLNamespace, Status: b.Versioning})
}

func (h *Handler) putBucketVersioning(req *request) error {
	var cfg versioningConfiguration
	if err := readXML(req, &cfg); err != nil {
		return err
	}
	if cfg.MfaDelete == "Enabled" {
		return &s3.Error{Code: s3.CodeNotImplemented, Status: http.StatusNotImplemented, Message: "MFA delete is not implemented by OpenS3."}
	}
	if err := h.engine.PutBucketVersioning(ctxOf(req), req.bucket, cfg.Status); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func tagsToXML(tags map[string]string) []tagXML {
	out := make([]tagXML, 0, len(tags))
	for k, v := range tags {
		out = append(out, tagXML{Key: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func readTagging(req *request) (map[string]string, error) {
	var t tagging
	if err := readXML(req, &t); err != nil {
		return nil, err
	}
	return tagMap(t.TagSet)
}

// tagMap converts a tag list, rejecting duplicate keys.
func tagMap(list []tagXML) (map[string]string, error) {
	tags := map[string]string{}
	for _, tag := range list {
		if _, dup := tags[tag.Key]; dup {
			return nil, &s3.Error{Code: s3.CodeInvalidTag, Status: http.StatusBadRequest, Message: "Cannot provide multiple Tags with the same key"}
		}
		tags[tag.Key] = tag.Value
	}
	return tags, nil
}

func (h *Handler) getBucketTagging(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	if len(b.Tags) == 0 {
		return &s3.Error{Code: s3.CodeNoSuchTagSet, Status: http.StatusNotFound, Message: "The TagSet does not exist"}
	}
	return writeXML(req.w, tagging{Xmlns: XMLNamespace, TagSet: tagsToXML(b.Tags)})
}

func (h *Handler) putBucketTagging(req *request) error {
	tags, err := readTagging(req)
	if err != nil {
		return err
	}
	if err := h.engine.PutBucketTagging(ctxOf(req), req.bucket, tags); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) deleteBucketTagging(req *request) error {
	if err := h.engine.DeleteBucketTagging(ctxOf(req), req.bucket); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) getBucketPolicy(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	if b.Policy == "" {
		return &s3.Error{Code: s3.CodeNoSuchBucketPolicy, Status: http.StatusNotFound, Message: "The bucket policy does not exist"}
	}
	req.w.Header().Set("Content-Type", "application/json")
	req.w.WriteHeader(http.StatusOK)
	_, err = io.WriteString(req.w, b.Policy)
	return err
}

func (h *Handler) putBucketPolicy(req *request) error {
	body, err := bodyReader(req)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(body, 20*1024+1))
	if err != nil {
		return err
	}
	if len(data) > 20*1024 {
		return &s3.Error{Code: "PolicyTooLarge", Status: http.StatusBadRequest, Message: "Policy exceeds the maximum allowed document size."}
	}
	if !json.Valid(data) {
		return &s3.Error{Code: s3.CodeMalformedPolicy, Status: http.StatusBadRequest, Message: "Policies must be valid JSON and the first byte must be '{'"}
	}
	if err := h.engine.PutBucketPolicy(ctxOf(req), req.bucket, string(data)); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) deleteBucketPolicy(req *request) error {
	if err := h.engine.DeleteBucketPolicy(ctxOf(req), req.bucket); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) getBucketCORS(req *request) error {
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	if len(b.CORS) == 0 {
		return &s3.Error{Code: "NoSuchCORSConfiguration", Status: http.StatusNotFound, Message: "The CORS configuration does not exist"}
	}
	out := corsConfiguration{Xmlns: XMLNamespace}
	for _, r := range b.CORS {
		out.Rules = append(out.Rules, corsRuleXML{ID: r.ID, AllowedHeaders: r.AllowedHeaders, AllowedMethods: r.AllowedMethods,
			AllowedOrigins: r.AllowedOrigins, ExposeHeaders: r.ExposeHeaders, MaxAgeSeconds: r.MaxAgeSeconds})
	}
	return writeXML(req.w, out)
}

func (h *Handler) putBucketCORS(req *request) error {
	var cfg corsConfiguration
	if err := readXML(req, &cfg); err != nil {
		return err
	}
	rules := make([]s3.CORSRule, 0, len(cfg.Rules))
	for _, r := range cfg.Rules {
		rules = append(rules, s3.CORSRule{ID: r.ID, AllowedHeaders: r.AllowedHeaders, AllowedMethods: r.AllowedMethods,
			AllowedOrigins: r.AllowedOrigins, ExposeHeaders: r.ExposeHeaders, MaxAgeSeconds: r.MaxAgeSeconds})
	}
	if err := h.engine.PutBucketCORS(ctxOf(req), req.bucket, rules); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) deleteBucketCORS(req *request) error {
	if err := h.engine.DeleteBucketCORS(ctxOf(req), req.bucket); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

// applyCORS adds the CORS response headers of a matching bucket rule to an
// actual (non-preflight) cross-origin request.
func (h *Handler) applyCORS(req *request) {
	origin := req.r.Header.Get("Origin")
	if origin == "" {
		return
	}
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil || len(b.CORS) == 0 {
		return
	}
	rule := s3.MatchCORS(b.CORS, origin, req.r.Method, nil)
	if rule == nil {
		return
	}
	writeCORSHeaders(req.w, rule, origin)
}

func writeCORSHeaders(w http.ResponseWriter, rule *s3.CORSRule, origin string) {
	allowOrigin := origin
	for _, o := range rule.AllowedOrigins {
		if o == "*" {
			allowOrigin = "*"
		}
	}
	w.Header().Set("Access-Control-Allow-Origin", allowOrigin)
	w.Header().Set("Access-Control-Allow-Methods", strings.Join(rule.AllowedMethods, ", "))
	if len(rule.ExposeHeaders) > 0 {
		w.Header().Set("Access-Control-Expose-Headers", strings.Join(rule.ExposeHeaders, ", "))
	}
	if rule.MaxAgeSeconds > 0 {
		w.Header().Set("Access-Control-Max-Age", strconv.Itoa(rule.MaxAgeSeconds))
	}
	if allowOrigin != "*" {
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Add("Vary", "Origin")
	}
}

// preflightCORS answers an OPTIONS preflight request from the bucket CORS
// rules (unauthenticated, like AWS).
func (h *Handler) preflightCORS(req *request) error {
	origin := req.r.Header.Get("Origin")
	method := req.r.Header.Get("Access-Control-Request-Method")
	if origin == "" || method == "" {
		return &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "Insufficient information. Origin request header needed."}
	}
	b, err := h.engine.GetBucket(ctxOf(req), req.bucket)
	if err != nil {
		return err
	}
	var headers []string
	if v := req.r.Header.Get("Access-Control-Request-Headers"); v != "" {
		headers = strings.Split(v, ",")
	}
	rule := s3.MatchCORS(b.CORS, origin, method, headers)
	if rule == nil {
		return &s3.Error{Code: s3.CodeAccessDenied, Status: http.StatusForbidden, Message: "CORSResponse: This CORS request is not allowed. This is usually because the evalution of Origin, request method / Access-Control-Request-Method or Access-Control-Request-Headers are not whitelisted by the resource's CORS spec."}
	}
	writeCORSHeaders(req.w, rule, origin)
	if v := req.r.Header.Get("Access-Control-Request-Headers"); v != "" {
		req.w.Header().Set("Access-Control-Allow-Headers", v)
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) listObjects(req *request) error {
	q := req.r.URL.Query()
	v2 := q.Get("list-type") == "2"
	maxKeys := 1000
	if v := q.Get("max-keys"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Provided max-keys not an integer or within integer range"}
		}
		maxKeys = n
	}
	encoding := q.Get("encoding-type")
	if encoding != "" && encoding != "url" {
		return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Invalid Encoding Method specified in Request"}
	}
	in := &s3.ListObjectsInput{Bucket: req.bucket, Prefix: q.Get("prefix"), Delimiter: q.Get("delimiter"), MaxKeys: maxKeys}
	if maxKeys == 0 {
		in.MaxKeys = -1
	}
	token := q.Get("continuation-token")
	if v2 {
		in.StartAfter = q.Get("start-after")
		if token != "" {
			k, err := decodeToken(token)
			if err != nil {
				return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "The continuation token provided is incorrect"}
			}
			in.StartAfter = k
		}
	} else {
		in.StartAfter = q.Get("marker")
	}
	out, err := h.engine.ListObjects(ctxOf(req), in)
	if err != nil {
		return err
	}
	enc := func(s string) string {
		if encoding == "url" {
			return urlEncodeKey(s)
		}
		return s
	}
	res := listBucketResult{Xmlns: XMLNamespace, Name: req.bucket, Prefix: enc(in.Prefix), MaxKeys: maxKeys,
		Delimiter: enc(in.Delimiter), EncodingType: encoding, IsTruncated: out.IsTruncated}
	fetchOwner := !v2 || q.Get("fetch-owner") == "true"
	for _, o := range out.Objects {
		x := objectXML{Key: enc(o.Key), LastModified: isoTime(o.LastModified), ETag: o.QuotedETag(), Size: o.Size,
			StorageClass: o.StorageClassOrDefault(), ChecksumAlgorithm: o.Checksum.Algorithm, ChecksumType: o.Checksum.Type}
		if fetchOwner {
			ow := h.owner()
			x.Owner = &ow
		}
		res.Contents = append(res.Contents, x)
	}
	for _, p := range out.CommonPrefixes {
		res.CommonPrefixes = append(res.CommonPrefixes, commonPrefixXML{Prefix: enc(p)})
	}
	if v2 {
		count := len(res.Contents) + len(res.CommonPrefixes)
		res.KeyCount = &count
		res.ContinuationToken = token
		res.StartAfter = enc(q.Get("start-after"))
		if out.IsTruncated {
			res.NextContinuationToken = encodeToken(out.NextMarker)
		}
	} else {
		marker := enc(in.StartAfter)
		res.Marker = &marker
		if out.IsTruncated && in.Delimiter != "" {
			res.NextMarker = enc(out.NextMarker)
		}
	}
	return writeXML(req.w, res)
}

func (h *Handler) listObjectVersions(req *request) error {
	q := req.r.URL.Query()
	maxKeys := 1000
	if v := q.Get("max-keys"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Provided max-keys not an integer or within integer range"}
		}
		maxKeys = n
	}
	encoding := q.Get("encoding-type")
	enc := func(s string) string {
		if encoding == "url" {
			return urlEncodeKey(s)
		}
		return s
	}
	in := &s3.ListVersionsInput{Bucket: req.bucket, Prefix: q.Get("prefix"), Delimiter: q.Get("delimiter"),
		KeyMarker: q.Get("key-marker"), VersionIDMarker: q.Get("version-id-marker"), MaxKeys: maxKeys}
	if maxKeys == 0 {
		in.MaxKeys = -1
	}
	out, err := h.engine.ListObjectVersions(ctxOf(req), in)
	if err != nil {
		return err
	}
	res := listVersionsResult{Xmlns: XMLNamespace, Name: req.bucket, Prefix: enc(in.Prefix), KeyMarker: enc(in.KeyMarker),
		VersionIDMarker: in.VersionIDMarker, MaxKeys: maxKeys, Delimiter: enc(in.Delimiter), EncodingType: encoding,
		IsTruncated: out.IsTruncated, NextKeyMarker: enc(out.NextKeyMarker), NextVersionIDMarker: out.NextVersionIDMarker}
	ow := h.owner()
	for _, v := range out.Versions {
		x := versionXML{Key: enc(v.Key), VersionID: v.VersionID, IsLatest: v.IsLatest, LastModified: isoTime(v.LastModified), Owner: &ow}
		if v.DeleteMarker {
			x.XMLName.Local = "DeleteMarker"
		} else {
			x.XMLName.Local = "Version"
			size := v.Size
			x.Size, x.ETag, x.StorageClass = &size, v.QuotedETag(), v.StorageClassOrDefault()
			x.ChecksumAlgorithm, x.ChecksumType = v.Checksum.Algorithm, v.Checksum.Type
		}
		res.Entries = append(res.Entries, x)
	}
	for _, p := range out.CommonPrefixes {
		res.CommonPrefixes = append(res.CommonPrefixes, commonPrefixXML{Prefix: enc(p)})
	}
	return writeXML(req.w, res)
}

func (h *Handler) deleteObjects(req *request) error {
	var in deleteRequest
	if err := readXML(req, &in); err != nil {
		return err
	}
	ids := make([]s3.ObjectIdentifier, 0, len(in.Objects))
	for _, o := range in.Objects {
		ids = append(ids, s3.ObjectIdentifier{Key: o.Key, VersionID: o.VersionID})
	}
	deleted, failed, err := h.engine.DeleteObjects(ctxOf(req), req.bucket, ids)
	if err != nil {
		return err
	}
	res := deleteResult{Xmlns: XMLNamespace}
	if !in.Quiet {
		for _, d := range deleted {
			x := deletedXML{Key: d.Key, DeleteMarker: d.DeleteMarker, DeleteMarkerVersionID: d.DeleteMarkerVersionID}
			if !d.DeleteMarker || d.DeleteMarkerVersionID != d.VersionID {
				x.VersionID = d.VersionID
			}
			res.Deleted = append(res.Deleted, x)
		}
	}
	for _, f := range failed {
		res.Errors = append(res.Errors, deleteErrorXML{Key: f.Key, VersionID: f.VersionID, Code: f.Code, Message: f.Message})
	}
	return writeXML(req.w, res)
}

func (h *Handler) listMultipartUploads(req *request) error {
	q := req.r.URL.Query()
	max := 1000
	if v, err := strconv.Atoi(q.Get("max-uploads")); err == nil && v >= 0 {
		max = v
	}
	in := &s3.ListUploadsInput{Bucket: req.bucket, Prefix: q.Get("prefix"), Delimiter: q.Get("delimiter"),
		KeyMarker: q.Get("key-marker"), UploadIDMarker: q.Get("upload-id-marker"), MaxUploads: max}
	if max == 0 {
		in.MaxUploads = -1
	}
	out, err := h.engine.ListMultipartUploads(ctxOf(req), in)
	if err != nil {
		return err
	}
	ow := h.owner()
	res := listMultipartUploadsResult{Xmlns: XMLNamespace, Bucket: req.bucket, KeyMarker: in.KeyMarker, UploadIDMarker: in.UploadIDMarker,
		NextKeyMarker: out.NextKeyMarker, NextUploadIDMarker: out.NextUploadIDMarker, Prefix: in.Prefix, Delimiter: in.Delimiter,
		MaxUploads: max, EncodingType: q.Get("encoding-type"), IsTruncated: out.IsTruncated}
	for _, u := range out.Uploads {
		sc := u.Meta.StorageClass
		if sc == "" {
			sc = "STANDARD"
		}
		res.Uploads = append(res.Uploads, uploadXML{Key: u.Key, UploadID: u.UploadID, Initiator: ow, Owner: ow,
			StorageClass: sc, Initiated: isoTime(u.Initiated), ChecksumAlgorithm: u.ChecksumAlgorithm, ChecksumType: u.ChecksumType})
	}
	for _, p := range out.CommonPrefixes {
		res.CommonPrefixes = append(res.CommonPrefixes, commonPrefixXML{Prefix: p})
	}
	return writeXML(req.w, res)
}

func (h *Handler) fullControlACL() accessControlPolicy {
	ow := h.owner()
	return accessControlPolicy{Xmlns: XMLNamespace, Owner: ow, Grants: []grant{{
		Grantee:    grantee{XMLNS: "http://www.w3.org/2001/XMLSchema-instance", Type: "CanonicalUser", ID: ow.ID, DisplayName: ow.DisplayName},
		Permission: "FULL_CONTROL",
	}}}
}

// getBucketACL returns the owner-full-control ACL: OpenS3 uses bucket
// policies (and OpenIAM) for access control, like buckets with
// BucketOwnerEnforced object ownership.
func (h *Handler) getBucketACL(req *request) error {
	if _, err := h.engine.GetBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	return writeXML(req.w, h.fullControlACL())
}

// putACL accepts only the private canned ACL (ACLs are disabled).
func (h *Handler) putACL(req *request) error {
	if _, err := h.engine.GetBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	if acl := req.r.Header.Get("x-amz-acl"); acl != "" && acl != "private" && acl != "bucket-owner-full-control" {
		return &s3.Error{Code: "AccessControlListNotSupported", Status: http.StatusBadRequest, Message: "The bucket does not allow ACLs"}
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) getOwnershipControls(req *request) error {
	if _, err := h.engine.GetBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	type rule struct {
		ObjectOwnership string `xml:"ObjectOwnership"`
	}
	type controls struct {
		XMLName xml_Name `xml:"OwnershipControls"`
		Xmlns   string   `xml:"xmlns,attr"`
		Rule    rule     `xml:"Rule"`
	}
	return writeXML(req.w, controls{Xmlns: XMLNamespace, Rule: rule{ObjectOwnership: "BucketOwnerEnforced"}})
}

func (h *Handler) getBucketEncryption(req *request) error {
	if _, err := h.engine.GetBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	type byDefault struct {
		SSEAlgorithm string `xml:"SSEAlgorithm"`
	}
	type rule struct {
		Apply byDefault `xml:"ApplyServerSideEncryptionByDefault"`
	}
	type cfg struct {
		XMLName xml_Name `xml:"ServerSideEncryptionConfiguration"`
		Xmlns   string   `xml:"xmlns,attr"`
		Rule    rule     `xml:"Rule"`
	}
	return writeXML(req.w, cfg{Xmlns: XMLNamespace, Rule: rule{Apply: byDefault{SSEAlgorithm: "AES256"}}})
}

func (h *Handler) getPublicAccessBlock(req *request) error {
	if _, err := h.engine.GetBucket(ctxOf(req), req.bucket); err != nil {
		return err
	}
	return &s3.Error{Code: "NoSuchPublicAccessBlockConfiguration", Status: http.StatusNotFound, Message: "The public access block configuration was not found"}
}
