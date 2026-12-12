package console

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/danmestas/notify/internal/audience"
	"github.com/danmestas/notify/internal/authoring"
	"github.com/danmestas/notify/internal/domain"
)

func TestNav_EightHubConsolidationAndSubTabs(t *testing.T) {
	tc := newTestConsole(t)
	cookie, _ := tc.login(t)

	// 1. Sidebar has exactly 8 top-level hub links across DELIVER + CONFIGURE.
	totalHubs := 0
	for _, g := range navGroups {
		totalHubs += len(g.Entries)
	}
	if totalHubs != 8 {
		t.Fatalf("navGroups has %d entries, want 8 consolidated hubs", totalHubs)
	}

	// 2. Dashboard highlights Overview hub and shows Overview | Analytics sub-tabs.
	rr := tc.get(t, "/console/", cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/ = %d", rr.Code)
	}
	body := rr.Body.String()
	for _, want := range []string{
		`class="console-hub-tabs"`,
		`href="/console/analytics"`,
		`id="cmdk-trigger"`,
		`id="cmdk-overlay"`,
		`id="mobile-nav-toggle"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard layout missing %q", want)
		}
	}

	// 3. Secondary hub page (/console/domains) highlights Channels hub + Domains sub-tab.
	domRR := tc.get(t, "/console/domains", cookie)
	if domRR.Code != http.StatusOK {
		t.Fatalf("GET /console/domains = %d", domRR.Code)
	}
	domBody := domRR.Body.String()
	for _, want := range []string{
		`href="/console/integrations" class="console-nav-link is-active"`,
		`href="/console/domains" class="console-hub-tab is-active"`,
		`href="/console/webhooks"`,
	} {
		if !strings.Contains(domBody, want) {
			t.Errorf("/console/domains missing %q", want)
		}
	}
}

func TestSearchFragment_MatchesWorkflowsSubscribersAndPages(t *testing.T) {
	tc := newTestConsole(t)
	if _, err := tc.deps.Authoring.Create(context.Background(), tc.scope, authoring.WorkflowInput{
		Name:              "Invoice Paid",
		TriggerIdentifier: "invoice-paid",
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	sub := tc.seedSubscriber(t, audience.SubscriberInput{
		SubscriberID: "sub_elena_42",
		FirstName:    "Elena",
		LastName:     "Vance",
		Email:        "elena@acme.test",
	})

	cookie, _ := tc.login(t)

	// Workflow match
	rr := tc.get(t, "/console/api/fragments/search?q=invoice", cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET search?q=invoice = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "Invoice Paid") || !strings.Contains(body, "/console/workflows/invoice-paid") {
		t.Errorf("search did not return seeded workflow; body:\n%s", body)
	}

	// Subscriber match
	subRR := tc.get(t, "/console/api/fragments/search?q=elena", cookie)
	if subRR.Code != http.StatusOK {
		t.Fatalf("GET search?q=elena = %d", subRR.Code)
	}
	subBody := subRR.Body.String()
	if !strings.Contains(subBody, "Elena Vance") || !strings.Contains(subBody, "/console/subscribers/"+sub.ID) {
		t.Errorf("search did not return seeded subscriber; body:\n%s", subBody)
	}

	// Page keyword match
	pageRR := tc.get(t, "/console/api/fragments/search?q=webhooks", cookie)
	if pageRR.Code != http.StatusOK {
		t.Fatalf("GET search?q=webhooks = %d", pageRR.Code)
	}
	if !strings.Contains(pageRR.Body.String(), "/console/webhooks") {
		t.Errorf("search did not match Webhooks page")
	}

	// Workflow match via Datastar signal envelope (what typing in #cmdk-input sends)
	dsRR := tc.get(t, `/console/api/fragments/search?datastar=%7B%22cmdkQuery%22%3A%22invoice%22%7D`, cookie)
	if dsRR.Code != http.StatusOK {
		t.Fatalf("GET search?datastar=invoice = %d", dsRR.Code)
	}
	if !strings.Contains(dsRR.Body.String(), "Invoice Paid") {
		t.Errorf("search via Datastar cmdkQuery signal did not return seeded workflow; body:\n%s", dsRR.Body.String())
	}

	// Unauthenticated request redirects to login
	unauth := tc.get(t, "/console/api/fragments/search?q=invoice", nil)
	if unauth.Code != http.StatusSeeOther {
		t.Errorf("unauthenticated search = %d, want 303", unauth.Code)
	}
}

func TestConsoleDX_LiveControlsAndZeroErrorStates(t *testing.T) {
	tc := newTestConsole(t)
	cookie, _ := tc.login(t)

	// 1. Login page wires immediate submit feedback on #login_submit.
	loginRR := tc.get(t, "/console/login", nil)
	if loginRR.Code != http.StatusOK {
		t.Fatalf("GET /console/login = %d", loginRR.Code)
	}
	loginBody := loginRR.Body.String()
	for _, want := range []string{`id="login_submit"`, `Signing in…`, `aria-busy`} {
		if !strings.Contains(loginBody, want) {
			t.Errorf("login page missing %q", want)
		}
	}

	// 2. Dashboard: single <h1>, env dropdown Escape + outside-click + Manage link,
	//    no red danger card at 0 errors, and "All time" label on summary strip.
	dashRR := tc.get(t, "/console/", cookie)
	if dashRR.Code != http.StatusOK {
		t.Fatalf("GET /console/ = %d", dashRR.Code)
	}
	dashBody := dashRR.Body.String()
	if got := strings.Count(dashBody, "<h1"); got != 1 {
		t.Errorf("dashboard <h1> count = %d, want 1", got)
	}
	if strings.Contains(dashBody, "kpi-card-danger") {
		t.Errorf("dashboard rendered kpi-card-danger when errors == 0")
	}
	for _, want := range []string{
		`data-on:click__outside="$envMenuOpen = false"`,
		`data-on:keydown__window="evt.key === 'Escape' && ($envMenuOpen = false)"`,
		`/console/settings/environments`,
		`All time`,
	} {
		if !strings.Contains(dashBody, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}

	// 3. Analytics: single <h1>, no red danger tile at 0 failed deliveries,
	//    and humanized channel labels (In-app / SMS).
	if err := tc.st.Analytics().Insert(t.Context(), tc.scope, domain.AnalyticsDelivery{
		Channel: "in_app", Status: "sent",
	}); err != nil {
		t.Fatalf("insert in_app: %v", err)
	}
	if err := tc.st.Analytics().Insert(t.Context(), tc.scope, domain.AnalyticsDelivery{
		Channel: "sms", Status: "sent",
	}); err != nil {
		t.Fatalf("insert sms: %v", err)
	}
	anRR := tc.get(t, "/console/analytics", cookie)
	if anRR.Code != http.StatusOK {
		t.Fatalf("GET /console/analytics = %d", anRR.Code)
	}
	anBody := anRR.Body.String()
	if got := strings.Count(anBody, "<h1"); got != 1 {
		t.Errorf("analytics <h1> count = %d, want 1", got)
	}
	if strings.Contains(anBody, `analytics-kpi-card tile-tone-danger`) {
		t.Errorf("analytics rendered tile-tone-danger on Failed Deliveries when failed == 0")
	}
	for _, want := range []string{`In-app`, `SMS`} {
		if !strings.Contains(anBody, want) {
			t.Errorf("analytics missing humanized channel label %q", want)
		}
	}
}

func TestConsoleDX_Wave2StudioActivityAndSubscribers(t *testing.T) {
	// 1. payloadExampleFromSteps extracts sorted {{payload.*}} keys.
	ex := payloadExampleFromSteps([]byte(`[{"controlValues":{"subject":"Hi {{payload.firstName}}","body":"Order {{payload.orderNumber}} for {{payload.bike}}"}}]`))
	for _, want := range []string{`"bike": ""`, `"firstName": ""`, `"orderNumber": ""`} {
		if !strings.Contains(ex, want) {
			t.Errorf("payloadExampleFromSteps missing %q; got:\n%s", want, ex)
		}
	}

	// 2. formatTimestamp produces human-readable UTC.
	if got := formatTimestamp("2026-11-25T18:57:48.132110000Z"); got != "Nov 25, 2026 · 18:57:48 UTC" {
		t.Errorf("formatTimestamp = %q, want %q", got, "Nov 25, 2026 · 18:57:48 UTC")
	}

	tc := newTestConsole(t)
	cookie, _ := tc.login(t)
	ctx := context.Background()

	// 3. Subscriber search box matches external subscriberId.
	tc.seedSubscriber(t, audience.SubscriberInput{
		SubscriberID: "studs-customer-xyz999",
		FirstName:    "Alex",
		Email:        "alex@example.test",
	})
	subRR := tc.get(t, "/console/api/fragments/subscribers-list?subscribersName=xyz999", cookie)
	if subRR.Code != http.StatusOK {
		t.Fatalf("subscribers-list = %d", subRR.Code)
	}
	if !strings.Contains(subRR.Body.String(), "studs-customer-xyz999") {
		t.Errorf("subscribersName search did not match external subscriberId; body:\n%s", subRR.Body.String())
	}

	// 4. Workflow Test page pre-populates payload from step template vars and subscriber datalist.
	if _, err := tc.deps.Authoring.Create(ctx, tc.scope, authoring.WorkflowInput{
		Name:              "Order Ready",
		TriggerIdentifier: "order-ready",
		Steps: []domain.Step{{
			StepID:        "s1",
			Type:          "in_app",
			ControlValues: json.RawMessage(`{"subject":"Hi {{payload.firstName}}","body":"Bike {{payload.bike}} ready"}`),
		}},
	}); err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	testRR := tc.get(t, "/console/workflows/order-ready/test", cookie)
	if testRR.Code != http.StatusOK {
		t.Fatalf("GET workflow test = %d", testRR.Code)
	}
	testBody := testRR.Body.String()
	for _, want := range []string{`list="wf-test-subscribers"`, `studs-customer-xyz999`, `&#34;bike&#34;: &#34;&#34;`, `&#34;firstName&#34;: &#34;&#34;`} {
		if !strings.Contains(testBody, want) {
			t.Errorf("workflow test page missing %q", want)
		}
	}
}
