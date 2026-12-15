package ui

import (
	"errors"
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
