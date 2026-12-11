package apiclient

import "testing"

func TestKind(t *testing.T) {
	cases := []struct{ ct, body, want string }{
		{"application/json", `{}`, KindJSON},
		{"application/problem+json", `{}`, KindJSON},
		{"text/plain", ` {"a":1}`, KindJSON},
		{"text/plain", `{not json`, KindText},
		{"", `hello`, KindText},
		{"application/xml", `<a/>`, KindXML},
		{"application/soap+xml", `<a/>`, KindXML},
		{"image/svg+xml", `<svg/>`, KindImage},
		{"image/png", "\x89PNG", KindImage},
		{"text/html", `<p>`, KindHTML},
		{"application/octet-stream", "\xff\xfe\x00", KindBinary},
	}
	for _, c := range cases {
		if got := Kind(c.ct, []byte(c.body)); got != c.want {
			t.Errorf("Kind(%q, %q) = %s, want %s", c.ct, c.body, got, c.want)
		}
	}
}

func TestPretty(t *testing.T) {
	// Key order and number spelling are the server's.
	got, ok := Pretty(KindJSON, []byte(`{"b":1.50,"a":[1,{"c":null}]}`))
	want := "{\n  \"b\": 1.50,\n  \"a\": [\n    1,\n    {\n      \"c\": null\n    }\n  ]\n}"
	if !ok || got != want {
		t.Errorf("json:\n%s", got)
	}
	if _, ok := Pretty(KindJSON, []byte(`{"a":`)); ok {
		t.Error("broken JSON was laid out")
	}

	got, ok = Pretty(KindXML, []byte(`<?xml version="1.0"?><r a="x>y"><!-- c --><e>text</e><e/><f></f><g><h>1</h></g><![CDATA[<raw>]]></r>`))
	want = `<?xml version="1.0"?>
<r a="x>y">
  <!-- c -->
  <e>text</e>
  <e/>
  <f></f>
  <g>
    <h>1</h>
  </g>
  <![CDATA[<raw>]]>
</r>
`
	if !ok || got != want {
		t.Errorf("xml:\n%s", got)
	}
	for _, bad := range []string{`<a><b></a`, `</a>`, `<a>`, ``} {
		if _, ok := Pretty(KindXML, []byte(bad)); ok {
			t.Errorf("%q was laid out", bad)
		}
	}
	if _, ok := Pretty(KindText, []byte("x")); ok {
		t.Error("plain text was laid out")
	}
}
