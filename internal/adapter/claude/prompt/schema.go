package prompt

import (
	"encoding/json"
	"fmt"

	"github.com/gopherconjp/assie/internal/app/store"
)

type schema struct {
	Type       string     `json:"type"`
	Properties properties `json:"properties,omitempty"`
	Items      *schema    `json:"items,omitempty"`
	Enum       any        `json:"enum,omitempty"`
	Required   []string   `json:"required,omitempty"`
}

type property struct {
	name   string
	schema schema
}

type properties []property

func (ps properties) MarshalJSON() ([]byte, error) {
	b := []byte{'{'}
	for i, p := range ps {
		value, err := json.Marshal(p.schema)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", p.name, err)
		}
		if i > 0 {
			b = append(b, ',')
		}
		b = fmt.Appendf(b, "%q:%s", p.name, value)
	}
	return append(b, '}'), nil
}

func arraySchema(items schema) schema {
	return schema{Type: "array", Items: &items}
}

func listSchema(name string, item schema) json.RawMessage {
	b, err := json.Marshal(schema{Type: "object", Properties: properties{{name, arraySchema(item)}}, Required: []string{name}})
	if err != nil {
		panic(err)
	}
	return b
}

func ReaderSchema() json.RawMessage {
	return listSchema("events", schema{
		Type: "object",
		Properties: properties{
			{"id", schema{Type: "string"}},
			{"relevant", schema{Type: "boolean"}},
			{"summary", schema{Type: "string"}},
			{"suggestion", schema{Type: "string"}},
		},
		Required: []string{"id", "relevant", "summary", "suggestion"},
	})
}

func ReflectorSchema() json.RawMessage {
	return listSchema("ops", schema{
		Type: "object",
		Properties: properties{
			{"op", schema{Type: "string", Enum: opTypes}},
			{"item_id", schema{Type: "integer"}},
			{"kind", schema{Type: "string", Enum: store.Kinds}},
			{"title", schema{Type: "string"}},
			{"detail", schema{Type: "string"}},
			{"action", schema{Type: "string"}},
			{"links", arraySchema(schema{Type: "string"})},
			{"reason", schema{Type: "string"}},
		},
		Required: []string{"op"},
	})
}
