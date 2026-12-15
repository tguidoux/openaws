package ui

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// wireCode matches the code of an AWS-style error ("QueueDeletedRecently",
// "ApplicationDoesNotExistException"): PascalCase, optional Exception or
// Error suffix.
var wireCode = regexp.MustCompile(`^[A-Z][a-zA-Z0-9]*(Exception|Error)?:\s*`)

// MessageOf returns the message to show a user for err: the message of the
// error without its wire code. The engines format their errors as
// "Code: message" for the AWS APIs; in a page flash the code is noise.
func MessageOf(err error) string {
	if err == nil {
		return ""
	}
	var coded interface{ Message() string }
	if errors.As(err, &coded) && coded.Message() != "" {
		return coded.Message()
	}
	return wireCode.ReplaceAllString(err.Error(), "")
}

// MessageOfJoin returns MessageOf(err) prefixed with what failed (the names
// of the rows an action refused), or "" when nothing failed.
func MessageOfJoin(what string, failed []string) string {
	if len(failed) == 0 {
		return ""
	}
	return what + ": " + strings.Join(failed, "; ")
}

// ErrorPage is the data of the shared "errorPage" template: a page that
// could not be shown because a request failed.
//
//	h.render(w, "error.html", page(r, "Not found", "repos"), sharedui.ErrorPage{Message: msg, BackHref: "/", BackText: "Repositories"})
type ErrorPage struct {
	// Message says what went wrong, in words (ui.MessageOf).
	Message string
	// BackHref and BackText link back to the list the resource came from.
	BackHref string
	BackText string
	// NotFound names a missing resource: the heading then says "Not found"
	// instead of "Something went wrong".
	NotFound bool
}

// errorPageTemplate renders an ErrorPage: the heading names the kind of
// failure, the message says what went wrong, and a link goes back to the
// list. The same page in every service.
const errorPageTemplate = `{{define "errorPage"}}<h1>{{if .NotFound}}Not found{{else}}Something went wrong{{end}}</h1>
<div class="alert alert-error" role="alert">{{.Message}}</div>
{{if .BackHref}}<a class="back-link" href="{{.BackHref}}">{{icon "back"}}{{.BackText}}</a>{{end}}{{end}}`

// ErrorTitle is the page title of an error page for the HTTP status: "Not
// found" for 404, "Something went wrong" otherwise (the heading of the
// shared "errorPage" template says the same).
func ErrorTitle(status int) string {
	if status == http.StatusNotFound {
		return "Not found"
	}
	return "Something went wrong"
}
