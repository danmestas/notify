package delivery

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/danmestas/notify/internal/delivery/template"
	"github.com/danmestas/notify/internal/domain"
	"github.com/danmestas/notify/internal/engine"
	"github.com/danmestas/notify/internal/runenv"
	"github.com/danmestas/notify/internal/store"
)

// taskEnvelope returns the envelope a channel step delivers from. A task whose
// input is the trigger's envelope uses it as is and records its run on the
// envelope's notification (recordRun); any other task self-sources it with
// RebuildEnvelope, which also returns the digest key and step outputs. On an
// undecodable envelope the error comes back with whatever decoded, so the
// caller can still record a failed message.
func taskEnvelope(ctx context.Context, s *store.Store, t engine.TaskPayload) (runenv.InAppEnvelope, string, map[string]map[string]any, error) {
	if len(t.Input) == 0 || !isRunEnvelope(t.Input) {
		// An empty input means an upstream step (e.g. a delay) produced no
		// output; a non-envelope input means an upstream action step (e.g.
		// http_request) produced output that is not an InAppEnvelope.
		return RebuildEnvelope(ctx, s, t)
	}
	var env runenv.InAppEnvelope
	if err := json.Unmarshal(t.Input, &env); err != nil {
		return env, "", nil, err
	}
	recordRun(ctx, s, t, env)
	return env, "", nil, nil
}

// RebuildEnvelope is the shared self-source logic backing every channel handler
// (each holds a *store.Store) and the httpaction action handler (which reads the
// returned Subscriber/Payload for variable interpolation, ignoring the Step
// field). It resolves the notification (NotificationForTask), loads the authored step config
// and subscriber, rebuilds the envelope, and returns the run's captured step
// outputs so callers can thread them into template data and conditionMet.
//
// It is exported so internal/delivery/httpaction can reuse it without a parent
// package import cycle; the channel handlers in this package call it directly.
func RebuildEnvelope(ctx context.Context, s *store.Store, t engine.TaskPayload) (runenv.InAppEnvelope, string, map[string]map[string]any, error) {
	notif, err := NotificationForTask(ctx, s, t)
	if err != nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: notification for run %q: %w", t.RunID, err)
	}
	scope := domain.Scope{OrgID: notif.OrgID, EnvID: notif.EnvID}

	wf, err := s.Workflows().GetByID(ctx, scope, notif.WorkflowID)
	if err != nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: workflow %q: %w", notif.WorkflowID, err)
	}

	var steps []domain.Step
	if len(wf.Steps) > 0 {
		if err := json.Unmarshal(wf.Steps, &steps); err != nil {
			return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: unmarshal steps: %w", err)
		}
	}
	var found *domain.Step
	for i := range steps {
		if steps[i].StepID == t.StepID {
			found = &steps[i]
			break
		}
	}
	if found == nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: step %q not found in workflow %q", t.StepID, notif.WorkflowID)
	}
	var controls runenv.StepControls
	if len(found.ControlValues) > 0 {
		if err := json.Unmarshal(found.ControlValues, &controls); err != nil {
			return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: unmarshal controlValues: %w", err)
		}
	}
	var stepData map[string]string
	if controls.DataJSON != "" {
		if err := json.Unmarshal([]byte(controls.DataJSON), &stepData); err != nil {
			return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: unmarshal data_json for step %s: %w", t.StepID, err)
		}
	}

	sub, err := s.Subscribers().GetByExternalID(ctx, scope, notif.SubscriberID)
	if err != nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: subscriber %q: %w", notif.SubscriberID, err)
	}

	// Captured outputs of upstream action steps (e.g. http_request responses),
	// keyed by step id. Empty for workflows with no action steps; threaded into
	// the downstream template data ({{steps.<stepId>...}}) and filter sources.
	stepOutputs, err := s.StepOutputs().ListByRun(ctx, t.RunID)
	if err != nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: step outputs for run %q: %w", t.RunID, err)
	}
	// Same handlebars namespace shape the trigger marshals into the envelope.
	subscriberJSON, err := json.Marshal(struct {
		SubscriberID string          `json:"subscriberId"`
		FirstName    string          `json:"firstName"`
		LastName     string          `json:"lastName"`
		Email        string          `json:"email"`
		Phone        string          `json:"phone"`
		Locale       string          `json:"locale"`
		Timezone     string          `json:"timezone"`
		Data         json.RawMessage `json:"data,omitempty"`
	}{
		SubscriberID: sub.SubscriberID,
		FirstName:    sub.FirstName,
		LastName:     sub.LastName,
		Email:        sub.Email,
		Phone:        sub.Phone,
		Locale:       sub.Locale,
		Timezone:     sub.Timezone,
		Data:         sub.Data,
	})
	if err != nil {
		return runenv.InAppEnvelope{}, "", nil, fmt.Errorf("rebuild: marshal subscriber: %w", err)
	}

	return runenv.InAppEnvelope{
		Scope:              runenv.Scope{OrgID: notif.OrgID, EnvID: notif.EnvID},
		TransactionID:      notif.TransactionID,
		WorkflowID:         notif.WorkflowID,
		WorkflowCritical:   wf.Critical,
		WorkflowIdentifier: wf.TriggerIdentifier,
		NotificationID:     notif.ID,
		SubscriberID:       notif.SubscriberID,
		Subscriber:         subscriberJSON,
		Payload:            notif.Payload,
		Step: runenv.Step{
			StepID:            t.StepID,
			Channel:           found.Type,
			SubjectTemplate:   controls.SubjectTemplate(),
			BodyTemplate:      controls.Body,
			HTMLBodyTemplate:  controls.HTMLBody,
			Topic:             controls.Topic,
			ThrottleLimit:     controls.Throttle.Limit,
			ThrottleWindowSec: controls.Throttle.WindowSec,
			LayoutKey:         controls.LayoutKey,
			Priority:          controls.Priority,
			Tags:              controls.Tags,
			Markdown:          controls.Markdown,
			Data:              stepData,
			From:              controls.From,
			ReplyTo:           controls.ReplyTo,
			ReplyEnabled:      controls.Reply,
			EditorType:        controls.EditorType,
			HeaderTemplates:   controls.EmailHeaders(),
			Avatar:            controls.Avatar,
			PrimaryAction:     controls.PrimaryAction,
			SecondaryAction:   controls.SecondaryAction,
			Redirect:          controls.Redirect,
			InAppData:         controls.Data,
			Integration:       controls.Integration,
			DefaultEnabled:    controls.DefaultEnabled,
			Filters:           found.Filters,
		},
	}, notif.DigestKey, stepOutputs, nil
}

// isRunEnvelope reports whether data is a trigger-built InAppEnvelope rather
// than some other step's output (a channel handler's domain.Message JSON or an
// http_request response). It probes for both the "scope" and "subscriberId"
// discriminators every envelope carries; a channel Message marshals with
// db-tagged Go field names (OrgID/SubscriberID) and an http_request output is
// {"statusCode":...}, so neither collides with this two-key probe. When false,
// the channel handler self-sources (rebuilds) instead of decoding garbage.
func isRunEnvelope(data []byte) bool {
	var probe struct {
		Scope        *json.RawMessage `json:"scope"`
		SubscriberID *json.RawMessage `json:"subscriberId"`
	}
	return json.Unmarshal(data, &probe) == nil && probe.Scope != nil && probe.SubscriberID != nil
}

// stepCron loads the cron expression authored on a scheduled-digest step,
// keyed by the task's notification + step id. It is the digest.wait handler's narrow lookup —
// RebuildEnvelope returns the channel-handler envelope (a cron string is useless
// to it), so this standalone helper resolves the
// notification -> workflow -> step controlValues and returns controlValues.cron.
func stepCron(ctx context.Context, s *store.Store, t engine.TaskPayload) (string, error) {
	stepID := t.StepID
	notif, err := NotificationForTask(ctx, s, t)
	if err != nil {
		return "", fmt.Errorf("stepCron: notification for run %q: %w", t.RunID, err)
	}
	scope := domain.Scope{OrgID: notif.OrgID, EnvID: notif.EnvID}
	wf, err := s.Workflows().GetByID(ctx, scope, notif.WorkflowID)
	if err != nil {
		return "", fmt.Errorf("stepCron: workflow %q: %w", notif.WorkflowID, err)
	}
	var steps []domain.Step
	if len(wf.Steps) > 0 {
		if err := json.Unmarshal(wf.Steps, &steps); err != nil {
			return "", fmt.Errorf("stepCron: unmarshal steps: %w", err)
		}
	}
	for i := range steps {
		if steps[i].StepID != stepID {
			continue
		}
		var cv struct {
			Cron string `json:"cron"`
		}
		if len(steps[i].ControlValues) > 0 {
			if err := json.Unmarshal(steps[i].ControlValues, &cv); err != nil {
				return "", fmt.Errorf("stepCron: unmarshal controlValues: %w", err)
			}
		}
		return cv.Cron, nil
	}
	return "", fmt.Errorf("stepCron: step %q not found in workflow %q", stepID, notif.WorkflowID)
}

// digestData builds the {{digest}} render namespace from a window's drained
// events: {{digest.count}} is the raw accumulated total and {{digest.events}}
// is an iterable slice of the event payloads (each unmarshalled to a map so a
// Handlebars {{#each digest.events}}{{this.field}}{{/each}} can read its
// fields). A non-object event (a bare array or scalar that is not a JSON object)
// is dropped from events but still counted, since count reflects how many
// triggers merged into the window.
func digestData(events []json.RawMessage) map[string]any {
	items := make([]map[string]any, 0, len(events))
	for _, ev := range events {
		var m map[string]any
		if err := json.Unmarshal(ev, &m); err != nil || m == nil {
			continue
		}
		items = append(items, m)
	}
	return map[string]any{"count": len(events), "events": items}
}

// storeTranslator builds the {{t}} translate func for a render. The locale is
// read from subMap["locale"] (default "en" when absent/empty); the lookup map
// is the store's translations for that locale within scope. A key with no
// translation resolves to itself, so an unseeded key renders verbatim.
func storeTranslator(ctx context.Context, s *store.Store, scope domain.Scope, subMap map[string]any) func(key string) string {
	locale, _ := subMap["locale"].(string)
	if locale == "" {
		locale = "en"
	}
	m, _ := s.Translations().Map(ctx, scope, locale)
	return func(key string) string {
		if v, ok := m[key]; ok {
			return v
		}
		return key
	}
}

// wrapLayout injects the rendered body as {{content}} into the named layout's
// content template and renders it, returning the wrapped body. When layoutKey is
// empty or the layout is not found, content is returned unchanged (fail-open) so
// a step without a configured layout renders exactly as before. The render
// context is a shallow copy of data with "content" set, so the caller's map is
// not mutated.
func wrapLayout(ctx context.Context, s *store.Store, scope domain.Scope, layoutKey, content string, data map[string]any, translate func(key string) string, esc template.Escaper) string {
	if layoutKey == "" {
		return content
	}
	layout, err := s.Layouts().Get(ctx, scope, layoutKey)
	if err != nil {
		return content
	}
	wrapData := make(map[string]any, len(data)+1)
	for k, v := range data {
		wrapData[k] = v
	}
	// content is the body already rendered for this destination, so it goes
	// in untouched; every other value is escaped like the body's were.
	wrapData["content"] = template.Trusted(content)
	return template.RenderAs(esc, layout.Content, wrapData, translate)
}
