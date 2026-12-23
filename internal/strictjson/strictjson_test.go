package strictjson

import (
	"strings"
	"testing"
)

func TestUnmarshal(t *testing.T) {
	var v map[string]any
	if err := Unmarshal([]byte(` {"a": 9007199254740993, "b": [{"a": 1}, {"a": 2}]} `), &v); err != nil || v["a"] == nil {
		t.Fatalf("%v %v", v, err)
	}
	for _, text := range []string{strings.Repeat("[", 1<<20), strings.Repeat("[", 1<<20) + strings.Repeat("]", 1<<20), ``, `{`, `{"a":1} {}`, `{"a":1,"a":2}`, `{"b":[{"a":1,"a":1}]}`, `{"a":1]`, `{"a":1} x`} {
		if err := Unmarshal([]byte(text), &v); err == nil {
			t.Errorf("%.40s: accepted", text)
		}
	}
}

func TestObjectKeepsWhatItDoesNotChange(t *testing.T) {
	o, err := ParseObject([]byte(`{"z": 1.50, "a": {"big": 9007199254740993, "html": "<&>"}, "m": null}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Set("a2", []int{}); err != nil {
		t.Fatal(err)
	}
	if err := o.Set("m", map[string]string{"k": "<b>"}); err != nil {
		t.Fatal(err)
	}
	got, err := o.Text()
	want := "{\n  \"z\": 1.50,\n  \"a\": {\n    \"big\": 9007199254740993,\n    \"html\": \"<&>\"\n  },\n  \"m\": {\n    \"k\": \"<b>\"\n  },\n  \"a2\": []\n}\n"
	if err != nil || string(got) != want {
		t.Errorf("%v\n%s\nwant\n%s", err, got, want)
	}
	for _, text := range []string{`null`, `[]`, `1`, ``} {
		if _, err := ParseObject([]byte(text)); err == nil {
			t.Errorf("%q: read as an object", text)
		}
	}
}
