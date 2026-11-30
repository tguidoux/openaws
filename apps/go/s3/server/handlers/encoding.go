package handlers

import (
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

type xml_Name = xml.Name //nolint:revive // local alias for inline response types

func xmlUnmarshal(data []byte, v any) error {
	if err := xml.Unmarshal(data, v); err != nil {
		return &s3.Error{Code: s3.CodeMalformedXML, Status: http.StatusBadRequest,
			Message: "The XML you provided was not well-formed or did not validate against our published schema"}
	}
	return nil
}

// encodeToken makes an opaque ListObjectsV2 continuation token.
func encodeToken(key string) string { return base64.RawURLEncoding.EncodeToString([]byte(key)) }

func decodeToken(token string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(token)
	return string(b), err
}

// urlEncodeKey encodes a key for encoding-type=url responses (spaces as %20,
// slashes kept).
func urlEncodeKey(s string) string {
	return strings.ReplaceAll(url.PathEscape(s), "%2F", "/")
}
