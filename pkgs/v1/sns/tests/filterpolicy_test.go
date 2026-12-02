package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

func attrs(kv ...string) map[string]sns.MessageAttribute {
	out := map[string]sns.MessageAttribute{}
	for i := 0; i < len(kv); i += 3 {
		out[kv[i]] = sns.MessageAttribute{DataType: kv[i+1], StringValue: kv[i+2]}
	}
	return out
}

func TestFilterPolicyAttributes(t *testing.T) {
	cases := []struct {
		name   string
		policy string
		attrs  map[string]sns.MessageAttribute
		want   bool
	}{
		{"exact", `{"store":["example_corp"]}`, attrs("store", "String", "example_corp"), true},
		{"exact miss", `{"store":["example_corp"]}`, attrs("store", "String", "other"), false},
		{"missing key", `{"store":["example_corp"]}`, nil, false},
		{"or values", `{"color":["red","blue"]}`, attrs("color", "String", "blue"), true},
		{"and keys", `{"a":["1"],"b":["2"]}`, attrs("a", "String", "1"), false},
		{"number exact", `{"price":[100]}`, attrs("price", "Number", "100.0"), true},
		{"numeric range", `{"price":[{"numeric":[">",0,"<=",150]}]}`, attrs("price", "Number", "150"), true},
		{"numeric out", `{"price":[{"numeric":[">",0,"<=",150]}]}`, attrs("price", "Number", "151"), false},
		{"numeric eq", `{"price":[{"numeric":["=",3]}]}`, attrs("price", "Number", "3"), true},
		{"string vs number", `{"price":[{"numeric":[">",1]}]}`, attrs("price", "String", "5"), false},
		{"prefix", `{"event":[{"prefix":"order-"}]}`, attrs("event", "String", "order-created"), true},
		{"suffix", `{"file":[{"suffix":".png"}]}`, attrs("file", "String", "a.png"), true},
		{"ignore case", `{"s":[{"equals-ignore-case":"ABC"}]}`, attrs("s", "String", "abc"), true},
		{"anything-but", `{"s":[{"anything-but":["a","b"]}]}`, attrs("s", "String", "c"), true},
		{"anything-but hit", `{"s":[{"anything-but":["a","b"]}]}`, attrs("s", "String", "a"), false},
		{"anything-but missing", `{"s":[{"anything-but":"a"}]}`, nil, false},
		{"anything-but prefix", `{"s":[{"anything-but":{"prefix":"tmp-"}}]}`, attrs("s", "String", "tmp-1"), false},
		{"anything-but number", `{"n":[{"anything-but":[1,2]}]}`, attrs("n", "Number", "3"), true},
		{"exists true", `{"s":[{"exists":true}]}`, attrs("s", "String", "x"), true},
		{"exists false", `{"s":[{"exists":false}]}`, nil, true},
		{"exists false present", `{"s":[{"exists":false}]}`, attrs("s", "String", "x"), false},
		{"array attribute", `{"tags":["b"]}`, attrs("tags", "String.Array", `["a","b"]`), true},
		{"cidr", `{"ip":[{"cidr":"10.0.0.0/24"}]}`, attrs("ip", "String", "10.0.0.7"), true},
		{"cidr miss", `{"ip":[{"cidr":"10.0.0.0/24"}]}`, attrs("ip", "String", "10.0.1.7"), false},
		{"$or", `{"$or":[{"a":["1"]},{"b":["2"]}]}`, attrs("b", "String", "2"), true},
		{"$or miss", `{"$or":[{"a":["1"]},{"b":["2"]}]}`, attrs("b", "String", "3"), false},
		{"nested never matches attributes", `{"a":{"b":["c"]}}`, attrs("a", "String", "x"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fp, err := sns.ParseFilterPolicy(c.policy)
			require.NoError(t, err)
			assert.Equal(t, c.want, fp.MatchAttributes(c.attrs))
		})
	}
}

func TestFilterPolicyBody(t *testing.T) {
	cases := []struct {
		name   string
		policy string
		body   string
		want   bool
	}{
		{"nested", `{"order":{"status":["paid"]}}`, `{"order":{"status":"paid"}}`, true},
		{"nested miss", `{"order":{"status":["paid"]}}`, `{"order":{"status":"new"}}`, false},
		{"array of objects", `{"items":{"sku":["X"]}}`, `{"items":[{"sku":"Y"},{"sku":"X"}]}`, true},
		{"bool not matched by string", `{"ok":["true"]}`, `{"ok":true}`, false},
		{"null", `{"v":[null]}`, `{"v":null}`, true},
		{"number", `{"n":[{"numeric":[">=",10]}]}`, `{"n":12}`, true},
		{"not json", `{"a":["b"]}`, `plain text`, false},
		{"nested exists false", `{"a":{"b":[{"exists":false}]}}`, `{"c":1}`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fp, err := sns.ParseFilterPolicy(c.policy)
			require.NoError(t, err)
			assert.Equal(t, c.want, fp.MatchBody(c.body))
		})
	}
}

func TestFilterPolicyInvalid(t *testing.T) {
	for _, p := range []string{
		`not json`, `{}`, `{"a":"b"}`, `{"a":[]}`, `{"a":[true]}`, `{"a":[{"numeric":[">"]}]}`,
		`{"a":[{"numeric":["<",5,">",1]}]}`, `{"a":[{"unknown":1}]}`, `{"a":[{"cidr":"nope"}]}`,
		`{"$or":[{"a":["1"]}]}`, `{"a":[{"anything-but":{"numeric":[">",1]}}]}`,
	} {
		_, err := sns.ParseFilterPolicy(p)
		assert.Error(t, err, p)
	}
}
