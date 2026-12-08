package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/danmestas/notify/internal/audience"
	"github.com/danmestas/notify/internal/authoring"
	"github.com/danmestas/notify/internal/dagtest"
	"github.com/danmestas/notify/internal/delivery"
	"github.com/danmestas/notify/internal/domain"
	"github.com/danmestas/notify/internal/engine"
	"github.com/danmestas/notify/internal/httpapi"
	"github.com/danmestas/notify/internal/identity"
	"github.com/danmestas/notify/internal/inboxapi"
	"github.com/danmestas/notify/internal/providers"
	"github.com/danmestas/notify/internal/store"
	"github.com/danmestas/notify/internal/trigger"
)

func TestEmailStepHeaders_E2E(t *testing.T) {
	natsURL := dagtest.StartSidecar(t)
	eng, err := engine.New(natsURL)
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Stop() })

	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cap := providers.NewCapture()
	eng.Handle("notify.send.in_app", delivery.New(st).HandleInApp)
	eng.Handle("notify.send.email", delivery.NewEmail(st, capResolver{c: cap, from: "noreply@zeitforge.app"}).HandleEmail)
	if err := eng.StartWorkers(ctx); err != nil {
		t.Fatalf("StartWorkers: %v", err)
	}

	masterKey := bytesRepeat(0x2b, 32)
	id := identity.New(st, masterKey)
	aud := audience.New(st)
	auth := authoring.New(st, eng)
	trg := trigger.New(aud, st, eng)
	inbox := inboxapi.New(st)

	key, scope, err := id.Bootstrap(ctx, "Forge", "prd")
	if err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	// Step 1 in_app + Step 2 email exercises the self-source rebuild path too.
	controls := json.RawMessage(`{
		"subject":"[{{payload.repo}}] {{payload.title}}",
		"body":"{{payload.text}}",
		"headers":{
			"In-Reply-To":"{{payload.inReplyTo}}",
			"References":"{{payload.references}}",
			"List-Id":"{{payload.listId}}",
			"From":"spoof@example.com"
		}
	}`)
	if _, err := auth.Create(ctx, scope, authoring.WorkflowInput{
		Name:              "Forum Reply",
		TriggerIdentifier: "forum-reply",
		Steps: []domain.Step{
			{StepID: "inapp", Type: "in_app", ControlValues: json.RawMessage(`{"subject":"s","body":"b"}`)},
			{StepID: "mail", Type: "email", ControlValues: controls},
		},
	}); err != nil {
		t.Fatalf("authoring.Create: %v", err)
	}
	if err := auth.Publish(ctx, scope, "forum-reply"); err != nil {
		t.Fatalf("authoring.Publish: %v", err)
	}

	srv := httptest.NewServer(httpapi.New(httpapi.Deps{Identity: id, Audience: aud, Trigger: trg, Inbox: inbox}))
	defer srv.Close()

	authHeader := "ApiKey " + key
	if status, body := doPost(t, srv.URL+"/v1/subscribers", authHeader, `{"subscriberId":"dan","email":"dan@firestormdataworks.com"}`); status != http.StatusCreated {
		t.Fatalf("POST /v1/subscribers: %d %s", status, body)
	}
	trig := `{"name":"forum-reply","to":{"subscriberId":"dan"},"payload":{"repo":"quarry","title":"Hello","text":"world","inReplyTo":"<forum-abc@zeitforge.app>","references":"<forum-abc@zeitforge.app>","listId":"<quarry.zeitforge.app>"},"transactionId":"tx-hdr-1"}`
	if status, body := doPost(t, srv.URL+"/v1/events/trigger", authHeader, trig); status != http.StatusCreated {
		t.Fatalf("POST /v1/events/trigger: %d %s", status, body)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if len(cap.Sent()) >= 1 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	sent := cap.Sent()
	if len(sent) != 1 {
		t.Fatalf("captured %d emails, want 1", len(sent))
	}
	hdrs := sent[0].Headers
	if hdrs["In-Reply-To"] != "<forum-abc@zeitforge.app>" {
		t.Errorf("In-Reply-To = %q", hdrs["In-Reply-To"])
	}
	if hdrs["References"] != "<forum-abc@zeitforge.app>" {
		t.Errorf("References = %q", hdrs["References"])
	}
	if hdrs["List-Id"] != "<quarry.zeitforge.app>" {
		t.Errorf("List-Id = %q", hdrs["List-Id"])
	}
	if _, reserved := hdrs["From"]; reserved {
		t.Errorf("reserved From header leaked: %v", hdrs)
	}

	// Trigger again with empty threading payload: empty headers must be omitted.
	trig2 := `{"name":"forum-reply","to":{"subscriberId":"dan"},"payload":{"repo":"quarry","title":"Standalone","text":"world","listId":"<quarry.zeitforge.app>"},"transactionId":"tx-hdr-2"}`
	if status, body := doPost(t, srv.URL+"/v1/events/trigger", authHeader, trig2); status != http.StatusCreated {
		t.Fatalf("POST /v1/events/trigger 2: %d %s", status, body)
	}
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if len(cap.Sent()) >= 2 {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	sent = cap.Sent()
	if len(sent) != 2 {
		t.Fatalf("captured %d emails, want 2", len(sent))
	}
	if _, ok := sent[1].Headers["In-Reply-To"]; ok {
		t.Errorf("empty In-Reply-To was not omitted: %v", sent[1].Headers)
	}
	if sent[1].Headers["List-Id"] != "<quarry.zeitforge.app>" {
		t.Errorf("List-Id = %q", sent[1].Headers["List-Id"])
	}
}
