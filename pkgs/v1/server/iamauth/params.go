package iamauth

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
)

// Params gives uniform access to the parameters of an AWS Query protocol
// (form or query string) or JSON protocol (X-Amz-Target + JSON body) request,
// for request mappers.
type Params struct {
	// Action is the API action ("" when the request carries none).
	Action string
	form   url.Values
	json   map[string]any
}

// ParseParams reads the action and parameters of a request. targetPrefix is
// the X-Amz-Target prefix of the JSON protocol ("AmazonSQS."); requests with
// another prefix have no action.
func ParseParams(r *http.Request, body []byte, targetPrefix string) *Params {
	p := &Params{}
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		if a, ok := strings.CutPrefix(target, targetPrefix); ok {
			p.Action = a
		}
		_ = json.Unmarshal(body, &p.json)
		return p
	}
	p.form = r.URL.Query()
	if r.Method == http.MethodPost {
		if form, err := url.ParseQuery(string(body)); err == nil {
			for k, v := range form {
				p.form[k] = v
			}
		}
	}
	p.Action = p.form.Get("Action")
	return p
}

// String returns a string parameter (a top-level JSON member or form value).
func (p *Params) String(name string) string {
	if p.json != nil {
		if s, ok := p.json[name].(string); ok {
			return s
		}
		return ""
	}
	return p.form.Get(name)
}

// Strings returns a list parameter: a JSON array of strings, or the Query
// protocol members "<name>.member.N" / "<name>.N".
func (p *Params) Strings(name string) []string {
	if p.json != nil {
		list, _ := p.json[name].([]any)
		var out []string
		for _, v := range list {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	var out []string
	for _, pattern := range []string{"%s.member.%d", "%s.%d"} {
		for i := 1; ; i++ {
			v, ok := p.form[fmt.Sprintf(pattern, name, i)]
			if !ok {
				break
			}
			out = append(out, v[0])
		}
		if len(out) > 0 {
			return out
		}
	}
	return out
}

// Objects returns a JSON array of objects (nil for Query requests).
func (p *Params) Objects(name string) []map[string]any {
	list, _ := p.json[name].([]any)
	var out []map[string]any
	for _, v := range list {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// StringMap returns a JSON object of strings (tags) or the Query protocol
// entries "<name>.N.Key" / "<name>.N.Value".
func (p *Params) StringMap(name string) map[string]string {
	out := map[string]string{}
	if p.json != nil {
		switch v := p.json[name].(type) {
		case map[string]any:
			for k, val := range v {
				if s, ok := val.(string); ok {
					out[k] = s
				}
			}
		case []any:
			for _, item := range v {
				if m, ok := item.(map[string]any); ok {
					k, _ := m["Key"].(string)
					val, _ := m["Value"].(string)
					if k != "" {
						out[k] = val
					}
				}
			}
		}
		return out
	}
	for i := 1; ; i++ {
		k := p.form.Get(fmt.Sprintf("%s.%d.Key", name, i))
		if k == "" {
			return out
		}
		out[k] = p.form.Get(fmt.Sprintf("%s.%d.Value", name, i))
	}
}

// RequestTags returns the aws:RequestTag/<key> and aws:TagKeys condition
// keys for the tags of a request (nil when there are none).
func RequestTags(tags map[string]string) iampolicy.Context {
	if len(tags) == 0 {
		return nil
	}
	c := iampolicy.Context{}
	iampolicy.RequestTagContext(c, tags)
	return c
}
