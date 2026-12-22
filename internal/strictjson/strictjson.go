// Package strictjson reads JSON that must not be half understood, and edits JSON files that belong to
// someone else. encoding/json keeps the last of two equal keys, ignores what follows the document and turns
// numbers into float64: each loses something without a word.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Unmarshal decodes the one document of data into v. Numbers in an `any` are json.Number, exact. Two equal
// keys in an object and anything after the document are errors.
func Unmarshal(data []byte, v any) error {
	if err := check(data); err != nil {
		return err
	}
	return decoder(data).Decode(v)
}

func decoder(data []byte) *json.Decoder {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	return d
}

func check(data []byte) error {
	d := decoder(data)
	if err := checkValue(d); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("there is something after the end of the JSON value")
	}
	return nil
}

func checkValue(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	open, ok := t.(json.Delim)
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for d.More() {
		if open == '{' {
			t, err := d.Token()
			if err != nil {
				return err
			}
			key, _ := t.(string)
			if seen[key] {
				return fmt.Errorf("the key %q is given twice in the same object", key)
			}
			seen[key] = true
		}
		if err := checkValue(d); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// Object is a JSON object whose values are kept as they are written, in their order.
type Object struct {
	keys   []string
	values map[string]json.RawMessage
}

// ParseObject reads the one object of data.
func ParseObject(data []byte) (*Object, error) {
	if err := check(data); err != nil {
		return nil, err
	}
	o := &Object{values: map[string]json.RawMessage{}}
	d := decoder(data)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("expected a JSON object")
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		o.put(t.(string), v)
	}
	return o, nil
}

// Get returns the text of a value, nil when the key is absent.
func (o *Object) Get(key string) json.RawMessage { return o.values[key] }

// Keys returns the keys in the order of the text.
func (o *Object) Keys() []string { return o.keys }

// Set replaces a value in place, or adds it at the end.
func (o *Object) Set(key string, v any) error {
	b, err := marshal(v)
	if err == nil {
		o.put(key, b)
	}
	return err
}

func (o *Object) put(key string, v json.RawMessage) {
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = v
}

// Text returns the object, indented, with a final newline.
func (o *Object) Text() ([]byte, error) {
	b, err := o.compact()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func (o *Object) compact() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := marshal(key)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(o.values[key])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshal is json.Marshal without the escaping of <, > and &, which a configuration file does not need.
func marshal(v any) ([]byte, error) {
	if o, ok := v.(*Object); ok {
		return o.compact()
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
