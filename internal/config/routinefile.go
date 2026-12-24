package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"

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
	out, err := encodeYAML(cmp.Or(doc, list))
	if err != nil {
		return nil, err
	}
	if doc == nil {
		out = slices.Concat(b, []byte("\n"), out)
	}
	return verified(b, out, func(rs []Routine) []Routine { return append(rs, r) })
}

func ChangeRoutine(b []byte, number int, name string, r Routine) ([]byte, error) {
	doc, list, err := routineAt(b, number, name)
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
	out, err := encodeYAML(doc)
	if err != nil {
		return nil, err
	}
	return verified(b, out, func(rs []Routine) []Routine {
		rs[number-1] = rs[number-1].changed(r)
		return rs
	})
}

func RemoveRoutine(b []byte, number int, name string) ([]byte, error) {
	doc, list, err := routineAt(b, number, name)
	if err != nil {
		return nil, err
	}
	list.Content = slices.Delete(list.Content, number-1, number)
	out, err := encodeYAML(doc)
	if err != nil {
		return nil, err
	}
	return verified(b, out, func(rs []Routine) []Routine { return slices.Delete(rs, number-1, number) })
}

func routineAt(b []byte, number int, name string) (doc, list *yaml.Node, err error) {
	doc, list, err = routineNodes(b)
	if err != nil {
		return nil, nil, err
	}
	if number < 1 || number > len(list.Content) {
		return nil, nil, fmt.Errorf("%d 番の項目はありません（全部で %d 件）", number, len(list.Content))
	}
	var now Routine
	if err := list.Content[number-1].Decode(&now); err != nil {
		return nil, nil, err
	}
	if now.Name != name {
		return nil, nil, fmt.Errorf("%d 番の項目の名前は「%s」で、「%s」ではありません", number, now.Name, name)
	}
	return doc, list, nil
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
	list.Content = slices.DeleteFunc(list.Content, func(n *yaml.Node) bool { return n.ShortTag() == "!!null" })
	return doc, list, nil
}

func (r Routine) changed(by Routine) Routine {
	if by.Every != 0 {
		r.Every, r.AfterGap, r.At, r.Days = by.Every, 0, "", nil
	}
	if by.AfterGap != 0 {
		r.Every, r.AfterGap, r.At, r.Days = 0, by.AfterGap, "", nil
	}
	if by.At != "" {
		r.Every, r.AfterGap, r.At = 0, 0, by.At
	}
	if len(by.Days) > 0 {
		r.Days = by.Days
	}
	r.Name = cmp.Or(by.Name, r.Name)
	r.Prompt = cmp.Or(by.Prompt, r.Prompt)
	return r
}

func sameRoutine(want, got Routine) bool {
	return want.Name == got.Name && want.Every == got.Every && want.AfterGap == got.AfterGap && want.At == got.At && slices.Equal(want.Days, got.Days) && want.Prompt == got.Prompt
}

func verified(before, after []byte, change func([]Routine) []Routine) ([]byte, error) {
	was, err := ParseRoutines(before)
	if err != nil {
		return nil, err
	}
	got, err := ParseRoutines(after)
	if err != nil {
		return nil, fmt.Errorf("直すと読めなくなります: %w", err)
	}
	if !slices.EqualFunc(change(was), got, sameRoutine) {
		return nil, errors.New("書き直すと、頼まれていない所の中身まで変わります。手で直してください")
	}
	return after, nil
}

func setRoutine(item *yaml.Node, r Routine) error {
	if r.Every != 0 {
		dropField(item, "after_gap")
		dropField(item, "at")
		dropField(item, "days")
	}
	if r.AfterGap != 0 {
		dropField(item, "every")
		dropField(item, "at")
		dropField(item, "days")
	}
	if r.At != "" {
		dropField(item, "every")
		dropField(item, "after_gap")
	}
	for _, f := range []struct {
		key   string
		value any
		given bool
	}{
		{"name", r.Name, r.Name != ""},
		{"every", r.Every.String(), r.Every != 0},
		{"after_gap", r.AfterGap.String(), r.AfterGap != 0},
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
		item.Content = slices.Delete(item.Content, i, i+2)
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

func encodeYAML(n *yaml.Node) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(n); err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return b.Bytes(), nil
}
