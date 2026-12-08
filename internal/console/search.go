package console

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/danmestas/notify/internal/domain"
)

// cmdkResult is one selectable destination inside the Cmd+K command palette.
type cmdkResult struct {
	Label    string
	Sub      string
	Href     string
	Category string
}

// cmdkGroup groups command-palette hits under a short section heading.
type cmdkGroup struct {
	Title string
	Items []cmdkResult
}

// cmdkResultsView is the #cmdk-results fragment binding.
type cmdkResultsView struct {
	Query  string
	Groups []cmdkGroup
	Empty  bool
}

type consolePageIndex struct {
	Label    string
	Href     string
	Keywords string
}

// consoleQuickPages lists every console view reachable from Cmd+K so an
// operator can jump directly to any sub-tab (e.g. "domains", "webhooks",
// "analytics", "api keys") from anywhere in the console.
var consoleQuickPages = []consolePageIndex{
	{Label: "Dashboard", Href: "/console/", Keywords: "overview home health kpi delivery"},
	{Label: "Analytics", Href: "/console/analytics", Keywords: "charts metrics trends reports overview"},
	{Label: "Workflows", Href: "/console/workflows", Keywords: "templates notifications triggers"},
	{Label: "Build with AI", Href: "/console/workflows/ai", Keywords: "copilot generator workflow"},
	{Label: "Activity", Href: "/console/activity", Keywords: "logs runs feed deliveries dlq"},
	{Label: "Subscribers", Href: "/console/subscribers", Keywords: "audience users recipients"},
	{Label: "Topics", Href: "/console/topics", Keywords: "audience broadcasts groups"},
	{Label: "Contexts", Href: "/console/contexts", Keywords: "audience tenants scopes"},
	{Label: "Layouts", Href: "/console/layouts", Keywords: "content email wrapper html"},
	{Label: "Translations", Href: "/console/translations", Keywords: "content i18n locales languages"},
	{Label: "Variables", Href: "/console/variables", Keywords: "content env vars secrets"},
	{Label: "Integrations", Href: "/console/integrations", Keywords: "channels providers email sms push chat resend"},
	{Label: "Domains", Href: "/console/domains", Keywords: "channels dns inbound email mx"},
	{Label: "Inbound Email", Href: "/console/inbound-email", Keywords: "channels threads replies smtp"},
	{Label: "Stream Sources", Href: "/console/stream-sources", Keywords: "channels ingest webhook push"},
	{Label: "Webhooks", Href: "/console/webhooks", Keywords: "channels outbound events callbacks"},
	{Label: "Agents", Href: "/console/agents", Keywords: "mesh bridge ai bots"},
	{Label: "Conversations", Href: "/console/conversations", Keywords: "agents chat threads inbox"},
	{Label: "Chat Inbound", Href: "/console/chat", Keywords: "agents telegram discord mastodon bluesky"},
	{Label: "A2A Client Keys", Href: "/console/a2a-keys", Keywords: "agents tokens auth keys"},
	{Label: "API Keys", Href: "/console/settings/api-keys", Keywords: "settings secret credentials token"},
	{Label: "Environments", Href: "/console/settings/environments", Keywords: "settings production staging dev"},
}

// defaultCmdkView builds the initial quick-jump list rendered inside the
// Cmd+K palette before the user types a query.
func defaultCmdkView() cmdkResultsView {
	quick := []cmdkResult{
		{Label: "Dashboard", Sub: "Delivery health & recent activity", Href: "/console/", Category: "Page"},
		{Label: "Workflows", Sub: "Create and manage workflows", Href: "/console/workflows", Category: "Page"},
		{Label: "Activity", Sub: "Delivery feed & run traces", Href: "/console/activity", Category: "Page"},
		{Label: "Subscribers", Sub: "Audience directory & preferences", Href: "/console/subscribers", Category: "Page"},
		{Label: "Integrations", Sub: "Provider credentials & channels", Href: "/console/integrations", Category: "Page"},
		{Label: "Analytics", Sub: "Delivery trends & metrics", Href: "/console/analytics", Category: "Page"},
		{Label: "API Keys", Sub: "Environment credentials & API URL", Href: "/console/settings/api-keys", Category: "Page"},
	}
	return cmdkResultsView{
		Groups: []cmdkGroup{{Title: "Jump to", Items: quick}},
	}
}

// serveFragmentSearch answers GET /console/api/fragments/search with a
// Datastar PatchElements SSE event updating #cmdk-results.
func (c *Console) serveFragmentSearch(w http.ResponseWriter, r *http.Request) {
	if w == nil {
		panic("serveFragmentSearch: w is nil")
	}
	if r == nil {
		panic("serveFragmentSearch: r is nil")
	}
	scope, ok := domain.ScopeFromContext(r.Context())
	if !ok {
		panic("serveFragmentSearch: no scope in context (route not behind sessionMiddleware)")
	}

	params := mergeFragmentParams(r, "cmdkQuery")
	rawQ := r.URL.Query().Get("q")
	if rawQ == "" {
		if vs := params["q"]; len(vs) > 0 {
			rawQ = vs[0]
		}
	}
	if rawQ == "" {
		if vs := params["cmdkQuery"]; len(vs) > 0 {
			rawQ = vs[0]
		}
	}
	q := strings.TrimSpace(rawQ)

	view := c.buildSearchResults(r, scope, q)
	html, err := renderFragment(c.ts.base, "cmdk-results", view)
	if err != nil {
		c.deps.Logger.Error("console: render cmdk-results", "err", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	c.patchHTML(w, r, html)
}

func (c *Console) buildSearchResults(r *http.Request, scope domain.Scope, q string) cmdkResultsView {
	if q == "" {
		return defaultCmdkView()
	}
	needle := strings.ToLower(q)
	var groups []cmdkGroup

	// 1. Workflows
	if c.deps.Authoring != nil {
		if wfs, err := c.deps.Authoring.List(r.Context(), scope); err == nil {
			var items []cmdkResult
			for _, wf := range wfs {
				if strings.Contains(strings.ToLower(wf.Name), needle) ||
					strings.Contains(strings.ToLower(wf.TriggerIdentifier), needle) {
					items = append(items, cmdkResult{
						Label:    wf.Name,
						Sub:      wf.TriggerIdentifier,
						Href:     "/console/workflows/" + url.PathEscape(wf.TriggerIdentifier),
						Category: "Workflow",
					})
					if len(items) >= 6 {
						break
					}
				}
			}
			if len(items) > 0 {
				groups = append(groups, cmdkGroup{Title: "Workflows", Items: items})
			}
		}
	}

	// 2. Subscribers
	if c.deps.Audience != nil {
		if page, err := c.deps.Audience.ListSubscribers(r.Context(), scope, "", 100); err == nil {
			var items []cmdkResult
			for _, sub := range page.Items {
				fullName := strings.TrimSpace(sub.FirstName + " " + sub.LastName)
				if strings.Contains(strings.ToLower(sub.SubscriberID), needle) ||
					strings.Contains(strings.ToLower(sub.Email), needle) ||
					strings.Contains(strings.ToLower(fullName), needle) {
					label := fullName
					if label == "" {
						label = sub.SubscriberID
					}
					subText := sub.Email
					if subText == "" {
						subText = sub.SubscriberID
					}
					items = append(items, cmdkResult{
						Label:    label,
						Sub:      subText,
						Href:     "/console/subscribers/" + url.PathEscape(sub.ID),
						Category: "Subscriber",
					})
					if len(items) >= 6 {
						break
					}
				}
			}
			if len(items) > 0 {
				groups = append(groups, cmdkGroup{Title: "Subscribers", Items: items})
			}
		}
	}

	// 3. Integrations
	if c.deps.Integrations != nil {
		if ints, err := c.deps.Integrations.List(r.Context(), scope); err == nil {
			var items []cmdkResult
			for _, in := range ints {
				label := providerLabel(in.ProviderID)
				if strings.Contains(strings.ToLower(in.Identifier), needle) ||
					strings.Contains(strings.ToLower(label), needle) ||
					strings.Contains(strings.ToLower(in.Channel), needle) {
					items = append(items, cmdkResult{
						Label:    label + " · " + in.Identifier,
						Sub:      in.Channel,
						Href:     "/console/integrations/" + url.PathEscape(in.ID),
						Category: "Integration",
					})
					if len(items) >= 5 {
						break
					}
				}
			}
			if len(items) > 0 {
				groups = append(groups, cmdkGroup{Title: "Integrations", Items: items})
			}
		}
	}

	// 4. Agents
	if c.deps.Agents != nil {
		if ags, err := c.deps.Agents.Agents().List(r.Context(), scope); err == nil {
			var items []cmdkResult
			for _, ag := range ags {
				if strings.Contains(strings.ToLower(ag.Name), needle) ||
					strings.Contains(strings.ToLower(ag.Identifier), needle) {
					items = append(items, cmdkResult{
						Label:    ag.Name,
						Sub:      ag.Identifier,
						Href:     "/console/agents/" + url.PathEscape(ag.Identifier),
						Category: "Agent",
					})
					if len(items) >= 5 {
						break
					}
				}
			}
			if len(items) > 0 {
				groups = append(groups, cmdkGroup{Title: "Agents", Items: items})
			}
		}
	}

	// 5. Pages
	var pages []cmdkResult
	for _, p := range consoleQuickPages {
		if strings.Contains(strings.ToLower(p.Label), needle) ||
			strings.Contains(strings.ToLower(p.Keywords), needle) {
			pages = append(pages, cmdkResult{
				Label:    p.Label,
				Sub:      p.Href,
				Href:     p.Href,
				Category: "Page",
			})
			if len(pages) >= 6 {
				break
			}
		}
	}
	if len(pages) > 0 {
		groups = append(groups, cmdkGroup{Title: "Pages", Items: pages})
	}

	return cmdkResultsView{
		Query:  q,
		Groups: groups,
		Empty:  len(groups) == 0,
	}
}
