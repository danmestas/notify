package console

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/danmestas/notify/internal/audience"
	"github.com/danmestas/notify/internal/authoring"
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
