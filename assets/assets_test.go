package assets

import (
	"bytes"
	"encoding/xml"
	"strings"
	"testing"
)

// The application asks for these by name; a typo would only show as a
// missing picture.
func TestEmbeddedDrawings(t *testing.T) {
	for _, name := range []string{
		"icons/pudim-app-icon.svg",
		"icons/pudim-app-icon-outline.svg",
		"branding/pudim-splash.svg",
		"branding/pudim-mascot.svg",
		"branding/pudim-wordmark.svg",
	} {
		data := Read(name)
		if len(data) == 0 {
			t.Errorf("%s is not embedded", name)
			continue
		}
		dec := xml.NewDecoder(bytes.NewReader(data))
		for {
			if _, err := dec.Token(); err != nil {
				if err.Error() != "EOF" {
					t.Errorf("%s is not well-formed: %v", name, err)
				}
				break
			}
		}
	}
	if len(Read("branding/tibras-negative.png")) == 0 {
		t.Error("the TIBRAS signature is not embedded")
	}
}

// The splash is a template: the application replaces these.
func TestSplashPlaceholders(t *testing.T) {
	splash := string(Read("branding/pudim-splash.svg"))
	for _, want := range []string{"{tagline}", "{workspace}", "{version}", "{license}",
		`xlink:href="pudim-mascot.svg"`, `xlink:href="tibras-negative.png"`} {
		if !strings.Contains(splash, want) {
			t.Errorf("the splash has no %s", want)
		}
	}
}
