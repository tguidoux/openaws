// Package iampolicy implements the AWS IAM policy language: parsing and
// validating policy documents and evaluating requests against identity-based
// policies, resource-based policies, permissions boundaries and session
// policies, with the AWS evaluation logic (an explicit Deny always wins, an
// Allow is required, boundaries and session policies only limit).
//
// It is shared by OpenIAM (pkgs/v1/iam) and every openaws service that
// enforces IAM (pkgs/v1/server/iamauth).
package iampolicy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Supported policy language versions.
const (
	Version2012 = "2012-10-17"
	Version2008 = "2008-10-17"
)

// Effects.
const (
	Allow = "Allow"
	Deny  = "Deny"
)

// MaxDocumentSize bounds a policy document (AWS: 6144 characters for managed
// policies; inline policies share an aggregate quota). OpenIAM uses a single,
// slightly larger limit.
const MaxDocumentSize = 10240

// Document is an IAM policy document.
type Document struct {
	Version   string      `json:"Version,omitempty"`
	ID        string      `json:"Id,omitempty"`
	Statement []Statement `json:"Statement"`
}

// Statement is one policy statement.
type Statement struct {
	Sid          string     `json:"Sid,omitempty"`
	Effect       string     `json:"Effect"`
	Principal    *Principal `json:"Principal,omitempty"`
	NotPrincipal *Principal `json:"NotPrincipal,omitempty"`
	Action       Values     `json:"Action,omitempty"`
	NotAction    Values     `json:"NotAction,omitempty"`
	Resource     Values     `json:"Resource,omitempty"`
	NotResource  Values     `json:"NotResource,omitempty"`
	Condition    Condition  `json:"Condition,omitempty"`
}

// Values is a policy element that is either a string or an array of strings.
type Values []string

// UnmarshalJSON accepts a string or an array of strings.
func (v *Values) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*v = Values{s}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("expected a string or an array of strings")
	}
	*v = list
	return nil
}

// MarshalJSON writes a single value as a string.
func (v Values) MarshalJSON() ([]byte, error) {
	if len(v) == 1 {
		return json.Marshal(v[0])
	}
	return json.Marshal([]string(v))
}

// Principal is the Principal / NotPrincipal element: "*" or a map of
// principal types ("AWS", "Service", "Federated", "CanonicalUser") to values.
type Principal struct {
	// Wildcard is true for "Principal": "*".
	Wildcard bool
	// Values maps a principal type to its identifiers.
	Values map[string]Values
}

// UnmarshalJSON accepts "*" or an object of principal types.
func (p *Principal) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		if s != "*" {
			return fmt.Errorf("principal must be \"*\" or an object")
		}
		p.Wildcard = true
		return nil
	}
	m := map[string]Values{}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("principal must be \"*\" or an object of principal types")
	}
	p.Values = m
	return nil
}

// MarshalJSON writes the principal back in its original shape.
func (p Principal) MarshalJSON() ([]byte, error) {
	if p.Wildcard {
		return json.Marshal("*")
	}
	return json.Marshal(p.Values)
}

// Condition maps a condition operator to its keys and values:
// {"StringEquals": {"aws:username": ["alice"]}}.
type Condition map[string]map[string]Values

// UnmarshalJSON accepts scalar values (strings, numbers, booleans) as well as
// arrays of them, like AWS.
func (c *Condition) UnmarshalJSON(data []byte) error {
	raw := map[string]map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("condition must be an object of operators")
	}
	out := Condition{}
	for op, keys := range raw {
		out[op] = map[string]Values{}
		for key, val := range keys {
			values, err := scalarValues(val)
			if err != nil {
				return fmt.Errorf("condition %s %s: %w", op, key, err)
			}
			out[op][key] = values
		}
	}
	*c = out
	return nil
}

func scalarValues(data json.RawMessage) (Values, error) {
	var parsed interface{}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, err
	}
	toString := func(v interface{}) (string, error) {
		switch t := v.(type) {
		case string:
			return t, nil
		case bool:
			if t {
				return "true", nil
			}
			return "false", nil
		case float64:
			return strings.TrimSpace(string(mustJSON(t))), nil
		default:
			return "", fmt.Errorf("values must be strings, numbers or booleans")
		}
	}
	if list, ok := parsed.([]interface{}); ok {
		out := make(Values, 0, len(list))
		for _, v := range list {
			s, err := toString(v)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, nil
	}
	s, err := toString(parsed)
	if err != nil {
		return nil, err
	}
	return Values{s}, nil
}

func mustJSON(v interface{}) []byte {
	b, _ := json.Marshal(v)
	return b
}

// UnmarshalJSON accepts a single statement object or an array of statements.
func (d *Document) UnmarshalJSON(data []byte) error {
	var raw struct {
		Version   string          `json:"Version"`
		ID        string          `json:"Id"`
		Statement json.RawMessage `json:"Statement"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	d.Version, d.ID = raw.Version, raw.ID
	st := bytes.TrimSpace(raw.Statement)
	switch {
	case len(st) == 0:
		d.Statement = nil
	case st[0] == '{':
		var s Statement
		if err := json.Unmarshal(st, &s); err != nil {
			return err
		}
		d.Statement = []Statement{s}
	default:
		if err := json.Unmarshal(st, &d.Statement); err != nil {
			return err
		}
	}
	return nil
}

// Kind tells Parse which elements a document must or must not contain.
type Kind int

const (
	// IdentityPolicy is attached to a user, group or role (or used as a
	// permissions boundary or session policy): no Principal element.
	IdentityPolicy Kind = iota
	// ResourcePolicy is attached to a resource (SQS queue policy, role trust
	// policy): every statement needs a Principal or NotPrincipal.
	ResourcePolicy
)

// MalformedError reports an invalid policy document. Its message is suitable
// for the AWS MalformedPolicyDocument error.
type MalformedError struct{ Msg string }

func (e *MalformedError) Error() string { return e.Msg }

func malformed(format string, args ...any) error {
	return &MalformedError{Msg: fmt.Sprintf(format, args...)}
}

// Parse parses and validates a policy document.
func Parse(text string, kind Kind) (*Document, error) {
	if strings.TrimSpace(text) == "" {
		return nil, malformed("Syntax errors in policy.")
	}
	if len(text) > MaxDocumentSize {
		return nil, malformed("Cannot exceed quota for PolicySize: %d", MaxDocumentSize)
	}
	var d Document
	dec := json.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(&d); err != nil {
		return nil, malformed("Syntax errors in policy. %v", err)
	}
	if err := d.Validate(kind); err != nil {
		return nil, err
	}
	return &d, nil
}

// MustParse parses a document and panics on error (for built-in policies).
func MustParse(text string, kind Kind) *Document {
	d, err := Parse(text, kind)
	if err != nil {
		panic(err)
	}
	return d
}

// Validate checks the document grammar.
func (d *Document) Validate(kind Kind) error {
	switch d.Version {
	case Version2012, Version2008:
	case "":
		return malformed("Policy document must be version 2012-10-17 or greater.")
	default:
		return malformed("The policy failed legacy parsing (unsupported Version %q)", d.Version)
	}
	if len(d.Statement) == 0 {
		return malformed("Policy statement must contain at least one statement.")
	}
	sids := map[string]bool{}
	for i, s := range d.Statement {
		where := fmt.Sprintf("statement %d", i+1)
		if s.Sid != "" {
			if sids[s.Sid] {
				return malformed("Statement IDs (SID) in a single policy must be unique (%q).", s.Sid)
			}
			sids[s.Sid] = true
		}
		if s.Effect != Allow && s.Effect != Deny {
			return malformed("Invalid effect in %s: %q (must be Allow or Deny).", where, s.Effect)
		}
		if (len(s.Action) == 0) == (len(s.NotAction) == 0) {
			return malformed("Policy statement must contain exactly one of Action or NotAction (%s).", where)
		}
		for _, a := range append(append(Values{}, s.Action...), s.NotAction...) {
			if a != "*" && !strings.Contains(a, ":") {
				return malformed("Actions/Conditions must be prefaced by a vendor, e.g., iam, sdb, ec2, etc. (%q)", a)
			}
		}
		hasPrincipal := s.Principal != nil || s.NotPrincipal != nil
		switch kind {
		case IdentityPolicy:
			if hasPrincipal {
				return malformed("Policy document should not specify a principal.")
			}
			if (len(s.Resource) == 0) == (len(s.NotResource) == 0) {
				return malformed("Policy statement must contain exactly one of Resource or NotResource (%s).", where)
			}
		case ResourcePolicy:
			if !hasPrincipal {
				return malformed("Missing required field Principal (%s).", where)
			}
			if len(s.Resource) > 0 && len(s.NotResource) > 0 {
				return malformed("Policy statement must contain at most one of Resource or NotResource (%s).", where)
			}
		}
		for _, r := range append(append(Values{}, s.Resource...), s.NotResource...) {
			if r != "*" && !strings.HasPrefix(r, "arn:") {
				return malformed("Resource %s must be in ARN format or \"*\".", r)
			}
		}
		for op := range s.Condition {
			if _, _, _, err := parseOperator(op); err != nil {
				return malformed("Invalid Condition type : %s.", op)
			}
		}
	}
	return nil
}

// String returns the compact JSON form of the document.
func (d *Document) String() string {
	b, _ := json.Marshal(d)
	return string(b)
}

// Actions returns the sorted, de-duplicated actions a document mentions
// (used by the UI and policy summaries).
func (d *Document) Actions() []string {
	set := map[string]bool{}
	for _, s := range d.Statement {
		for _, a := range s.Action {
			set[a] = true
		}
	}
	out := make([]string, 0, len(set))
	for a := range set {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}
