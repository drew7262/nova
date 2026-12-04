package rokuinstall

import (
	"strings"
	"testing"
)

func TestDigestHeader(t *testing.T) {
	chal := `Digest realm="rokudev", nonce="abc123", qop="auth", algorithm=MD5`
	h := digestHeader(chal, "rokudev", "1234", "POST", "/plugin_install")
	for _, want := range []string{`username="rokudev"`, `realm="rokudev"`, `nonce="abc123"`, `uri="/plugin_install"`, `qop=auth`, `nc=00000001`, `algorithm=MD5`, `response="`} {
		if !strings.Contains(h, want) {
			t.Errorf("header missing %s: %s", want, h)
		}
	}
}

func TestParseInstallerPage(t *testing.T) {
	page := `<html><script>var params = JSON.parse('{"messages":[{"text":"Application Received: 41205 bytes stored.","text_type":"text","type":"success"},{"text":"Install Failure: Compilation Failed.\\nEcpProbeTask","text_type":"text","type":"error"}],"metadata":{}}');</script></html>`
	r, err := parsePage(page)
	if err != nil || r.OK || !strings.Contains(r.Message, "Compilation Failed") {
		t.Errorf("fail page: %+v %v", r, err)
	}
	ok := `<script>var params = JSON.parse('{"messages":[{"text":"Install Success.","type":"success"}]}');</script>`
	r, _ = parsePage(ok)
	if !r.OK {
		t.Errorf("success page: %+v", r)
	}
	legacy := `<font color="red">Install Success</font>`
	if r, _ = parsePage(legacy); !r.OK {
		t.Errorf("legacy page: %+v", r)
	}
}
