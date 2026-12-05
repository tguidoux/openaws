package ui

import "net/http"

// PartialHeader marks the requests the panel header's Refresh control sends
// to re-render the current page in place (static/app.js). The server answers
// with the full page; the browser swaps in its #main .oa-page content.
const PartialHeader = "X-OpenAWS-Partial"

// IsPartialRequest reports whether r comes from the Refresh control. Sign-in
// gates answer such requests with 401 instead of redirecting to the sign-in
// page, so the control shows "Session expired" rather than a login form.
func IsPartialRequest(r *http.Request) bool {
	return r.Header.Get(PartialHeader) == "1"
}
