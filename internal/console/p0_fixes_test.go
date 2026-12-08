package console

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danmestas/notify/internal/authoring"
	"github.com/danmestas/notify/internal/domain"
	"github.com/danmestas/notify/internal/timestamp"
)

func TestDashboard_ErrorsScopedToToday(t *testing.T) {
	tc := newTestConsole(t)
	now := time.Now().UTC()
	old := timestamp.Format(now.AddDate(0, 0, -5))

	tc.seedDeliveries(t, []domain.AnalyticsDelivery{
		{Channel: "email", Status: "failed", CreatedAt: old},
		{Channel: "email", Status: "failed"}, // defaults to now => today
	})

	view, err := tc.c.buildDashboardView(context.Background(), tc.scope, now)
	if err != nil {
		t.Fatalf("buildDashboardView: %v", err)
	}
	if view.Cards.Errors.Count != 1 {
		t.Errorf("Errors.Count = %d, want 1 (only today's error, not 5 days ago)", view.Cards.Errors.Count)
	}
}

func TestDashboard_RangeParamRewindowsChart(t *testing.T) {
	tc := newTestConsole(t)
	cookie, _ := tc.login(t)

	for _, tcCase := range []struct {
		query string
		want  string
	}{
		{"?range=24h", "per channel, 24h"},
		{"?range=30d", "per channel, 30d"},
		{"", "per channel, 7d"},
	} {
		rr := tc.get(t, "/console/"+tcCase.query, cookie)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /console/%s = %d", tcCase.query, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), tcCase.want) {
			t.Errorf("GET /console/%s missing %q", tcCase.query, tcCase.want)
		}
	}
}

func TestAnalytics_KPIsRespectRangeWindow(t *testing.T) {
	tc := newTestConsole(t)
	now := time.Now().UTC()
	old := timestamp.Format(now.AddDate(0, 0, -10))

	tc.seedDeliveries(t, []domain.AnalyticsDelivery{
		{Channel: "email", Status: "sent", CreatedAt: old},
		{Channel: "email", Status: "sent"}, // today
	})

	req := httptest.NewRequest(http.MethodGet, "/console/analytics?range=7d", nil)
	kpi7d, err := tc.c.buildAnalyticsKPIView(req, tc.scope, analyticsRange7d, "")
	if err != nil {
		t.Fatalf("buildAnalyticsKPIView 7d: %v", err)
	}
	if kpi7d.MessagesDelivered != 1 {
		t.Errorf("7d MessagesDelivered = %d, want 1 (excluding 10-day-old delivery)", kpi7d.MessagesDelivered)
	}

	kpi30d, err := tc.c.buildAnalyticsKPIView(req, tc.scope, analyticsRange30d, "")
	if err != nil {
		t.Fatalf("buildAnalyticsKPIView 30d: %v", err)
	}
	if kpi30d.MessagesDelivered != 2 {
		t.Errorf("30d MessagesDelivered = %d, want 2 (including both deliveries)", kpi30d.MessagesDelivered)
	}
}

func TestAPIKeys_UsesPublicBaseURLWhenSet(t *testing.T) {
	tc := newTestConsole(t)
	tc.deps.HTTPAddr = "http://127.0.0.1:3030"
	tc.deps.PublicBaseURL = "https://notify.example.com/"
	tc.c = New(tc.deps)
	tc.h = tc.c.Routes()
	cookie, _ := tc.login(t)

	rr := tc.get(t, "/console/settings/api-keys", cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/settings/api-keys = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "https://notify.example.com") {
		t.Errorf("API keys page did not display PublicBaseURL")
	}
	if strings.Contains(body, "127.0.0.1:3030") {
		t.Errorf("API keys page leaked loopback HTTPAddr when PublicBaseURL is configured")
	}
}

func TestWorkflowDetail_StatusTileHasNoZeroCount(t *testing.T) {
	tc := newTestConsole(t)
	wf, err := tc.deps.Authoring.Create(context.Background(), tc.scope, authoring.WorkflowInput{
		Name:              "Order Shipped",
		TriggerIdentifier: "order-shipped",
	})
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	cookie, _ := tc.login(t)
	rr := tc.get(t, "/console/workflows/"+wf.TriggerIdentifier, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET workflow detail = %d", rr.Code)
	}
	body := rr.Body.String()
	if !strings.Contains(body, "page-header-tile--status") {
		t.Errorf("workflow detail status tile missing status modifier class")
	}
	if strings.Contains(body, `<span class="page-header-tile-count">0</span>`+"\n"+`      <span class="page-header-tile-label">active</span>`) {
		t.Errorf("workflow detail still renders bogus '0 active' tile")
	}
}

func TestLayout_ResolvesEnvNameInsteadOfRawULID(t *testing.T) {
	tc := newTestConsole(t)
	cookie, _ := tc.login(t)

	rr := tc.get(t, "/console/", cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /console/ = %d", rr.Code)
	}
	body := rr.Body.String()
	wantTrigger := `<span class="console-env-name">dev</span>`
	if !strings.Contains(body, wantTrigger) {
		t.Errorf("topbar env switcher did not render human env name %q", wantTrigger)
	}
	if strings.Contains(body, `<span class="console-env-name">`+tc.scope.EnvID+`</span>`) {
		t.Errorf("topbar env switcher leaked raw ULID %q instead of human env name", tc.scope.EnvID)
	}
}
