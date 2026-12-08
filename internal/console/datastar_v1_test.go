package console

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestTemplates_DatastarV1Syntax guards against Datastar v0 attributes and
// double-quoted jsEscape calls silently creeping back into console templates.
// Vendored datastar.js.gz is v1.0.2, where data-on-load, data-store,
// data-on-focus, data-on:load (on non-loadable elements like <div>), and
// data-on:click.stop are no-ops or broken.
func TestTemplates_DatastarV1Syntax(t *testing.T) {
	bannedPatterns := []struct {
		name string
		re   *regexp.Regexp
	}{
		{"removed data-on-load (use data-init)", regexp.MustCompile(`\bdata-on-load=`)},
		{"removed data-store (use data-signals)", regexp.MustCompile(`\bdata-store=`)},
		{"removed data-on-focus (use data-on:focus)", regexp.MustCompile(`\bdata-on-focus=`)},
		{"non-firing data-on:load (use data-init)", regexp.MustCompile(`\bdata-on:load=`)},
		{"unsupported data-on:click.stop (use evt.stopPropagation())", regexp.MustCompile(`\bdata-on:click\.stop=`)},
		{"double-quoted jsEscape (jsEscape already emits quotes)", regexp.MustCompile(`'\{\{[^}]*\|\s*jsEscape\}\}'`)},
	}

	err := filepath.WalkDir("templates", func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return walkErr
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		// Strip Go template comments so doc explanations don't false-positive.
		cleaned := regexp.MustCompile(`(?s)\{\{/\*.*?\*/\}\}`).ReplaceAllString(string(raw), "")
		for _, p := range bannedPatterns {
			if m := p.re.FindString(cleaned); m != "" {
				t.Errorf("%s contains %s: %q", path, p.name, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}
