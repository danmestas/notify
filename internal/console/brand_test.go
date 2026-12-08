package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestBrand_LogoAndWordmark pins notify's brand mark to the official Notify
// SVG icon plus proportional "Notify" wordmark across sidebar and login, and
// ensures the retired protocol wordmark ("noti.fy://") and solid dot stay gone.
func TestBrand_LogoAndWordmark(t *testing.T) {
	tc := newTestConsole(t)
	cookie, _ := tc.login(t)

	req := httptest.NewRequest(http.MethodGet, "/console/", nil)
	req.AddCookie(cookie)
	rr := httptest.NewRecorder()
	tc.h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/: status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()

	for _, want := range []string{
		assetURL("favicon.svg"),
		`class="console-brand-logo"`,
		`<span class="console-brand-name">Notify</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("brand markup missing %q", want)
		}
	}
	for _, banned := range []string{`class="console-mark"`, `noti<span class="console-name-accent">.fy</span>`} {
		if strings.Contains(body, banned) {
			t.Errorf("sidebar still renders retired mark %q", banned)
		}
	}
}

// TestBrand_LoginPageMatchesSidebar keeps the two brand sites from drifting.
func TestBrand_LoginPageMatchesSidebar(t *testing.T) {
	tc := newTestConsole(t)

	rr := httptest.NewRecorder()
	tc.h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/console/login", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/login: status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()

	for _, want := range []string{
		assetURL("favicon.svg"),
		`class="console-brand-logo"`,
		`<span class="console-brand-name">Notify</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("login page missing %q", want)
		}
	}
	if strings.Contains(body, `class="console-mark"`) {
		t.Error("login page still renders the retired dot (.console-mark)")
	}
}

// TestBrand_FontsAreSelfHostedFingerprinted guards the console's standing rule
// that the browser makes zero outbound requests at runtime: IBM Plex Sans and
// IBM Plex Mono are served via local fingerprinted woff2 URLs declared in the
// document head, never fetched from Google Fonts or another third-party host.
func TestBrand_FontsAreSelfHostedFingerprinted(t *testing.T) {
	tc := newTestConsole(t)

	rr := httptest.NewRecorder()
	tc.h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/console/login", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/login: status = %d, want 200", rr.Code)
	}
	body := rr.Body.String()

	for _, want := range []string{
		`font-family:"IBM Plex Sans"`,
		`font-family:"IBM Plex Mono"`,
		assetURL("ibm-plex-sans-400.woff2"),
		assetURL("ibm-plex-mono-400.woff2"),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("login head missing self-hosted font declaration %q", want)
		}
	}
	for _, banned := range []string{"fonts.googleapis.com", "fonts.gstatic.com"} {
		if strings.Contains(body, banned) {
			t.Errorf("login page references external font host %q", banned)
		}
	}

	cssRR := httptest.NewRecorder()
	tc.h.ServeHTTP(cssRR, httptest.NewRequest(http.MethodGet, assetURL("app.css"), nil))
	if cssRR.Code != http.StatusOK {
		t.Fatalf("GET app.css: status = %d, want 200", cssRR.Code)
	}
	css := cssRR.Body.String()
	for _, banned := range []string{"fonts.googleapis.com", "fonts.gstatic.com", "IoskeleyMono"} {
		if strings.Contains(css, banned) {
			t.Errorf("app.css contains retired/external font reference %q", banned)
		}
	}
}

// TestAppCSS_ServedGzippedWithPlainFallback pins the compression contract for
// app.css: browsers advertising gzip get a smaller gzipped body, while plain
// clients still receive readable CSS.
func TestAppCSS_ServedGzippedWithPlainFallback(t *testing.T) {
	tc := newTestConsole(t)
	url := assetURL("app.css")

	gzReq := httptest.NewRequest(http.MethodGet, url, nil)
	gzReq.Header.Set("Accept-Encoding", "gzip")
	gzRR := httptest.NewRecorder()
	tc.h.ServeHTTP(gzRR, gzReq)
	if gzRR.Code != http.StatusOK {
		t.Fatalf("gzip request: status = %d, want 200", gzRR.Code)
	}
	if enc := gzRR.Header().Get("Content-Encoding"); enc != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", enc)
	}
	if v := gzRR.Header().Get("Vary"); !strings.Contains(v, "Accept-Encoding") {
		t.Errorf("Vary = %q, want it to include Accept-Encoding", v)
	}

	plainRR := httptest.NewRecorder()
	tc.h.ServeHTTP(plainRR, httptest.NewRequest(http.MethodGet, url, nil))
	if plainRR.Code != http.StatusOK {
		t.Fatalf("plain request: status = %d, want 200", plainRR.Code)
	}
	if enc := plainRR.Header().Get("Content-Encoding"); enc != "" {
		t.Fatalf("no-gzip client got Content-Encoding %q; body would be unreadable", enc)
	}
	if !strings.Contains(plainRR.Body.String(), "IBM Plex Sans") {
		t.Error("plain fallback body is not readable CSS")
	}

	gzLen, plainLen := gzRR.Body.Len(), plainRR.Body.Len()
	if gzLen >= plainLen {
		t.Fatalf("gzip did not shrink app.css: %d >= %d", gzLen, plainLen)
	}
	t.Logf("app.css: %d bytes plain -> %d gzipped (%.0f%% saved)",
		plainLen, gzLen, 100*(1-float64(gzLen)/float64(plainLen)))
}
