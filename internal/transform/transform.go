// Package transform reshapes payloads with a JSON template. Templates only copy
// values, so customers can write them without being able to run code.
package transform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var slot = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

func decode(b []byte) (any, error) {
	var v any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, errors.New("unexpected content after the JSON value")
	}
	return v, nil
}

// Check reports whether a template can be used.
func Check(template string) error {
	if _, err := decode([]byte(template)); err != nil {
		return fmt.Errorf("template must be valid JSON: %w", err)
	}
	return nil
}

// Apply fills a template's {{dotted.path}} slots from body. A string that is a single
// slot keeps the value's own type; slots inside longer text are written as text.
func Apply(template string, body []byte) ([]byte, error) {
	t, err := decode([]byte(template))
	if err != nil {
		return nil, fmt.Errorf("template: %w", err)
	}
	data, err := decode(body)
	if err != nil {
		return nil, errors.New("payload isn't JSON, so the template can't be applied")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fill(t, data)); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func fill(t, data any) any {
	switch v := t.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = fill(x, data)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = fill(x, data)
		}
		return out
	case string:
		if m := slot.FindStringSubmatchIndex(v); m != nil && m[0] == 0 && m[1] == len(v) {
			return Lookup(data, v[m[2]:m[3]])
		}
		return slot.ReplaceAllStringFunc(v, func(s string) string {
			switch x := Lookup(data, slot.FindStringSubmatch(s)[1]).(type) {
			case nil:
				return ""
			case string:
				return x
			case map[string]any, []any:
				b, _ := json.Marshal(x)
				return string(b)
			default:
				return fmt.Sprint(x)
			}
		})
	}
	return t
}

// Lookup follows a dotted path; numbers index into lists. A missing path gives nil.
func Lookup(v any, path string) any {
	for _, key := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			v = x[i]
		default:
			return nil
		}
	}
	return v
}

// Fields lists every field in a payload with its type, such as "data.amount": "number". Lists are not searched, because their items vary.
func Fields(body []byte) map[string]string {
	v, err := decode(body)
	if err != nil {
		return nil
	}
	out := map[string]string{}
	walk(v, "", 0, out)
	return out
}

func walk(v any, path string, depth int, out map[string]string) {
	if len(out) >= 500 || depth > 8 {
		return
	}
	kind := "null"
	switch x := v.(type) {
	case map[string]any:
		kind = "object"
		for k, c := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			walk(c, p, depth+1, out)
		}
	case []any:
		kind = "list"
	case string:
		kind = "text"
	case json.Number:
		kind = "number"
	case bool:
		kind = "true/false"
	}
	if path != "" {
		out[path] = kind
	}
}
