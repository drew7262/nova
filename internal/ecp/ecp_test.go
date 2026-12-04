package ecp

import (
	"encoding/xml"
	"testing"
)

func TestIsHome(t *testing.T) {
	cases := []struct {
		xml  string
		home bool
	}{
		{`<active-app><app id="native-ui" type="appl" version="1.0.1" ui-location="home">Native UI</app></active-app>`, true},
		{`<active-app><app id="562859" type="home" version="26.40.12" ui-location="home">Roku Dynamic Menu</app></active-app>`, true},
		{`<active-app><app>Roku</app></active-app>`, true},
		{`<active-app><app id="dev" type="appl" version="0.1.0" ui-location="dev">Nova</app></active-app>`, false},
		{`<active-app><app id="tvinput.hdmi1" type="tvin" version="1.0.0" ui-location="tvinput.hdmi1">Xbox</app></active-app>`, false},
		{`<active-app><app id="12" type="appl" version="1.0">Netflix</app><screensaver id="dev" type="ssvr">Nova</screensaver></active-app>`, false},
	}
	for _, c := range cases {
		var a ActiveApp
		if err := xml.Unmarshal([]byte(c.xml), &a); err != nil {
			t.Fatal(err)
		}
		if got := a.IsHome(); got != c.home {
			t.Errorf("IsHome(%s) = %v, want %v", c.xml, got, c.home)
		}
	}
}

func TestValidInputAndKey(t *testing.T) {
	if !ValidInput("tvinput.hdmi1") || ValidInput("tvinput.nope") {
		t.Error("ValidInput")
	}
	if !ValidKey("VolumeUp") || !ValidKey("Lit_a") || ValidKey("Explode") {
		t.Error("ValidKey")
	}
}
