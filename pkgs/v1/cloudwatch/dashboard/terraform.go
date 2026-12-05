package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Terraform returns an aws_cloudwatch_dashboard resource that recreates a
// dashboard: dashboard_body is jsonencode(...) of the body written as HCL,
// so it can be edited in Terraform. The resource label is derived from the
// dashboard name.
func Terraform(name string, body []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "resource \"aws_cloudwatch_dashboard\" %s {\n", hclString(resourceLabel(name)))
	fmt.Fprintf(&b, "  dashboard_name = %s\n", hclString(name))
	b.WriteString("  dashboard_body = jsonencode(")
	writeHCL(&b, doc, 1)
	b.WriteString(")\n}\n")
	return b.String(), nil
}

var nonLabel = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func resourceLabel(name string) string {
	l := nonLabel.ReplaceAllString(name, "_")
	if l == "" || (l[0] >= '0' && l[0] <= '9') || l[0] == '-' {
		l = "dashboard_" + l
	}
	return l
}

var bareKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

func writeHCL(b *strings.Builder, v any, depth int) {
	indent := strings.Repeat("  ", depth+1)
	closing := strings.Repeat("  ", depth)
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			b.WriteString("{}")
			return
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("{\n")
		for _, k := range keys {
			b.WriteString(indent)
			if bareKey.MatchString(k) {
				b.WriteString(k)
			} else {
				b.WriteString(hclString(k))
			}
			b.WriteString(" = ")
			writeHCL(b, t[k], depth+1)
			b.WriteString("\n")
		}
		b.WriteString(closing + "}")
	case []any:
		if len(t) == 0 {
			b.WriteString("[]")
			return
		}
		if scalarList(t) {
			b.WriteString("[")
			for i, e := range t {
				if i > 0 {
					b.WriteString(", ")
				}
				if m, ok := e.(map[string]any); ok {
					writeInlineObject(b, m)
					continue
				}
				writeHCL(b, e, depth+1)
			}
			b.WriteString("]")
			return
		}
		b.WriteString("[\n")
		for _, e := range t {
			b.WriteString(indent)
			writeHCL(b, e, depth+1)
			b.WriteString(",\n")
		}
		b.WriteString(closing + "]")
	case string:
		b.WriteString(hclString(t))
	case json.Number:
		b.WriteString(t.String())
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case nil:
		b.WriteString("null")
	}
}

func writeInlineObject(b *strings.Builder, m map[string]any) {
	if len(m) == 0 {
		b.WriteString("{}")
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b.WriteString("{ ")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(", ")
		}
		if bareKey.MatchString(k) {
			b.WriteString(k)
		} else {
			b.WriteString(hclString(k))
		}
		b.WriteString(" = ")
		writeHCL(b, m[k], 0)
	}
	b.WriteString(" }")
}

// scalarList reports whether a list holds only scalars and short objects
// (metrics rows), written on one line.
func scalarList(l []any) bool {
	for _, e := range l {
		switch t := e.(type) {
		case []any:
			return false
		case map[string]any:
			if len(t) > 4 {
				return false
			}
			for _, v := range t {
				switch v.(type) {
				case []any, map[string]any:
					return false
				}
			}
		}
	}
	return true
}

// hclString quotes a string for HCL, escaping template sequences.
func hclString(s string) string {
	q := strconv.Quote(s)
	q = strings.ReplaceAll(q, "${", "$${")
	q = strings.ReplaceAll(q, "%{", "%%{")
	return q
}
