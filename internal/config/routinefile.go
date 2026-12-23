package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

func ParseRoutines(b []byte) ([]Routine, error) {
	var rs []Routine
	if err := yaml.Unmarshal(b, &rs); err != nil {
		return nil, err
	}
	return rs, nil
}

func RoutineItems(b []byte) ([]string, error) {
	_, list, err := routineNodes(b)
	if err != nil {
		return nil, err
	}
	items := make([]string, len(list.Content))
	for i, item := range list.Content {
		out, err := encodeYAML(item)
		if err != nil {
			return nil, err
		}
		items[i] = string(out)
	}
	return items, nil
}

func AddRoutine(b []byte, r Routine) ([]byte, error) {
	doc, list, err := routineNodes(b)
	if err != nil {
		return nil, err
	}
	item := &yaml.Node{Kind: yaml.MappingNode}
	if err := setRoutine(item, r); err != nil {
		return nil, err
	}
	if len(list.Content) == 0 {
		list.Style &^= yaml.FlowStyle
	}
	list.Content = append(list.Content, item)
	if doc != nil {
		return encodeRoutines(doc)
	}
	out, err := encodeRoutines(list)
	if err != nil {
		return nil, err
	}
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		out = append([]byte("\n"), out...)
	}
	return append(bytes.Clone(b), out...), nil
}

func ChangeRoutine(b []byte, number int, r Routine) ([]byte, error) {
	doc, list, err := routineAt(b, number)
	if err != nil {
		return nil, err
	}
	item := list.Content[number-1]
	if item.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%d 番の項目は name・prompt などを並べた形ではありません", number)
	}
	if err := setRoutine(item, r); err != nil {
		return nil, err
	}
	return encodeRoutines(doc)
}

func RemoveRoutine(b []byte, number int) ([]byte, error) {
	doc, list, err := routineAt(b, number)
	if err != nil {
		return nil, err
	}
	list.Content = append(list.Content[:number-1], list.Content[number:]...)
	return encodeRoutines(doc)
}

func routineAt(b []byte, number int) (doc, list *yaml.Node, err error) {
	doc, list, err = routineNodes(b)
	if err == nil && (number < 1 || number > len(list.Content)) {
		err = fmt.Errorf("%d 番の項目はありません（全部で %d 件）", number, len(list.Content))
	}
	return doc, list, err
}

func routineNodes(b []byte) (doc, list *yaml.Node, err error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	doc = new(yaml.Node)
	if err := dec.Decode(doc); errors.Is(err, io.EOF) {
		return nil, &yaml.Node{Kind: yaml.SequenceNode}, nil
	} else if err != nil {
		return nil, nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("--- で区切った2つ目の文書があります")
	}
	list = doc.Content[0]
	if list.Kind != yaml.SequenceNode {
		return nil, nil, errors.New("ルーティンの配列ではありません")
	}
	return doc, list, nil
}

func setRoutine(item *yaml.Node, r Routine) error {
	if r.Every != 0 {
		dropField(item, "at")
		dropField(item, "days")
	}
	if r.At != "" {
		dropField(item, "every")
	}
	for _, f := range []struct {
		key   string
		value any
		given bool
	}{
		{"name", r.Name, r.Name != ""},
		{"every", r.Every.String(), r.Every != 0},
		{"at", r.At, r.At != ""},
		{"days", r.Days, len(r.Days) > 0},
		{"prompt", r.Prompt, r.Prompt != ""},
	} {
		if !f.given {
			continue
		}
		if err := setField(item, f.key, f.value); err != nil {
			return err
		}
	}
	return nil
}

func fieldIndex(item *yaml.Node, key string) int {
	for i := 0; i+1 < len(item.Content); i += 2 {
		if item.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func dropField(item *yaml.Node, key string) {
	if i := fieldIndex(item, key); i >= 0 {
		item.Content = append(item.Content[:i], item.Content[i+2:]...)
	}
}

func setField(item *yaml.Node, key string, value any) error {
	var v yaml.Node
	if err := v.Encode(value); err != nil {
		return fmt.Errorf("encode %s: %w", key, err)
	}
	if v.Kind == yaml.SequenceNode {
		v.Style = yaml.FlowStyle
	}
	if i := fieldIndex(item, key); i >= 0 {
		v.LineComment = item.Content[i+1].LineComment
		item.Content[i+1] = &v
		return nil
	}
	item.Content = append(item.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, &v)
	return nil
}

func encodeRoutines(n *yaml.Node) ([]byte, error) {
	out, err := encodeYAML(n)
	if err != nil {
		return nil, err
	}
	if _, err := ParseRoutines(out); err != nil {
		return nil, fmt.Errorf("直すと読めなくなります: %w", err)
	}
	return out, nil
}

func encodeYAML(n *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return b.Bytes(), nil
}
