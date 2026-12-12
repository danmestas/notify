package console

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/danmestas/notify/internal/delivery"
	"github.com/danmestas/notify/internal/domain"
	"github.com/danmestas/notify/internal/version"
)

// layout.go owns the base layout render: the template tree, the nav IA,
// the pageData every full page binds, and the shared partial types
// (page header tiles, empty state, action button). Page files add their
// own `content` overlay; partials are reachable from every tree.

// templateSet bundles the parsed templates (dagnats handler.go idiom).
// base owns layout + login + every shared partial (no `content`
// definition); pageTemplates[name] is a clone of base with one page's
// `content` overlay parsed in — the trick that lets each page own its
// own `content` template without colliding. Fragment endpoints reuse
// base so they can render any partial by name.
type templateSet struct {
	base          *template.Template
	pageTemplates map[string]*template.Template
}

// pageContentFiles maps a section key to the HTML file owning that
// section's `{{define "content"}}`. Adding a page is: add a file, add an
// entry here, add the nav entry (if any) to navGroups.
var pageContentFiles = map[string]string{
	"dashboard":         "templates/dashboard.html",
	"analytics":         "templates/analytics.html",
	"activity":          "templates/activity.html",
	"not-found":         "templates/not_found.html",
	"error":             "templates/error.html",
	"workflows":         "templates/workflows.html",
	"workflows-ai":      "templates/workflows_ai.html",
	"workflow-detail":   "templates/workflow_detail.html",
	"workflow-test":     "templates/workflow_test.html",
	"workflow-activity": "templates/workflow_activity.html",
	"integrations":      "templates/integrations.html",
	"stream-sources":    "templates/stream_sources.html",
	"a2a-keys":          "templates/a2a_client_keys.html",
	"subscribers":       "templates/subscribers.html",
	"subscriber-detail": "templates/subscriber_detail.html",
	"topics":            "templates/topics.html",
	"topic-detail":      "templates/topic_detail.html",
	"webhooks":          "templates/webhooks.html",
	// W4-V1/V2: variables CRUD.
	"variables":       "templates/variables.html",
	"variable-detail": "templates/variable_detail.html",
	// W4: contexts CRUD.
	"contexts":       "templates/contexts.html",
	"context-detail": "templates/context_detail.html",
	// W4-L1: layouts list + editor.
	"layouts":       "templates/layouts.html",
	"layout-editor": "templates/layout_editor.html",
	// W4-L2: translations list + locale editor + settings.
	"translations":         "templates/translations.html",
	"translation-editor":   "templates/translation_editor.html",
	"translation-settings": "templates/translation_settings.html",
	// W4-D: inbound domains.
	"domains":       "templates/domains.html",
	"domain-detail": "templates/domain_detail.html",
	// W3: agents CRUD + conversation console.
	"agents":             "templates/agents.html",
	"agent-detail":       "templates/agent_detail.html",
	"agent-conversation": "templates/agent_conversation.html",
	// W4-A5: global conversations list.
	"conversations": "templates/conversations.html",
	// #106: read-only chat inbound status.
	"chat": "templates/chat.html",
	// Inbound email: read-only config + received-thread activity log.
	"inbound-email": "templates/inbound_email.html",
	// W4-E1/E2: environments + API keys.
	"environments": "templates/environments.html",
	"api-keys":     "templates/api_keys.html",
}

// loadTemplates builds the base tree and the per-page clones. Template
// funcs needing Console state (runURL) are bound later in New; the
// parse-time funcMap carries only stateless helpers.
func loadTemplates() (*templateSet, error) {
	base := template.New("console").Funcs(staticFuncMap())
	base, err := base.ParseFS(
		templatesFS,
		"templates/layout.html",
		"templates/login.html",
		"templates/partials/*.html",
	)
	if err != nil {
		return nil, fmt.Errorf("parse base templates: %w", err)
	}
	if base.Lookup("layout") == nil {
		return nil, fmt.Errorf("template tree missing `layout` template")
	}
	pages := make(map[string]*template.Template, len(pageContentFiles))
	for section, file := range pageContentFiles {
		clone, err := base.Clone()
		if err != nil {
			return nil, fmt.Errorf("clone base for %s: %w", section, err)
		}
		clone, err = clone.ParseFS(templatesFS, file)
		if err != nil {
			return nil, fmt.Errorf("parse page %s: %w", section, err)
		}
		if clone.Lookup("content") == nil {
			return nil, fmt.Errorf("page %s missing `content` template", section)
		}
		pages[section] = clone
	}
	return &templateSet{base: base, pageTemplates: pages}, nil
}

// staticFuncMap returns the stateless template helpers. Console-bound
// helpers (runURL) are layered on in New via Console.funcMap.
func staticFuncMap() template.FuncMap {
	return template.FuncMap{
		// runURL is overridden in Console.funcMap; this default keeps
		// loadTemplates parseable in isolation (template.Funcs must know
		// every name before Parse).
		"runURL": func(string) string { return "" },
		// href and base are overridden in Console.funcMap with the mount
		// prefix; the stubs only make parse succeed.
		"href": func(p string) string { return p },
		"base": func() string { return "" },
		// partial is overridden in Console.funcMap with the registry-driven
		// dynamic dispatcher; this parse-time stub keeps loadTemplates
		// parseable (every helper name must exist before Parse).
		"partial": func(string, any) (template.HTML, error) { return "", nil },
		// assetURL returns the fingerprinted URL for a logical asset name
		// (e.g. "app.css" → "/console/assets/app.<hash>.css").  Templates
		// use it so the HTML never hard-codes bare asset paths.
		"assetURL": assetURL,
		// fontFaces is overridden in Console.funcMap to emit @font-face rules
		// pointing at the locally-vendored, fingerprinted IBM Plex woff2 assets.
		"fontFaces": func() template.HTML { return "" },
		// providerIcon inlines a provider's vendored brand SVG (our own trusted
		// markup) into the connect-integration drawer's provider rows.
		"providerIcon": providerIcon,
		// uiIcon inlines a vendored line-icon SVG (currentColor stroke) for a
		// UI affordance — close buttons, back/external arrows, empty-state
		// illustrations — replacing the emoji/glyph "icons" the console must
		// never render. Inherits text colour, so it adapts to the theme.
		"uiIcon": uiIcon,
		// uiSelect packs the inputs for the "ui-select" partial — the
		// Basecoat-style searchable combobox that replaces native <select>
		// across the console. Callers pass id/name/signal/options/etc.
		// positionally; the helper derives the per-instance open + filter
		// signals and the auto-searchable flag.
		"uiSelect": newUISelect,
		// uiSelectForm is the form variant: it declares + seeds the value
		// signal itself (last two args: initial value, declare=true), for
		// selects inside a <form> whose signal no ancestor data-signals owns.
		"uiSelectForm": newUISelectForm,
		// uiSelectOptions packs alternating value/label pairs into the
		// []uiSelectOption a uiSelect call ranges over (dict/list idiom).
		"uiSelectOptions": uiSelectOptions,
		// condRemoveExpr builds the per-row condition remove (×) handler: a
		// positional shift that moves later rows up into the vacated slot so the
		// visible rows stay a dense, hole-free block (see workflows.go).
		"condRemoveExpr": condRemoveExpr,
		// subscriberCustomFieldRemoveExpr is condRemoveExpr's sibling for the
		// subscriber custom-fields editor (L10, subscribers.go) -- same
		// positional-shift remove, two per-row signals (key, value) instead of
		// four.
		"subscriberCustomFieldRemoveExpr": subscriberCustomFieldRemoveExpr,
		// actionArgs packs the action-button partial's inputs so callers
		// (templates and Go views alike) bind the one actionButton shape.
		"actionArgs": func(label, href string, readOnly bool) actionButton {
			return actionButton{Label: label, Href: href, ReadOnly: readOnly}
		},
		// skipReasonLabel turns a stored skip reason into operator-facing text.
		// The stored values are stable identifiers; the wording is presentation.
		"skipReasonLabel": skipReasonLabel,
		"channelLabel":    channelLabel,
		"formatTimestamp": formatTimestamp,
		"jsEscape":        jsEscapeStringLiteral,
		"json":            jsonLiteral,
		// not negates a boolean; used in templates that cannot use "if not x"
		// (which is valid Go template syntax but can look ambiguous for readers).
		"not": func(v bool) bool { return !v },
		// list packs a variadic of strings into a slice the workflow editor
		// ranges over to render its per-type "add step" buttons.
		"list": func(items ...string) []string { return items },
		// sub subtracts b from a; the editor's "is this the last step?" guard
		// uses it to hide the move-down button on the final step.
		"sub": func(a, b int) int { return a - b },
		// dict packs alternating key/value pairs into a map so a template can
		// pass several named values into a sub-template (no struct needed).
		"dict": func(pairs ...any) map[string]any {
			m := make(map[string]any, len(pairs)/2)
			for i := 0; i+1 < len(pairs); i += 2 {
				if k, ok := pairs[i].(string); ok {
					m[k] = pairs[i+1]
				}
			}
			return m
		},
		// activityEmptyDetail returns an empty activityDetailView for the
		// initial panel render (no notification selected). The type is
		// defined in activity.go (same package).
		"activityEmptyDetail": func() activityDetailView {
			return activityDetailView{Empty: true}
		},
		// navIcon renders the inline line-SVG glyph for a sidebar entry by
		// key (navEntry.Icon). Unknown keys fall back to a neutral dot so a
		// new nav entry never renders a broken icon.
		"navIcon": navIconSVG,
		// mkDefaultChannels returns the ordered list of known channel names
		// for the subscriber Preferences tab empty-state (W4-S1).
		"mkDefaultChannels": func() []string {
			return []string{"in_app", "email", "sms", "push"}
		},
		// relTime renders a coarse "time ago" label for a timestamp. The
		// workflows list derives the value from the ULID-embedded creation
		// time (workflows carry no created_at column); a zero time renders
		// an em dash rather than a bogus "55 years ago".
		"relTime": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			d := time.Since(t)
			switch {
			case d < time.Hour:
				m := int(d.Minutes())
				if m <= 1 {
					return "just now"
				}
				return fmt.Sprintf("%dm ago", m)
			case d < 24*time.Hour:
				h := int(d.Hours())
				return fmt.Sprintf("%dh ago", h)
			case d < 48*time.Hour:
				return "yesterday"
			case d < 7*24*time.Hour:
				return fmt.Sprintf("%dd ago", int(d.Hours()/24))
			case d < 30*24*time.Hour:
				return fmt.Sprintf("%dw ago", int(d.Hours()/(24*7)))
			default:
				mo := int(d.Hours() / (24 * 30))
				if mo <= 1 {
					return "1mo ago"
				}
				return fmt.Sprintf("%dmo ago", mo)
			}
		},
	}
}

// navIconSVG maps a navEntry.Icon key to a 16x16 stroked line-icon. The
// glyphs are hand-trimmed to match the MagicPath sidebar's feel (Lucide /
// Feather family). currentColor + a shared viewBox keep them inheriting the
// link colour and sizing from .console-nav-icon in app.css.
func navIconSVG(key string) template.HTML {
	const open = `<svg class="console-nav-icon" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">`
	const closeSVG = `</svg>`
	paths := map[string]string{
		"dashboard":      `<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/>`,
		"workflows":      `<circle cx="6" cy="6" r="2"/><circle cx="6" cy="18" r="2"/><circle cx="18" cy="6" r="2"/><path d="M8 6h6a4 4 0 0 1 4 4v0M6 8v8"/>`,
		"activity":       `<path d="M3 12h4l3 8 4-16 3 8h4"/>`,
		"subscribers":    `<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87"/>`,
		"topics":         `<path d="M4 19.5A2.5 2.5 0 0 1 6.5 17H20"/><path d="M6.5 2H20v20H6.5A2.5 2.5 0 0 1 4 19.5v-15A2.5 2.5 0 0 1 6.5 2z"/>`,
		"integrations":   `<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/><path d="M7 14v2a2 2 0 0 0 2 2h2M14 7h2a2 2 0 0 1 2 2v2"/>`,
		"stream-sources": `<path d="M4.9 19.1a10 10 0 0 1 0-14.2"/><path d="M7.8 16.2a6 6 0 0 1 0-8.5"/><circle cx="12" cy="12" r="2"/><path d="M16.2 7.8a6 6 0 0 1 0 8.5"/><path d="M19.1 4.9a10 10 0 0 1 0 14.2"/>`,
		"a2a-keys":       `<circle cx="7.5" cy="15.5" r="4.5"/><path d="M10.7 12.3 21 2M16 7l3 3M14 9l2 2"/>`,
		"webhooks":       `<path d="M18 16.98a4 4 0 1 0-2.5-7.4M6.5 9.5A4 4 0 1 0 9 16.98M12 8v4l3 3"/>`,
		"agents":         `<rect x="4" y="8" width="16" height="12" rx="2"/><path d="M12 2v4M9 13h.01M15 13h.01M2 14h2M20 14h2"/>`,
		"conversations":  `<path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/>`,
		"chat":           `<path d="M14 9a2 2 0 0 1-2 2H6l-4 3V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2z"/><path d="M18 9h2a2 2 0 0 1 2 2v10l-4-3h-6a2 2 0 0 1-2-2"/>`,
		"analytics":      `<path d="M3 3v18h18"/><rect x="7" y="11" width="3" height="6"/><rect x="13" y="7" width="3" height="10"/>`,
		"variables":      `<path d="M4 7V4h16v3M9 20h6M12 4v16"/>`,
		"contexts":       `<path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6M9 13h6M9 17h6"/>`,
		"layouts":        `<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M3 9h18M9 21V9"/>`,
		"translations":   `<path d="M4 5h7M9 3v2c0 4-2 7-5 9M5 9c0 3 3 5 7 5"/><path d="M14 19l3-7 3 7M14.5 17h5"/>`,
		"domains":        `<circle cx="12" cy="12" r="10"/><path d="M2 12h20M12 2a15 15 0 0 1 0 20 15 15 0 0 1 0-20z"/>`,
		"inbound-email":  `<rect x="2" y="4" width="20" height="16" rx="2"/><path d="m2 7 10 6 10-6"/>`,
		"environments":   `<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z"/>`,
		"api-keys":       `<rect x="3" y="11" width="18" height="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/>`,
	}
	p, ok := paths[key]
	if !ok {
		p = `<circle cx="12" cy="12" r="3"/>`
	}
	return template.HTML(open + p + closeSVG) //nolint:gosec // static glyph set, no user input
}

// jsEscapeStringLiteral returns a single-quoted, JS-escaped string literal
// for s, safe to embed inside a double- or single-quoted HTML attribute
// holding a Datastar expression. See the staticFuncMap "jsEscape" comment.
func jsEscapeStringLiteral(s string) template.JS {
	return template.JS("'" + template.JSEscapeString(s) + "'")
}

// jsonLiteral marshals v to a JSON literal as template.JS. On marshal
// failure it returns a JS null literal rather than erroring the render —
// a cosmetic attribute must never 500 the page.
//
// This is the chassis's shared "typed Go value -> Datastar signals object"
// primitive (registered as the "json" template func): build a plain Go value
// — usually a map[string]string with exactly the signal keys to seed, per
// activityFilters.signalsJSON's rationale for what NOT to seed — and marshal
// it here rather than hand-rolling json.Marshal + a fallback in page code.
// Callable directly from Go (as activityFilters.signalsJSON does) or from a
// template via the "json"/"| json" pipe.
func jsonLiteral(v any) template.JS {
	b, err := json.Marshal(v)
	if err != nil {
		return template.JS("null")
	}
	return template.JS(b)
}

// funcMap returns the Console-bound template helpers.
func (c *Console) funcMap() template.FuncMap {
	if c == nil {
		panic("Console.funcMap: c is nil")
	}
	return template.FuncMap{
		"runURL": c.runURL,
		// href prefixes a console-local path with the mount prefix; base is the
		// bare prefix, for templates that splice it ahead of a literal path.
		"href": c.href,
		"base": func() string { return c.deps.BasePath },
		// assetURL layers the mount prefix over the unprefixed manifest URL
		// the routes are registered under.
		"assetURL": func(logical string) string { return c.href(assetURL(logical)) },
		// fontFaces emits the <style> block declaring the vendored IBM Plex
		// Sans and IBM Plex Mono woff2 faces via fingerprinted local URLs.
		"fontFaces": c.fontFacesHTML,
		// partial executes a named template against data and returns its
		// rendered HTML, enabling DYNAMIC dispatch (the editor renders the
		// per-type step fields by the partial name the step-type registry
		// supplies — Go templates cannot take a {{template}} name from a
		// variable, so this helper bridges that). The output is trusted markup
		// from our own template tree, already context-escaped by its own
		// execution, so it is returned as template.HTML (not re-escaped).
		"partial": c.renderPartial,
	}
}

// renderPartial executes the named template in the console template tree
// against data. It backs the "partial" template helper used for registry-driven
// step-editor field dispatch. An unknown name is a programming error (the
// registry and the parsed partial set must agree) and surfaces as an HTML
// comment rather than a panic mid-render.
func (c *Console) renderPartial(name string, data any) (template.HTML, error) {
	if c == nil {
		panic("Console.renderPartial: c is nil")
	}
	if c.ts.base.Lookup(name) == nil {
		return "", fmt.Errorf("partial %q not registered", name)
	}
	var buf bytes.Buffer
	if err := c.ts.base.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("execute partial %q: %w", name, err)
	}
	return template.HTML(buf.String()), nil //nolint:gosec // trusted internal template output
}

// runURL resolves a dagnats run id to its engine-console deep link
// (anchor decision 3: runs/DLQ/metrics stay in the dagnats console;
// notify deep-links via the run_id join). Returns "" when the deep-link
// base (NOTIFY_DAGNATS_CONSOLE_URL) is unset or the id is empty —
// templates branch on truthiness and render plain text instead of a
// dead link. Consumed by the activity feed slice (W1-6); plumbed here.
func (c *Console) runURL(runID string) string {
	if c == nil {
		panic("Console.runURL: c is nil")
	}
	if c.deps.DagnatsConsoleURL == "" || runID == "" {
		return ""
	}
	// PathEscape the id even though dagnats run ids are opaque ULIDs today:
	// the field is DB-stored and GetByRunID is unscoped, so a future writer
	// must not be able to inject a traversal/escape sequence into the URL.
	return c.deps.DagnatsConsoleURL + "/console/runs/" + url.PathEscape(runID)
}

// navEntry is one link in the sidebar nav. Icon is a key into the
// navIcon template helper (inline line-SVG glyphs matching the mockup);
// BadgeKey, when non-empty, selects a live count from pageData.NavCounts
// rendered as a pill on the right of the entry.
type navEntry struct {
	Label    string
	Href     string
	Section  string
	Icon     string
	BadgeKey string
}

// navGroup is one section of the sidebar IA. Label is the small
// uppercase section header (NOTIFY / CHANNELS / AGENTS / SYSTEM in the
// MagicPath mockup). Groups with no entries are not rendered
// (placeholder-free: no link may point at a 404).
type navGroup struct {
	Label   string
	Entries []navEntry
}

// hubTab is one sub-navigation tab inside a multi-view hub (e.g. Audience:
// Subscribers | Topics | Contexts). Active is computed per request against
// the current section (including its detail pages).
type hubTab struct {
	Label  string
	Href   string
	Active bool
}

type hubTabDef struct {
	Label    string
	Href     string
	Sections []string
}

// navGroups is the consolidated 8-hub sidebar IA (2 clean groups: DELIVER and
// CONFIGURE). Secondary views live as contextual sub-tabs inside their parent
// hub while retaining every existing URL.
var navGroups = []navGroup{
	{Label: "DELIVER", Entries: []navEntry{
		{Label: "Overview", Href: "/console/", Section: "overview", Icon: "dashboard"},
		{Label: "Workflows", Href: "/console/workflows", Section: "workflows", Icon: "workflows", BadgeKey: "workflows"},
		{Label: "Activity", Href: "/console/activity", Section: "activity", Icon: "activity"},
		{Label: "Audience", Href: "/console/subscribers", Section: "audience", Icon: "subscribers"},
	}},
	{Label: "CONFIGURE", Entries: []navEntry{
		{Label: "Content", Href: "/console/layouts", Section: "content", Icon: "layouts"},
		{Label: "Channels", Href: "/console/integrations", Section: "channels", Icon: "integrations", BadgeKey: "integrations"},
		{Label: "Agents", Href: "/console/agents", Section: "agents", Icon: "agents", BadgeKey: "agents"},
		{Label: "Settings", Href: "/console/settings/api-keys", Section: "settings", Icon: "api-keys"},
	}},
}

// hubDefinitions maps each hub section key to its contextual sub-tabs.
// Hubs with 1 or 0 tabs render no extra sub-tab bar.
var hubDefinitions = map[string][]hubTabDef{
	"overview": {
		{Label: "Overview", Href: "/console/", Sections: []string{"dashboard"}},
		{Label: "Analytics", Href: "/console/analytics", Sections: []string{"analytics"}},
	},
	"workflows": {
		{Label: "Workflows", Href: "/console/workflows", Sections: []string{"workflows", "workflows-ai", "workflow-detail", "workflow-test", "workflow-activity"}},
	},
	"activity": {
		{Label: "Activity", Href: "/console/activity", Sections: []string{"activity"}},
	},
	"audience": {
		{Label: "Subscribers", Href: "/console/subscribers", Sections: []string{"subscribers", "subscriber-detail"}},
		{Label: "Topics", Href: "/console/topics", Sections: []string{"topics", "topic-detail"}},
		{Label: "Contexts", Href: "/console/contexts", Sections: []string{"contexts", "context-detail"}},
	},
	"content": {
		{Label: "Layouts", Href: "/console/layouts", Sections: []string{"layouts", "layout-editor"}},
		{Label: "Translations", Href: "/console/translations", Sections: []string{"translations", "translation-editor", "translation-settings"}},
		{Label: "Variables", Href: "/console/variables", Sections: []string{"variables", "variable-detail"}},
	},
	"channels": {
		{Label: "Integrations", Href: "/console/integrations", Sections: []string{"integrations"}},
		{Label: "Domains", Href: "/console/domains", Sections: []string{"domains", "domain-detail"}},
		{Label: "Inbound Email", Href: "/console/inbound-email", Sections: []string{"inbound-email"}},
		{Label: "Stream Sources", Href: "/console/stream-sources", Sections: []string{"stream-sources"}},
		{Label: "Webhooks", Href: "/console/webhooks", Sections: []string{"webhooks"}},
	},
	"agents": {
		{Label: "Agents", Href: "/console/agents", Sections: []string{"agents", "agent-detail", "agent-conversation"}},
		{Label: "Conversations", Href: "/console/conversations", Sections: []string{"conversations"}},
		{Label: "Chat Inbound", Href: "/console/chat", Sections: []string{"chat"}},
		{Label: "A2A Keys", Href: "/console/a2a-keys", Sections: []string{"a2a-keys"}},
	},
	"settings": {
		{Label: "API Keys", Href: "/console/settings/api-keys", Sections: []string{"api-keys"}},
		{Label: "Environments", Href: "/console/settings/environments", Sections: []string{"environments"}},
	},
}

// resolveHub returns the owning sidebar hub key and contextual sub-tab strip
// for a rendered page section.
func resolveHub(section string) (string, []hubTab) {
	for hub, defs := range hubDefinitions {
		for _, d := range defs {
			for _, s := range d.Sections {
				if s == section {
					if len(defs) <= 1 {
						return hub, nil
					}
					tabs := make([]hubTab, len(defs))
					for i, td := range defs {
						active := false
						for _, ts := range td.Sections {
							if ts == section {
								active = true
								break
							}
						}
						tabs[i] = hubTab{Label: td.Label, Href: td.Href, Active: active}
					}
					return hub, tabs
				}
			}
		}
	}
	return section, nil
}

// fontFacesHTML returns a <style> tag declaring the locally-vendored IBM Plex
// Sans and IBM Plex Mono woff2 fonts using content-fingerprinted console URLs.
// Emitting it via Go keeps BasePath handling exact and avoids html/template's
// CSS url() sanitizer rejecting dynamic paths.
func (c *Console) fontFacesHTML() template.HTML {
	type face struct {
		family  string
		weight  int
		logical string
	}
	faces := []face{
		{"IBM Plex Sans", 400, "ibm-plex-sans-400.woff2"},
		{"IBM Plex Sans", 500, "ibm-plex-sans-500.woff2"},
		{"IBM Plex Sans", 600, "ibm-plex-sans-600.woff2"},
		{"IBM Plex Mono", 400, "ibm-plex-mono-400.woff2"},
		{"IBM Plex Mono", 500, "ibm-plex-mono-500.woff2"},
	}
	var b bytes.Buffer
	b.WriteString("<style>\n")
	for _, f := range faces {
		fmt.Fprintf(
			&b,
			"@font-face{font-family:%q;font-style:normal;font-weight:%d;font-display:swap;src:url(%q) format(\"woff2\");}\n",
			f.family, f.weight, c.href(assetURL(f.logical)),
		)
	}
	b.WriteString("</style>")
	return template.HTML(b.String()) //nolint:gosec // trusted internal manifest URLs
}

// resolveEnvName looks up the human-readable environment name for scope.
// Falls back to scope.EnvID (or "production" if empty) so chrome never fails
// a page when Environments is unset or returns an error.
func (c *Console) resolveEnvName(ctx context.Context, scope domain.Scope) string {
	if c.deps.Environments != nil && scope.EnvID != "" {
		if env, err := c.deps.Environments.Get(ctx, scope); err == nil && env.Name != "" {
			return env.Name
		}
	}
	if scope.EnvID != "" {
		return scope.EnvID
	}
	return "production"
}

// pageData is what the layout template binds for every full page.
type pageData struct {
	Title        string
	Section      string
	ActiveHub    string   // owning sidebar hub key for Section
	HubTabs      []hubTab // contextual sub-tabs for multi-view hubs
	Nav          []navGroup
	NavCounts    map[string]int // sidebar badge counts keyed by navEntry.BadgeKey
	Scope        domain.Scope
	EnvName      string // human-readable environment name (falls back to Scope.EnvID)
	CSRF         string
	ReadOnly     bool
	Version      string // sidebar footer build label from internal/version
	DagnatsURL   string // sidebar "dagnats console ↗" external link target ("" hides the link target)
	CmdkInitial  cmdkResultsView
	HealthBanner *healthBanner
	Page         any
}

// healthBanner is the environment-wide notice that an integration is
// failing. It names the first failing integration (by id) and links to it.
type healthBanner struct {
	Name    string // "Resend · transactional"
	Href    string // /console/integrations/{id}
	Class   string // error class, may be ""
	Message string // provider's message, may be ""
	More    int    // other failing integrations beyond Name
}

// failingBanner returns the banner for scope, or nil when no active
// integration is failing or health is not wired. Lookups that fail degrade to
// no banner: chrome never fails a page.
func (c *Console) failingBanner(ctx context.Context, scope domain.Scope) *healthBanner {
	if c.deps.IntegrationHealth == nil || c.deps.Integrations == nil {
		return nil
	}
	hs, err := c.deps.IntegrationHealth.List(ctx, scope)
	if err != nil {
		return nil
	}
	failing := map[string]domain.IntegrationHealth{}
	for _, h := range hs {
		if h.State == "failing" {
			failing[h.IntegrationID] = h
		}
	}
	if len(failing) == 0 {
		return nil
	}
	ints, err := c.deps.Integrations.List(ctx, scope)
	if err != nil {
		return nil
	}
	var b *healthBanner
	count := 0
	for _, in := range ints { // ordered; a stale row or inactive integration is skipped
		h, ok := failing[in.ID]
		if !ok || !in.Active {
			continue
		}
		count++
		if b == nil {
			b = &healthBanner{
				Name:    providerLabel(in.ProviderID) + " · " + in.Identifier,
				Href:    "/console/integrations/" + url.PathEscape(in.ID),
				Class:   h.LastErrorClass,
				Message: h.LastErrorMessage,
			}
		}
	}
	if b != nil {
		b.More = count - 1
	}
	return b
}

// navCounts computes the sidebar badge counts (workflows / integrations /
// agents) for scope. Each lookup degrades to 0 on error or a nil service
// so the chrome always renders — a missing count is a blank badge, never
// a failed page. Cheap List calls over the current small datasets; if
// these grow, swap to dedicated COUNT queries.
func (c *Console) navCounts(ctx context.Context, scope domain.Scope) map[string]int {
	counts := map[string]int{}
	if c.deps.Authoring != nil {
		if wfs, err := c.deps.Authoring.List(ctx, scope); err == nil {
			counts["workflows"] = len(wfs)
		}
	}
	if c.deps.Integrations != nil {
		if ints, err := c.deps.Integrations.List(ctx, scope); err == nil {
			counts["integrations"] = len(ints)
		}
	}
	if c.deps.Agents != nil {
		if ags, err := c.deps.Agents.Agents().List(ctx, scope); err == nil {
			counts["agents"] = len(ags)
		}
	}
	return counts
}

// renderPage executes section's page template into the layout and writes
// it with status. Render failures fall back to the plain-text 500 — the
// error page itself rendering is how the operator usually sees failures,
// so the fallback must not recurse.
func (c *Console) renderPage(
	w http.ResponseWriter, r *http.Request,
	status int, section, title string, page any,
) {
	if w == nil {
		panic("renderPage: w is nil")
	}
	if r == nil {
		panic("renderPage: r is nil")
	}
	tmpl, ok := c.ts.pageTemplates[section]
	if !ok {
		panic(fmt.Sprintf("renderPage: unknown section %q", section))
	}
	s, _ := sessionFromContext(r.Context())
	scope, _ := domain.ScopeFromContext(r.Context())
	activeHub, hubTabs := resolveHub(section)
	data := pageData{
		Title:       title,
		Section:     section,
		ActiveHub:   activeHub,
		HubTabs:     hubTabs,
		Nav:         navGroups,
		NavCounts:   c.navCounts(r.Context(), scope),
		Scope:       scope,
		EnvName:     c.resolveEnvName(r.Context(), scope),
		CSRF:        s.CSRF,
		ReadOnly:    c.deps.ReadOnly,
		Version:     version.Version,
		DagnatsURL:  c.deps.DagnatsConsoleURL,
		CmdkInitial: defaultCmdkView(),
		Page:        page,
	}
	data.HealthBanner = c.failingBanner(r.Context(), scope)
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		c.deps.Logger.Error("console: render page", "section", section, "err", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if status == http.StatusNotFound {
		w.Header().Set("X-Robots-Tag", "noindex")
	}
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// notFoundView powers the not-found page template.
type notFoundView struct {
	Path string
}

// serveNotFound renders the layout-wrapped 404 so the operator keeps the
// chrome and a path back to the dashboard.
func (c *Console) serveNotFound(w http.ResponseWriter, r *http.Request) {
	if r == nil {
		panic("serveNotFound: r is nil")
	}
	c.renderPage(w, r, http.StatusNotFound, "not-found", "Not found",
		notFoundView{Path: r.URL.Path})
}

// serveError renders the layout-wrapped 500 page. Handlers call it after
// logging the underlying error; no error detail reaches the browser.
func (c *Console) serveError(w http.ResponseWriter, r *http.Request) {
	if r == nil {
		panic("serveError: r is nil")
	}
	c.renderPage(w, r, http.StatusInternalServerError, "error",
		"Something went wrong", nil)
}

// tileTone is the closed set of tone tokens a KPI tile may carry
// (dagnats page_header.go idiom). Adding a tone means editing this file
// and the CSS — intentional friction that keeps the palette uniform.
type tileTone string

const (
	toneDefault tileTone = "default"
	toneSuccess tileTone = "success"
	toneWarning tileTone = "warning"
	toneDanger  tileTone = "danger"
	toneInfo    tileTone = "info"
)

// Class maps the tone to its CSS class; called from templates.
func (t tileTone) Class() string {
	switch t {
	case toneSuccess:
		return "tile-tone-success"
	case toneWarning:
		return "tile-tone-warning"
	case toneDanger:
		return "tile-tone-danger"
	case toneInfo:
		return "tile-tone-info"
	}
	return "tile-tone-default"
}

// tile is one count cell in a page-header / KPI strip.
// Set HideCount when the tile represents a categorical status badge (such as
// "active" / "inactive") rather than a numeric count.
type tile struct {
	Label     string
	Count     int
	HideCount bool
	Tone      tileTone
	Href      string
	Tooltip   string
}

// pageHeader binds the page-header partial: title row + optional
// subtitle + a strip of count tiles.
type pageHeader struct {
	Title    string
	Subtitle string
	Tiles    []tile
}

// validate enforces the construction-time contract so a typo'd tone
// surfaces in the handler's log next to the page name, not as a
// quietly-default tile.
func (h pageHeader) validate() error {
	if h.Title == "" {
		return fmt.Errorf("page header: title is empty")
	}
	const tilesMax = 16
	if len(h.Tiles) > tilesMax {
		return fmt.Errorf("page header: too many tiles: %d > %d", len(h.Tiles), tilesMax)
	}
	for i, t := range h.Tiles {
		if t.Label == "" {
			return fmt.Errorf("page header: tile %d: label is empty", i)
		}
		if t.Count < 0 {
			return fmt.Errorf("page header: tile %d: count is negative", i)
		}
		switch t.Tone {
		case toneDefault, toneSuccess, toneWarning, toneDanger, toneInfo:
		default:
			return fmt.Errorf("page header: tile %d: unknown tone %q", i, string(t.Tone))
		}
	}
	return nil
}

// emptyState binds the empty-state partial: icon glyph → title →
// description → optional primary action, the shared educational empty
// body every list page renders instead of an empty table.
type emptyState struct {
	Icon          string
	Title         string
	Description   string
	PrimaryAction *emptyStateAction
	ReadOnly      bool
}

// emptyStateAction is the optional CTA below the description.
// Set Href for a navigation link or OnClick for a signal-toggling button;
// OnClick takes precedence when both are set.
type emptyStateAction struct {
	Label   string
	Href    string
	OnClick string // e.g. "$agentNewOpen = true"; renders a <button> instead of <a>
}

// actionButton binds the ReadOnly-aware action-button partial: a
// button-styled link that renders disabled (with an explanatory tooltip)
// when the console is read-only. Later slices wrap their mutation CTAs
// in it so read-only handling stays in one template.
type actionButton struct {
	Label    string
	Href     string
	ReadOnly bool
}

// skipReasonLabel renders a message's skip reason for an operator. Each says
// what happened AND whether anything needs doing, because the whole point of
// recording the reason is that "skipped" alone prompts the wrong action.
func skipReasonLabel(reason string) string {
	switch reason {
	case delivery.SkipReasonCondition:
		return "Skipped: this step's condition did not match."
	case delivery.SkipReasonConditionInvalid:
		return "Skipped: this step's condition could not be evaluated, so the send was blocked. Check the filter."
	case delivery.SkipReasonPreference:
		return "Skipped: the subscriber has this channel turned off, or has no preference and the step is off by default."
	case delivery.SkipReasonNoVerifiedPhone:
		return "Skipped: the subscriber has no verified phone. Only the subscriber can verify one."
	case delivery.SkipReasonNoEmail:
		return "Skipped: the subscriber has no email address."
	case delivery.SkipReasonNoDevice:
		return "Skipped: the subscriber has no push device or topic registered."
	case delivery.SkipReasonNoChannel:
		return "Skipped: the subscriber has no chat address for this provider."
	case "":
		return ""
	default:
		return "Skipped: " + reason
	}
}
