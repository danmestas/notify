package console

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"

	"github.com/starfederation/datastar-go/datastar"
)

// fragments.go owns the Datastar fragment conventions (dagnats
// fragments.go port). Fragment endpoints render one named template back
// as a single PatchElements SSE event; the template's outer element
// carries a stable id so the default outer-mode patch lines up. Mutation
// endpoints that don't re-render anything answer with the toast-lift
// JSON shape instead ({"toast": "..."}).

// fragmentEnvelope captures the Datastar-signalled state fragment
// requests carry. Each filter input on a page binds into a matching
// signal; the signal value rides on every triggered request. Later
// slices append their fields here and teach envelopeToQuery the mapping.
type fragmentEnvelope struct {
	// KPIChannel filters the dashboard KPI cards + sparkline to one
	// delivery channel ("" = all channels).
	KPIChannel string `json:"kpiChannel,omitempty"`
	// WFFilter is the workflows-list name/trigger search input.
	WFFilter string `json:"wfFilter,omitempty"`
	// WFStatus is the workflows-list status select: ""|"active"|"inactive".
	WFStatus string `json:"wfStatus,omitempty"`
	// AnalyticsRange is the analytics page time-window token ("24h", "7d",
	// "30d"). Empty defaults to "7d".
	AnalyticsRange string `json:"analyticsRange,omitempty"`
	// AnalyticsChannels is a comma-separated list of toggled-on channel
	// names for the analytics charts. Empty means all channels.
	AnalyticsChannels string `json:"analyticsChannels,omitempty"`
	// Activity feed filter signals (W1-6).
	ActivityRange       string `json:"activityRange,omitempty"`
	ActivityWorkflow    string `json:"activityWorkflow,omitempty"`
	ActivityChannel     string `json:"activityChannel,omitempty"`
	ActivitySubscriber  string `json:"activitySubscriber,omitempty"`
	ActivityTransaction string `json:"activityTransaction,omitempty"`
	ActivityStatus      string `json:"activityStatus,omitempty"`
	// SelectedNotificationId drives the detail panel open/close.
	SelectedNotificationId string `json:"selectedNotificationId,omitempty"`
	// Integration store filter signals (W2).
	IntegrationChannel string `json:"integrationChannel,omitempty"`
	// IntegrationDetailId is the ID of the open detail drawer ("" = closed).
	IntegrationDetailId string `json:"integrationDetailId,omitempty"`
	// IntegrationProviderPick is the provider id chosen in step-1 of the
	// connect drawer. Datastar drops literal query params, so the row routes
	// the pick through this signal instead of ?provider=.
	IntegrationProviderPick string `json:"integrationProviderPick,omitempty"`
	// Subscriber list filter signals (W2-C3).
	SubscribersEmail string `json:"subscribersEmail,omitempty"`
	SubscribersPhone string `json:"subscribersPhone,omitempty"`
	SubscribersName  string `json:"subscribersName,omitempty"`
	SubscribersId    string `json:"subscribersId,omitempty"`
	// Topic list filter signals (W2-C4).
	TopicsName string `json:"topicsName,omitempty"`
	TopicsKey  string `json:"topicsKey,omitempty"`
	// Webhooks list filter signal (W2-D2).
	WebhooksFilter string `json:"webhooksFilter,omitempty"`
	// Contexts list filter signals (W4-C2).
	ContextsType   string `json:"contextsType,omitempty"`
	ContextsSearch string `json:"contextsSearch,omitempty"`
	// VariablesSearch / DomainsSearch are the variables and inbound-domains
	// list search inputs. Without these the search signal is dropped from the
	// ?datastar= envelope and the live filter silently does nothing.
	VariablesSearch string `json:"variablesSearch,omitempty"`
	DomainsSearch   string `json:"domainsSearch,omitempty"`
	// LayoutsFilter is the layouts-list name/key search input (W4-L1).
	LayoutsFilter string `json:"layoutsFilter,omitempty"`
	// Workflow activity tab filter signals (W2-A6).
	WfActStatus string `json:"wfActStatus,omitempty"`
	WfActRange  string `json:"wfActRange,omitempty"`
	// Agents list filter signal (W3). AgentsPage/ConvPage are the keyset
	// pagination cursors carried alongside their list filters.
	AgentsFilter string `json:"agentsFilter,omitempty"`
	AgentsPage   string `json:"agentsPage,omitempty"`
	ConvPage     string `json:"convPage,omitempty"`
	// W4-W3: live-preview pane in the step editor. WfPreviewTmpl is the
	// Handlebars template string; WfPreviewPayload is the sample JSON payload.
	WfPreviewTmpl    string `json:"wfPreviewTmpl,omitempty"`
	WfPreviewPayload string `json:"wfPreviewPayload,omitempty"`
	// WFConfirmDelete is the trigger identifier of the workflow awaiting
	// inline two-step delete confirmation on the list page. Carried as a
	// signal because Datastar drops literal @get query params; the value
	// form data-on:click sets this signal before calling @get so the
	// server can render the correct confirm row in the patched tbody.
	WFConfirmDelete string `json:"wfConfirmDelete,omitempty"`
	// CmdkQuery is the global Cmd+K command palette search input.
	CmdkQuery string `json:"cmdkQuery,omitempty"`
}

// mergeFragmentParams merges the request's URL query with the Datastar
// signal envelope. URL params take precedence over signals so explicit
// links (pagination, drill-throughs) remain authoritative when both are
// set. signalKeys gates which envelope fields apply to this view —
// irrelevant signals stay absent so they can't filter another page.
func mergeFragmentParams(
	r *http.Request, signalKeys ...string,
) map[string][]string {
	if r == nil {
		panic("mergeFragmentParams: r is nil")
	}
	if len(signalKeys) == 0 {
		panic("mergeFragmentParams: signalKeys is empty")
	}
	out := make(map[string][]string, len(r.URL.Query())+len(signalKeys))
	for k, v := range r.URL.Query() {
		out[k] = v
	}
	env, ok := readSignalsBestEffort(r)
	if !ok {
		return out
	}
	for _, key := range signalKeys {
		queryKey, value := envelopeToQuery(env, key)
		if value == "" || queryKey == "" {
			continue
		}
		if _, present := out[queryKey]; present {
			continue
		}
		out[queryKey] = []string{value}
	}
	return out
}

// envelopeToQuery maps an envelope JSON field name to its URL query name
// + value. Centralising the mapping means templates, view builders, and
// fragment endpoints share one vocabulary.
func envelopeToQuery(env fragmentEnvelope, key string) (string, string) {
	switch key {
	case "kpiChannel":
		return "channel", env.KPIChannel
	case "wfFilter":
		return "q", env.WFFilter
	case "wfStatus":
		return "status", env.WFStatus
	case "analyticsRange":
		return "range", env.AnalyticsRange
	case "analyticsChannels":
		return "channels", env.AnalyticsChannels
	// Activity feed filter signals.
	case "activityRange":
		return "range", env.ActivityRange
	case "activityWorkflow":
		return "workflow_id", env.ActivityWorkflow
	case "activityChannel":
		return "channel", env.ActivityChannel
	case "activitySubscriber":
		return "subscriber_id", env.ActivitySubscriber
	case "activityTransaction":
		return "transaction_id", env.ActivityTransaction
	case "activityStatus":
		return "status", env.ActivityStatus
	case "selectedNotificationId":
		return "notification_id", env.SelectedNotificationId
	// Integration store filter signals.
	case "integrationChannel":
		return "channel", env.IntegrationChannel
	case "integrationDetailId":
		return "id", env.IntegrationDetailId
	case "integrationProviderPick":
		return "provider", env.IntegrationProviderPick
	// Subscriber list filter signals (W2-C3).
	case "subscribersEmail":
		return "subscribersEmail", env.SubscribersEmail
	case "subscribersPhone":
		return "subscribersPhone", env.SubscribersPhone
	case "subscribersName":
		return "subscribersName", env.SubscribersName
	case "subscribersId":
		return "subscribersId", env.SubscribersId
	// Topic list filter signals (W2-C4).
	case "topicsName":
		return "topicsName", env.TopicsName
	case "topicsKey":
		return "topicsKey", env.TopicsKey
	// Webhooks list filter signal (W2-D2).
	case "webhooksFilter":
		return "q", env.WebhooksFilter
	// Contexts list filter signals (W4-C2).
	case "contextsType":
		return "type", env.ContextsType
	case "contextsSearch":
		return "q", env.ContextsSearch
	case "variablesSearch":
		return "variablesSearch", env.VariablesSearch
	case "domainsSearch":
		return "domainsSearch", env.DomainsSearch
	// Layouts list filter signal (W4-L1).
	case "layoutsFilter":
		return "q", env.LayoutsFilter
	// Workflow activity tab filter signals (W2-A6).
	case "wfActStatus":
		return "status", env.WfActStatus
	case "wfActRange":
		return "range", env.WfActRange
	// Agents list + conversation pagination signals (W3).
	case "agentsFilter":
		return "q", env.AgentsFilter
	case "agentsPage":
		return "before", env.AgentsPage
	case "convPage":
		return "before", env.ConvPage
	// Workflows list inline confirm-delete signal. Datastar drops literal
	// @get query params, so the row's data-on:click sets this signal and the
	// fragment endpoint maps it back to the confirmDelete URL query key.
	case "wfConfirmDelete":
		return "confirmDelete", env.WFConfirmDelete
	case "cmdkQuery":
		return "q", env.CmdkQuery
	}
	return "", ""
}

// readSignalsBestEffort tries the Datastar SDK helper first; on any error
// (no body, malformed JSON) returns ok=false so callers fall back to URL
// params only. A missing/invalid body must never 500 the operator — the
// view simply renders unfiltered, the safe default.
func readSignalsBestEffort(r *http.Request) (fragmentEnvelope, bool) {
	if r == nil {
		panic("readSignalsBestEffort: r is nil")
	}
	var env fragmentEnvelope
	if err := datastar.ReadSignals(r, &env); err == nil {
		return env, true
	}
	// Fallback: tests / older clients may POST the JSON body directly
	// without the datastar query-param wrapping. Tolerate it.
	if r.Body == nil {
		return env, false
	}
	const maxBody = 64 * 1024
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil || len(body) == 0 {
		return env, false
	}
	if jsonErr := json.Unmarshal(body, &env); jsonErr != nil {
		return env, false
	}
	return env, true
}

// renderFragment runs one named template against data and returns the
// rendered HTML. The caller streams it via patchHTML or writes it whole.
func renderFragment(
	tmpl *template.Template, name string, data any,
) (string, error) {
	if tmpl == nil {
		panic("renderFragment: tmpl is nil")
	}
	if name == "" {
		panic("renderFragment: name is empty")
	}
	if tmpl.Lookup(name) == nil {
		return "", fmt.Errorf("template %q not registered", name)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("execute template %q: %w", name, err)
	}
	return buf.String(), nil
}

// patchHTML writes one Datastar PatchElements SSE event carrying html.
// The target element id comes from the fragment template itself.
func (c *Console) patchHTML(w http.ResponseWriter, r *http.Request, html string) {
	if w == nil {
		panic("patchHTML: w is nil")
	}
	if r == nil {
		panic("patchHTML: r is nil")
	}
	if html == "" {
		panic("patchHTML: html is empty")
	}
	sse := datastar.NewSSE(w, r)
	if err := sse.PatchElements(html); err != nil {
		c.deps.Logger.Error("console: patch elements", "err", err)
	}
}

// writeToast answers a mutation with the toast-lift JSON shape. The page
// JS (later slice) lifts {"toast": ...} into the toast outlet; until
// then the body is still a self-describing success payload.
func writeToast(w http.ResponseWriter, message string) {
	if w == nil {
		panic("writeToast: w is nil")
	}
	if message == "" {
		panic("writeToast: message is empty")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"toast": message})
}
