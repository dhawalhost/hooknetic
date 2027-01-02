package domain

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Envelope is the Standard Webhooks payload shape.
func Envelope(typ string, data any) ([]byte, error) {
	return json.Marshal(map[string]any{"type": typ, "timestamp": time.Now().UTC(), "data": data})
}

// MatchType accepts exact names and trailing wildcards such as "invoice.*".
func MatchType(patterns []string, typ string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if p == typ || (strings.HasSuffix(p, "*") && strings.HasPrefix(typ, strings.TrimSuffix(p, "*"))) {
			return true
		}
	}
	return false
}

// MatchFilter requires every dotted path to hold one of its allowed values.
func MatchFilter(filter map[string][]string, body []byte) bool {
	if len(filter) == 0 {
		return true
	}
	var root any
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.UseNumber()
	if dec.Decode(&root) != nil {
		return false
	}
next:
	for path, allowed := range filter {
		cur := root
		for _, key := range strings.Split(path, ".") {
			m, ok := cur.(map[string]any)
			if !ok {
				return false
			}
			if cur, ok = m[key]; !ok {
				return false
			}
		}
		for _, a := range allowed {
			if fmt.Sprint(cur) == a {
				continue next
			}
		}
		return false
	}
	return true
}

// Field is what is known about one payload field.
type Field struct {
	Kind string `json:"k"`
	Seen int    `json:"n"`
}

// Shape is what one event type's payload usually looks like.
type Shape struct {
	Samples int
	Fields  map[string]Field
}

const establishedAfter = 20 // samples before a field counts as always present

// Learn folds one payload into the shape and describes anything that changed.
func (sh *Shape) Learn(fields map[string]string) (changes []string) {
	if sh.Fields == nil {
		sh.Fields = map[string]Field{}
	}
	for path, f := range sh.Fields {
		// Optional fields come and go; only a field that was in every sample matters.
		if _, ok := fields[path]; !ok && sh.Samples >= establishedAfter && f.Seen == sh.Samples && !parentGone(path, fields) {
			changes = append(changes, strconv.Quote(path)+" is no longer sent")
		}
	}
	for path, kind := range fields {
		f := sh.Fields[path]
		if f.Kind != "" && f.Kind != "null" && kind != "null" && kind != f.Kind && sh.Samples >= establishedAfter {
			changes = append(changes, strconv.Quote(path)+" changed from "+f.Kind+" to "+kind)
		}
		if kind != "null" || f.Kind == "" {
			f.Kind = kind
		}
		f.Seen++
		sh.Fields[path] = f
	}
	sh.Samples++
	return
}

// parentGone avoids listing every child of a field that went away or became null.
func parentGone(path string, fields map[string]string) bool {
	i := strings.LastIndex(path, ".")
	return i > 0 && fields[path[:i]] != "object"
}
