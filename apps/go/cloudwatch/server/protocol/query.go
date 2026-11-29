package protocol

import (
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// DecodeQuery decodes AWS Query protocol form values into out (a pointer to
// one of the input structs). Members are addressed by their JSON names;
// lists use "<Name>.member.<N>" (1-based). Unknown parameters are ignored.
func DecodeQuery(form url.Values, out any) error {
	root := &qnode{}
	for key, vals := range form {
		if key == "Action" || key == "Version" || len(vals) == 0 {
			continue
		}
		root.insert(strings.Split(key, "."), vals[0])
	}
	return root.assign(reflect.ValueOf(out).Elem(), "")
}

type qnode struct {
	value    *string
	children map[string]*qnode
}

func (n *qnode) insert(path []string, v string) {
	if len(path) == 0 {
		n.value = &v
		return
	}
	if n.children == nil {
		n.children = map[string]*qnode{}
	}
	c := n.children[path[0]]
	if c == nil {
		c = &qnode{}
		n.children[path[0]] = c
	}
	c.insert(path[1:], v)
}

func jsonName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "" || tag == "-" {
		return ""
	}
	return strings.Split(tag, ",")[0]
}

func (n *qnode) assign(v reflect.Value, path string) error {
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return n.assign(v.Elem(), path)
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(Timestamp{}) {
			if n.value == nil {
				return fmt.Errorf("%s must be a timestamp", path)
			}
			t, err := ParseTimestamp(*n.value)
			if err != nil {
				return fmt.Errorf("invalid value for %s: %w", path, err)
			}
			v.Set(reflect.ValueOf(Timestamp{t}))
			return nil
		}
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			name := jsonName(f)
			c, ok := n.children[name]
			if name == "" || !ok {
				continue
			}
			if err := c.assign(v.Field(i), join(path, name)); err != nil {
				return err
			}
		}
		return nil
	case reflect.Slice:
		members := n.children["member"]
		if members == nil {
			// An empty list is sent as "Name=" with no members.
			return nil
		}
		idx := make([]int, 0, len(members.children))
		for k := range members.children {
			i, err := strconv.Atoi(k)
			if err != nil || i < 1 {
				return fmt.Errorf("invalid list index %q in %s", k, path)
			}
			idx = append(idx, i)
		}
		sort.Ints(idx)
		if len(idx) > 0 && idx[len(idx)-1] > 10000 {
			return fmt.Errorf("list %s is too long", path)
		}
		s := reflect.MakeSlice(v.Type(), len(idx), len(idx))
		for j, i := range idx {
			if err := members.children[strconv.Itoa(i)].assign(s.Index(j), fmt.Sprintf("%s.member.%d", path, i)); err != nil {
				return err
			}
		}
		v.Set(s)
		return nil
	}
	if n.value == nil {
		return nil
	}
	raw := *n.value
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("invalid boolean for %s: %q", path, raw)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int64, reflect.Int32:
		i, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid integer for %s: %q", path, raw)
		}
		v.SetInt(i)
	case reflect.Float64:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("invalid number for %s: %q", path, raw)
		}
		v.SetFloat(f)
	default:
		return fmt.Errorf("unsupported member %s", path)
	}
	return nil
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}
