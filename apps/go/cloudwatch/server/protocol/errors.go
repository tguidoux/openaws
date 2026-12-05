package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// Error is a CloudWatch API error.
type Error struct {
	// Code is the AWS error code (e.g. "InvalidParameterValue").
	Code    string
	Message string
	Status  int
	// Sender reports a client fault (Query protocol <Type>Sender</Type>).
	Sender bool
	// Type, when set, is the Smithy shape name of the error (JSON/CBOR
	// __type) when one Query code maps to several shapes (ResourceNotFound
	// is DashboardNotFoundError for dashboards).
	Type string
	// ValidationMessages are the DashboardInvalidInputError
	// dashboardValidationMessages member.
	ValidationMessages []DashboardValidationMessage
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Common CloudWatch errors.
func InvalidParameterValue(format string, args ...any) *Error {
	return &Error{Code: "InvalidParameterValue", Message: fmt.Sprintf(format, args...), Status: http.StatusBadRequest, Sender: true}
}

// MissingParameter is returned when a required member is missing.
func MissingParameter(name string) *Error {
	return &Error{Code: "MissingParameter", Message: fmt.Sprintf("The parameter %s is required.", name), Status: http.StatusBadRequest, Sender: true}
}

// InvalidParameterCombination is returned for mutually exclusive members.
func InvalidParameterCombination(format string, args ...any) *Error {
	return &Error{Code: "InvalidParameterCombination", Message: fmt.Sprintf(format, args...), Status: http.StatusBadRequest, Sender: true}
}

// InvalidNextToken is returned for a malformed pagination token.
func InvalidNextToken() *Error {
	return &Error{Code: "InvalidNextToken", Message: "The service couldn't process your request because the NextToken is invalid.", Status: http.StatusBadRequest, Sender: true}
}

// InternalError is a server fault.
func InternalError(msg string) *Error {
	return &Error{Code: "InternalServiceError", Message: msg, Status: http.StatusInternalServerError}
}

// InvalidAction is returned for unknown actions.
func InvalidAction(action string) *Error {
	return &Error{Code: "InvalidAction", Message: fmt.Sprintf("The action %s is not valid for this web service.", action), Status: http.StatusBadRequest, Sender: true}
}

// awsQueryError maps codes to the JSON/CBOR __type values with the awsQueryCompatible header.
var queryCompatibleTypes = map[string]string{
	"InvalidParameterValue":       "InvalidParameterValueException",
	"MissingParameter":            "MissingRequiredParameterException",
	"InvalidParameterCombination": "InvalidParameterCombinationException",
	"InternalServiceError":        "InternalServiceFault",
	"InvalidNextToken":            "InvalidNextToken",
	"InvalidFormat":               "InvalidFormatFault",
	"ResourceNotFound":            "ResourceNotFound",
	"LimitExceeded":               "LimitExceededFault",
	"InvalidParameterInput":       "DashboardInvalidInputError",
}

// DashboardInvalidInput is the PutDashboard error for an invalid body.
func DashboardInvalidInput(msgs []DashboardValidationMessage) *Error {
	return &Error{Code: "InvalidParameterInput", Message: "The field DashboardBody is invalid; see DashboardValidationMessages.",
		Status: http.StatusBadRequest, Sender: true, ValidationMessages: msgs}
}

// DashboardNotFound is the GetDashboard/DeleteDashboards error for a missing dashboard.
func DashboardNotFound(msg string) *Error {
	return &Error{Code: "ResourceNotFound", Type: "DashboardNotFoundError", Message: msg, Status: http.StatusNotFound, Sender: true}
}

// body returns the JSON/CBOR error document.
func (e *Error) body(typ string) map[string]any {
	out := map[string]any{"__type": typ, "message": e.Message}
	if e.ValidationMessages != nil {
		out["dashboardValidationMessages"] = e.ValidationMessages
	}
	return out
}

func (e *Error) xmlDetail() string {
	if len(e.ValidationMessages) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<DashboardValidationMessages>")
	for _, m := range e.ValidationMessages {
		fmt.Fprintf(&b, "<member><DataPath>%s</DataPath><Message>%s</Message></member>", xmlEscape(m.DataPath), xmlEscape(m.Message))
	}
	b.WriteString("</DashboardValidationMessages>")
	return b.String()
}

// WriteError writes an error in the given protocol. The JSON and CBOR
// protocols use the Smithy shape name as __type and carry the Query error
// code in x-amzn-query-error (CloudWatch is awsQueryCompatible), so SDKs
// expose the same codes whatever the protocol.
func WriteError(w http.ResponseWriter, kind Kind, requestID string, e *Error) {
	w.Header().Set("X-Amzn-RequestId", requestID)
	typ := e.Code
	if t, ok := queryCompatibleTypes[e.Code]; ok {
		typ = t
	}
	if e.Type != "" {
		typ = e.Type
	}
	fault := "Receiver"
	if e.Sender {
		fault = "Sender"
	}
	switch kind {
	case Query:
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(e.Status)
		_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="%s"><Error><Type>%s</Type><Code>%s</Code><Message>%s</Message>%s</Error><RequestId>%s</RequestId></ErrorResponse>`,
			XMLNamespace, fault, xmlEscape(e.Code), xmlEscape(e.Message), e.xmlDetail(), xmlEscape(requestID))
	case JSON:
		w.Header().Set("Content-Type", JSONType)
		w.Header().Set("X-Amzn-ErrorType", typ)
		w.Header().Set("X-Amzn-Query-Error", e.Code+";"+fault)
		w.WriteHeader(e.Status)
		_ = json.NewEncoder(w).Encode(e.body(typ))
	case CBOR:
		w.Header().Set("Content-Type", CBORType)
		w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
		w.Header().Set("X-Amzn-Query-Error", e.Code+";"+fault)
		b, _ := cborEncMode.Marshal(e.body("com.amazonaws.cloudwatch#" + typ))
		w.WriteHeader(e.Status)
		_, _ = w.Write(b)
	}
}
