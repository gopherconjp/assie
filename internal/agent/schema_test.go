package agent

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
)

type schemaNode struct {
	Type       string                `json:"type"`
	Properties map[string]schemaNode `json:"properties"`
	Items      *schemaNode           `json:"items"`
	Required   []string              `json:"required"`
}

func TestSchemasKeepMeaning(t *testing.T) {
	for name, c := range map[string]struct {
		got  json.RawMessage
		want string
	}{
		"reader":    {readerSchema(), `{"type":"object","properties":{"events":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"relevant":{"type":"boolean"},"summary":{"type":"string"},"suggestion":{"type":"string"}},"required":["id","relevant","summary","suggestion"]}}},"required":["events"]}`},
		"reflector": {reflectorSchema(), `{"type":"object","properties":{"ops":{"type":"array","items":{"type":"object","properties":{"op":{"type":"string","enum":["add","update","close"]},"item_id":{"type":"integer"},"kind":{"type":"string","enum":["task","decide","info"]},"title":{"type":"string"},"detail":{"type":"string"},"action":{"type":"string"},"links":{"type":"array","items":{"type":"string"}},"reason":{"type":"string"}},"required":["op"]}}},"required":["ops"]}`},
	} {
		var got, want any
		if err := json.Unmarshal(c.got, &got); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := json.Unmarshal([]byte(c.want), &want); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %s, want %s", name, c.got, c.want)
		}
	}
}

func TestSchemasMatchGoTypes(t *testing.T) {
	for _, c := range []struct {
		schema json.RawMessage
		output any
	}{{readerSchema(), readerOutput{}}, {reflectorSchema(), reflectorOutput{}}} {
		var n schemaNode
		if err := json.Unmarshal(c.schema, &n); err != nil {
			t.Fatal(err)
		}
		typ := reflect.TypeOf(c.output)
		checkSchema(t, typ.Name(), n, typ)
	}
}

func checkSchema(t *testing.T, path string, n schemaNode, typ reflect.Type) {
	t.Helper()
	want := map[reflect.Kind]string{
		reflect.Struct: "object", reflect.Slice: "array", reflect.String: "string", reflect.Bool: "boolean", reflect.Int: "integer",
	}[typ.Kind()]
	if want == "" || n.Type != want {
		t.Errorf("%s: schema type %q for Go type %s", path, n.Type, typ)
		return
	}
	switch typ.Kind() {
	case reflect.Slice:
		if n.Items == nil {
			t.Errorf("%s: no items", path)
			return
		}
		checkSchema(t, path+"[]", *n.Items, typ.Elem())
	case reflect.Struct:
		var names []string
		for f := range typ.Fields() {
			name := f.Tag.Get("json")
			names = append(names, name)
			p, ok := n.Properties[name]
			if !ok {
				t.Errorf("%s: %s is not in the schema", path, name)
				continue
			}
			checkSchema(t, path+"."+name, p, f.Type)
		}
		if len(n.Properties) != len(names) {
			t.Errorf("%s: schema has %d properties for fields %v", path, len(n.Properties), names)
		}
		for _, r := range n.Required {
			if !slices.Contains(names, r) {
				t.Errorf("%s: required %s is not a field of %s", path, r, typ)
			}
		}
	}
}
