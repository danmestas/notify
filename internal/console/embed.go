// Package console implements the notify operator console: a server-rendered
// Datastar UI mounted at /console on the same :3000 listener as the public
// API. It is one deep module — the only exported surface is New (construct
// from Deps) and Console.Routes (an http.Handler) — everything else
// (sessions, CSRF, fragments, pages) stays internal.
//
// Conventions every later console slice builds on:
//
//   - Pages are full layout renders under /console/*; each page template
//     defines `content` over the shared `layout` tree (dagnats idiom).
//   - Fragment endpoints live under /console/api/fragments/* and return
//     exactly one Datastar PatchElements SSE event swapping a stable
//     element id (the fragment template's outer element carries the id).
//     Filter state arrives as Datastar signals merged with the URL query
//     via mergeFragmentParams — URL params win.
//   - Mutations are POST/PUT/PATCH/DELETE under /console/api/* (and the
//     auth endpoints), CSRF-checked against the session token, and respond
//     with toast-lift JSON ({"toast": "..."}) or PatchElements.
//   - All data access goes through Scope-carrying services (identity,
//     authoring, analytics, ...) in-process. No loopback HTTP, and no
//     console-side queries that bypass Scope.
//   - Deps.ReadOnly is template-enforcement only (disabled buttons +
//     banner); every future mutation handler must also check
//     Deps.ReadOnly server-side before touching state.
//   - Assets are vendored and embedded; the browser makes zero outbound
//     requests at runtime.
//   - Passing a server value into a JS handler: html/template only applies
//     HTML-attribute escaping to a plain {{.Field}} interpolation — it does
//     NOT recognize data-on:*/data-signals as a JS or JSON context, so a
//     quote in the value survives the browser's attribute-decode step and
//     breaks out of the literal (issue #61). Raw interpolation of a
//     non-constant value into data-on:*/data-signals is never acceptable.
//     Two safe primitives cover every case (both in layout.go):
//   - A single JS string value inside an expression (a data-on:click
//     handler argument, a signal assignment): pipe it through the
//     "jsEscape" template func, e.g.
//     data-on:click="doThing({{.ID | jsEscape}})". The web-standard
//     "data-" attribute + $el.dataset route looks simpler but is NOT
//     reliable here — a past bug (see
//     TestFragment_AnalyticsCharts_ChannelToggleQuoteSafe) found
//     $el.dataset unresolved at the time Datastar evaluates the
//     handler, which is why jsEscape is the pattern every page uses.
//   - A whole signals/store object built from a typed Go value (the
//     data-signals attribute itself): marshal it server-side with the
//     "json" template func (or call jsonLiteral directly from Go, as
//     activityFilters.signalsJSON and analyticsSignalsJSON do) and bind
//     the result — a template.JS field — with {{.Signals}}. Never
//     hand-roll "{key:'{{.Field}}'}" in the template.
package console

import "embed"

// assetsFS holds the vendored browser assets. datastar.js.gz is the
// upstream Datastar ES-module bundle (see assets/README.md for the pinned
// version and refresh procedure), served with Content-Encoding: gzip.
// IBM Plex Sans (400/500/600) and IBM Plex Mono (400/500) are vendored as
// fingerprinted woff2 assets so the browser makes zero outbound requests at
// runtime; OFL-IBMPlex.txt is embedded alongside them per the SIL OFL 1.1
// license.
//
//go:embed assets/datastar.js.gz
//go:embed assets/app.css
//go:embed assets/theme.js
//go:embed assets/favicon.png
//go:embed assets/favicon.svg
//go:embed assets/fonts/ibm-plex-sans-latin-400.woff2
//go:embed assets/fonts/ibm-plex-sans-latin-500.woff2
//go:embed assets/fonts/ibm-plex-sans-latin-600.woff2
//go:embed assets/fonts/ibm-plex-mono-latin-400.woff2
//go:embed assets/fonts/ibm-plex-mono-latin-500.woff2
//go:embed assets/fonts/OFL-IBMPlex.txt
var assetsFS embed.FS

// iconFS holds the vendored, single-path brand SVGs for the provider catalog
// (one per providerCatalog ID). They are inlined into the connect-integration
// drawer via the providerIcon template helper. Our own trusted markup — no
// user input — so inlining as template.HTML is safe.
//
//go:embed assets/icons/*.svg
var iconFS embed.FS

// uiIconFS holds the vendored, single-element line-icon SVGs (Lucide-style,
// currentColor stroke) used for UI affordances across the console — close
// buttons, back/external-link arrows, trend indicators, and empty-state
// illustrations. They replace the emoji and typographic-glyph "icons" the
// console must never render (see the uiIcon helper in layout.go). Our own
// trusted markup — no user input — so inlining as template.HTML is safe.
//
//go:embed assets/ui-icons/*.svg
var uiIconFS embed.FS

// templatesFS carries every Go html/template file the console renders.
// The layout and shared partials form the base tree; each page file owns
// one `content` overlay (see loadTemplates in layout.go).
//
// W4-A5: global conversations list.
//
//go:embed templates/layout.html
//go:embed templates/login.html
//go:embed templates/dashboard.html
//go:embed templates/analytics.html
//go:embed templates/activity.html
//go:embed templates/not_found.html
//go:embed templates/error.html
//go:embed templates/workflows.html
//go:embed templates/workflows_ai.html
//go:embed templates/workflow_detail.html
//go:embed templates/workflow_test.html
//go:embed templates/workflow_activity.html
//go:embed templates/partials/ui_select.html
//go:embed templates/partials/page_header.html
//go:embed templates/partials/empty_state.html
//go:embed templates/partials/toast.html
//go:embed templates/partials/cmdk_results.html
//go:embed templates/partials/dashboard_kpis.html
//go:embed templates/partials/workflows_list.html
//go:embed templates/partials/ai_builder_canvas.html
//go:embed templates/partials/ai_copilot_panel.html
//go:embed templates/partials/ai_message.html
//go:embed templates/partials/ai_chip.html
//go:embed templates/partials/workflow_step_editor.html
//go:embed templates/partials/step_preview.html
//go:embed templates/partials/analytics_kpis.html
//go:embed templates/partials/analytics_charts.html
//go:embed templates/partials/activity_tbody.html
//go:embed templates/partials/activity_detail_panel.html
//go:embed templates/partials/activity_row.html
//go:embed templates/partials/workflow_activity_tbody.html
//go:embed templates/partials/workflow_activity_row.html
//go:embed templates/integrations.html
//go:embed templates/partials/integrations_grid.html
//go:embed templates/partials/integration_detail.html
//go:embed templates/partials/integration_provider_form.html
//go:embed templates/stream_sources.html
//go:embed templates/a2a_client_keys.html
//go:embed templates/partials/stream_sources_tbody.html
//go:embed templates/subscribers.html
//go:embed templates/subscriber_detail.html
//go:embed templates/topics.html
//go:embed templates/topic_detail.html
//go:embed templates/partials/subscribers_tbody.html
//go:embed templates/partials/topics_tbody.html
//go:embed templates/partials/subscriber_autocomplete.html
//go:embed templates/partials/subscriber_custom_fields.html
//go:embed templates/webhooks.html
//go:embed templates/partials/webhooks_tbody.html
//go:embed templates/variables.html
//go:embed templates/variable_detail.html
//go:embed templates/partials/variables_tbody.html
//go:embed templates/contexts.html
//go:embed templates/context_detail.html
//go:embed templates/partials/contexts_tbody.html
//go:embed templates/layouts.html
//go:embed templates/layout_editor.html
//go:embed templates/partials/layouts_tbody.html
//go:embed templates/translations.html
//go:embed templates/translation_editor.html
//go:embed templates/translation_settings.html
//go:embed templates/partials/translations_tbody.html
//go:embed templates/domains.html
//go:embed templates/domain_detail.html
//go:embed templates/partials/domains_tbody.html
//go:embed templates/agents.html
//go:embed templates/agent_detail.html
//go:embed templates/agent_conversation.html
//go:embed templates/partials/agents_tbody.html
//go:embed templates/partials/agent_conversations_tbody.html
//go:embed templates/environments.html
//go:embed templates/api_keys.html
//go:embed templates/partials/environments_tbody.html
//go:embed templates/conversations.html
//go:embed templates/partials/global_conversations_tbody.html
//go:embed templates/chat.html
//go:embed templates/inbound_email.html
//go:embed templates/partials/inbound_email_tbody.html
var templatesFS embed.FS
