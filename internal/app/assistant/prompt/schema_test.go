package prompt

import (
	"encoding/json"
	"reflect"
	"testing"
)

type schemaNode struct {
	Type       string                `json:"type"`
	Properties map[string]schemaNode `json:"properties"`
	Items      *schemaNode           `json:"items"`
	Required   []string              `json:"required"`
}

func TestReaderSchema(t *testing.T) {
	t.Parallel()
	t.Run("content and order", func(t *testing.T) {
		t.Parallel()
		if got, want := string(ReaderSchema()), `{"type":"object","properties":{"events":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"relevant":{"type":"boolean"},"summary":{"type":"string"},"suggestion":{"type":"string"}},"required":["id","relevant","summary","suggestion"]}}},"required":["events"]}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("matches the go type", func(t *testing.T) {
		t.Parallel()
		matchSchema(t, ReaderSchema(), ReaderOutput{})
	})
}

func TestReflectorSchema(t *testing.T) {
	t.Parallel()
	t.Run("content and order", func(t *testing.T) {
		t.Parallel()
		if got, want := string(ReflectorSchema()), `{"type":"object","properties":{"ops":{"type":"array","items":{"type":"object","properties":{"op":{"type":"string","enum":["add","update","close"]},"item_id":{"type":"integer"},"kind":{"type":"string","enum":["task","decide","info"]},"title":{"type":"string"},"detail":{"type":"string"},"action":{"type":"string"},"links":{"type":"array","items":{"type":"string"}},"reason":{"type":"string"}},"required":["op"]}}},"required":["ops"]}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})

	t.Run("matches the go type", func(t *testing.T) {
		t.Parallel()
		matchSchema(t, ReflectorSchema(), ReflectorOutput{})
	})
}

func matchSchema(t *testing.T, schema json.RawMessage, output any) {
	t.Helper()
	var n schemaNode
	if err := json.Unmarshal(schema, &n); err != nil {
		t.Fatal(err)
	}
	typ := reflect.TypeOf(output)
	checkSchema(t, typ.Name(), n, typ)
}

func checkSchema(t *testing.T, path string, n schemaNode, typ reflect.Type) {
	t.Helper()
	want := map[reflect.Kind]string{reflect.Struct: "object", reflect.Slice: "array", reflect.String: "string", reflect.Bool: "boolean", reflect.Int: "integer"}[typ.Kind()]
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
		for f := range typ.Fields() {
			name := f.Tag.Get("json")
			p, ok := n.Properties[name]
			if !ok {
				t.Errorf("%s: %s is not in the schema", path, name)
				continue
			}
			checkSchema(t, path+"."+name, p, f.Type)
		}
		if len(n.Properties) != typ.NumField() {
			t.Errorf("%s: schema has %d properties for %d fields of %s", path, len(n.Properties), typ.NumField(), typ)
		}
		for _, r := range n.Required {
			if _, ok := n.Properties[r]; !ok {
				t.Errorf("%s: required %s is not a field of %s", path, r, typ)
			}
		}
	}
}
