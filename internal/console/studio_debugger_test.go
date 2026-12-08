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

func TestWorkflowStudio_SplitPaneAndAutoSelectFirstStep(t *testing.T) {
	tc := newTestConsole(t)
	wf, err := tc.deps.Authoring.Create(context.Background(), tc.scope, authoring.WorkflowInput{
		Name:              "Welcome Flow",
		TriggerIdentifier: "welcome-flow",
		Steps: []domain.Step{
			{StepID: "email-1", Type: "email", ControlValues: json.RawMessage(`{"subject":"Hi","body":"Hello"}`)},
		},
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
	for _, want := range []string{
		`class="wf-studio-grid"`,
		`class="console-card wf-studio-rail"`,
		`class="console-card wf-studio-editor"`,
		`data-init="@get(&#39;/console/api/fragments/workflow-step-editor/welcome-flow/email-1&#39;)"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("workflow studio missing %q", want)
		}
	}
}

func TestActivityAndSubscriber_CrossLinkedDebugger(t *testing.T) {
	tc := newTestConsole(t)
	wf := tc.seedWorkflowAndReturn(t, "Order Shipped", "order-shipped")
	tc.seedSubscriber(t, audience.SubscriberInput{
		SubscriberID: "sub_debug_1",
		FirstName:    "Sam",
		Email:        "sam@acme.test",
	})
	notif := tc.seedNotification(t, domain.Notification{
		WorkflowID:    wf.ID,
		SubscriberID:  "sub_debug_1",
		TransactionID: "tx_debug_001",
		RunID:         "run_debug_001",
	})
	tc.seedMessage(t, domain.Message{
		NotificationID: notif.ID,
		SubscriberID:   "sub_debug_1",
		RunID:          notif.RunID,
		Channel:        "email",
		Status:         "sent",
		Subject:        "Your order shipped",
		Content:        "Tracking #123",
	})

	cookie, _ := tc.login(t)

	// 1. Activity page links subscriber directly and pre-loads detail on ?notification_id=
	actRR := tc.get(t, "/console/activity?notification_id="+notif.ID, cookie)
	if actRR.Code != http.StatusOK {
		t.Fatalf("GET /console/activity = %d", actRR.Code)
	}
	actBody := actRR.Body.String()
	for _, want := range []string{
		`href="/console/subscribers/sub_debug_1"`,
		"Delivery timeline (1)",
		"Your order shipped",
		"tx_debug_001",
	} {
		if !strings.Contains(actBody, want) {
			t.Errorf("activity page missing %q", want)
		}
	}

	// 2. Subscriber detail Activity tab shows workflow, status, channel, and Inspect deep-link
	subRR := tc.get(t, "/console/subscribers/sub_debug_1?tab=activity", cookie)
	if subRR.Code != http.StatusOK {
		t.Fatalf("GET subscriber activity tab = %d", subRR.Code)
	}
	subBody := subRR.Body.String()
	for _, want := range []string{
		"Order Shipped",
		`href="/console/workflows/order-shipped"`,
		`href="/console/activity?subscriber=sub_debug_1&amp;notification_id=` + notif.ID + `"`,
		"Inspect",
		"run_debug_001",
	} {
		if !strings.Contains(subBody, want) {
			t.Errorf("subscriber activity tab missing %q", want)
		}
	}

	// 3. Soft-deleted subscriber must return 404 even when requested by external subscriberId
	deletedSub := tc.seedSubscriber(t, audience.SubscriberInput{
		SubscriberID: "sub_deleted_ext",
		FirstName:    "Ghost",
	})
	if err := tc.deps.Audience.DeleteSubscriber(context.Background(), tc.scope, deletedSub.ID); err != nil {
		t.Fatalf("delete subscriber: %v", err)
	}
	delRR := tc.get(t, "/console/subscribers/sub_deleted_ext", cookie)
	if delRR.Code != http.StatusNotFound {
		t.Errorf("GET soft-deleted subscriber by external ID = %d, want 404", delRR.Code)
	}
}
