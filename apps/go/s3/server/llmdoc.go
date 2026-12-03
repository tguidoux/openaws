package main

import (
	_ "embed"
	"net/http"
)

// llmDoc is the LLM-oriented API documentation served at /llm.txt and
// /llms.txt by the API and the web UI. Update llm.txt when the API changes.
//
//go:embed llm.txt
var llmDoc []byte

// isSigned reports whether a request carries SigV4 authentication (header or
// presigned URL): such requests are S3 API calls, never documentation reads.
func isSigned(r *http.Request) bool {
	return r.Header.Get("Authorization") != "" || r.URL.Query().Get("X-Amz-Signature") != ""
}
