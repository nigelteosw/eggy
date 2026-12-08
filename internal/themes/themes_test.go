package themes

import "testing"

func TestTheEmbeddedFileIsWellFormed(t *testing.T) {
	if _, err := parse(raw); err != nil {
		t.Fatal(err)
	}
	if All()[0].Name != "eggshell" {
		t.Fatalf("default = %q, want eggshell", All()[0].Name)
	}
}

func TestParseRefusesAThemeThatSetsAnUnknownToken(t *testing.T) {
	data := []byte(`[{"name":"a","label":"A","light":{"x":"1% 0 0"},"dark":{"x":"1% 0 0"}},{"name":"b","label":"B","dark":{"y":"1% 0 0"}}]`)
	if _, err := parse(data); err == nil {
		t.Fatal("expected refusal")
	}
}

// The scheme names are written here once; config's appearance setting and
// each account's own choice both check against this.
func TestValidSchemeAcceptsExactlyTheThreeSchemes(t *testing.T) {
	for _, name := range []string{SchemeSystem, SchemeLight, SchemeDark} {
		if !ValidScheme(name) {
			t.Errorf("ValidScheme(%q) = false", name)
		}
	}
	for _, name := range []string{"", "Dark", "charcoal", "custom"} {
		if ValidScheme(name) {
			t.Errorf("ValidScheme(%q) = true", name)
		}
	}
}
