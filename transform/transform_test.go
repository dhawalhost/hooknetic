package transform

import "testing"

func TestApply(t *testing.T) {
	body := []byte(`{"type":"order.paid","data":{"id":42,"big":12345678901234567890,"name":"A \"q\" <b>","tags":["x","y"],"ok":true,"none":null}}`)
	for tpl, want := range map[string]string{
		`{"text":"Order {{data.id}} by {{ data.name }}"}`:         `{"text":"Order 42 by A \"q\" <b>"}`,
		`{"n":"{{data.id}}","b":"{{data.big}}"}`:                  `{"b":12345678901234567890,"n":42}`,
		`["{{data.tags.1}}","{{data.tags}}","{{data.ok}}"]`:       `["y",["x","y"],true]`,
		`{"m":"{{nope.x}}","t":"[{{nope}}]","z":"{{data.none}}"}`: `{"m":null,"t":"[]","z":null}`,
		`{"lit":"{{"}`: `{"lit":"{{"}`,
	} {
		got, err := Apply(tpl, body)
		if err != nil || string(got) != want {
			t.Errorf("%s\n got %s (%v)\nwant %s", tpl, got, err, want)
		}
	}
	// A value that looks like a slot must not be expanded again.
	if got, _ := Apply(`"{{a}}"`, []byte(`{"a":"{{b}}","b":"secret"}`)); string(got) != `"{{b}}"` {
		t.Errorf("expanded twice: %s", got)
	}
	if Check(`{"a":}`) == nil || Check(`{} {}`) == nil {
		t.Error("accepted a broken template")
	}
	if _, err := Apply(`{}`, []byte("not json")); err == nil {
		t.Error("accepted a payload that isn't JSON")
	}
}
