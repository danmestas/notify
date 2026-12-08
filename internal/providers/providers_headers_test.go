package providers

import (
	"strings"
	"testing"
)

func TestSanitizeHeaders(t *testing.T) {
	if got := SanitizeHeaders(nil); got != nil {
		t.Fatalf("SanitizeHeaders(nil) = %v, want nil", got)
	}
	got := SanitizeHeaders(map[string]string{
		"In-Reply-To":  "<thread-1@zeitforge.app>",
		"References":   "<thread-1@zeitforge.app>\r\nBcc: evil@example.com",
		"List-Id":      "<quarry.zeitforge.app>",
		"Empty":        "   ",
		"From":         "spoof@example.com",
		"reply-to":     "spoof@example.com",
		"Bad Name":     "val",
		"Bad:Name":     "val",
		"X-Custom":     "ok\x00value",
		"x-custom":     "duplicate-case",
		"Content-Type": "text/evil",
	})
	if len(got) != 4 {
		t.Fatalf("SanitizeHeaders len = %d (%v), want 4", len(got), got)
	}
	if got["In-Reply-To"] != "<thread-1@zeitforge.app>" {
		t.Errorf("In-Reply-To = %q", got["In-Reply-To"])
	}
	if got["References"] != "<thread-1@zeitforge.app>  Bcc: evil@example.com" {
		t.Errorf("References = %q (CR/LF should fold to space)", got["References"])
	}
	if strings.ContainsAny(got["References"], "\r\n") {
		t.Errorf("References retained CRLF: %q", got["References"])
	}
	if got["List-Id"] != "<quarry.zeitforge.app>" {
		t.Errorf("List-Id = %q", got["List-Id"])
	}
	if got["X-Custom"] != "okvalue" {
		t.Errorf("X-Custom = %q, want okvalue", got["X-Custom"])
	}
}

func TestBuildMIME_CustomHeaders(t *testing.T) {
	mime, _ := BuildMIME(EmailMessage{
		From:    "Quarry <noreply@zeitforge.app>",
		To:      "dan@firestormdataworks.com",
		Subject: "[quarry] Forum post",
		Text:    "hello",
		Headers: map[string]string{
			"List-Id":     "<quarry.zeitforge.app>",
			"In-Reply-To": "<forum-abc@zeitforge.app>",
			"References":  "<forum-abc@zeitforge.app>",
			"From":        "spoof@example.com",
		},
	})
	s := string(mime)
	for _, want := range []string{
		"In-Reply-To: <forum-abc@zeitforge.app>\r\n",
		"List-Id: <quarry.zeitforge.app>\r\n",
		"References: <forum-abc@zeitforge.app>\r\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("MIME missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "spoof@example.com") {
		t.Errorf("reserved From header leaked into MIME:\n%s", s)
	}
}
