package console

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danmestas/notify/internal/domain"
	"github.com/danmestas/notify/internal/store"
)

// dashboard.go renders GET /console/ — the Wave-1 landing page: KPI count
// cards (deliveries by status off the analytics backend, workflow count
// off authoring.List) plus the 7-day delivery sparkline off the existing
// time-series query. All in-process; zero net-new backend.

// sparkDays is the dashboard sparkline window. Wave-4 analytics depth
// owns selectable ranges; the dashboard stays fixed.
const sparkDays = 7

// dashboardView is what dashboard.html binds. The "Delivery health"
// composition (four rich KPI cards + the deliveries-per-channel chart +
// the recent-activity panel) is assembled from the existing analytics,
// authoring, agents, and notifications services in-process. KPIs is kept
// for the channel-filter fragment (#dashboard-kpis), which the chart's
// channel pills still drive.
type dashboardView struct {
	Header   pageHeader
	EnvName  string
	DateLine string
	Range    string // "24h" | "7d" | "30d" (defaults to "7d")
	ReadOnly bool
	Cards    dashboardCards
	Chart    deliveriesChart
	Activity []activityRow
	KPIs     kpiView
}

// dashboardCards holds the four "Delivery health" KPI cards.
type dashboardCards struct {
	Sent      sentCard
	Workflows workflowsCard
	Agents    agentsCard
	Errors    errorsCard
}

// channelStat is one channel's send count for the "Sent today" breakdown.
type channelStat struct {
	Channel string // in_app | email | push | …
	Count   int
	Class   string // CSS modifier (channel-in_app …) for the colour dot
}

// sentCard: today's total sends + per-channel breakdown dots, plus a
// real delta against yesterday's sent count. DeltaAvailable gates the
// template's delta badge: it is false (and DeltaPct/DeltaUp are zero
// values) whenever today or yesterday has no sent deliveries, so the UI
// never renders a percentage computed off a zero base.
type sentCard struct {
	Total          int
	Channels       []channelStat
	DeltaPct       string // e.g. "8.3%" — empty unless DeltaAvailable
	DeltaUp        bool
	DeltaAvailable bool
}

// workflowsCard: active vs total workflow counts off authoring.List.
type workflowsCard struct {
	Active   int
	Total    int
	Inactive int
}

// agentsCard: agent count split by runtime (mesh|bridge) off agents.List.
// There is no live agent-health/heartbeat signal in the Agent record (see
// internal/agents/domain.Agent), so this card intentionally makes no
// responsiveness claim — only the real counts it can back with a query.
type agentsCard struct {
	Total  int
	Mesh   int
	Bridge int
}

// errorsCard: failed-delivery count over the analytics window. The deep-link
// to the dagnats DLQ uses DLQURL when DagnatsConsoleURL is set. notify's
// webhooksout consumer deliberately ships no dead-letter queue (MaxDeliver:5
// is a crash backstop, not a DLQ — see internal/webhooksout/consumer.go), so
// this card does not claim a dead-lettered count.
type errorsCard struct {
	Count  int
	DLQURL string
}

// deliveriesChart is the "Deliveries per channel" card: one polyline per
// channel over the 7-day window plus the axis day labels. It reuses the
// same fixed-viewBox SVG convention as the sparkline.
type deliveriesChart struct {
	Width  int
	Height int
	Lines  []chartLine
	Days   []string // x-axis labels (e.g. "Jun 6")
	Empty  bool
}

// chartLine is one channel's polyline in the deliveries chart.
type chartLine struct {
	Channel string
	Class   string // channel-in_app | channel-email | channel-push
	Points  string
}

// dashChannels is the fixed channel order the dashboard renders breakdown
// dots and chart lines for. Channels outside this set still count toward
// the "Sent today" total but do not get their own dot/line.
var dashChannels = []string{"in_app", "email", "push"}

// channelClass maps a channel id to its CSS colour-dot modifier.
func channelClass(ch string) string { return "channel-" + ch }

// kpiView is the #dashboard-kpis fragment binding: the status tiles, the
// workflow count, and the sparkline. Channel echoes the active channel
// filter ("" = all) so the fragment is self-describing.
type kpiView struct {
	Channel       string
	Tiles         []tile
	WorkflowCount int
	Spark         sparklineView
}

// sparklineView is the server-rendered 7-day delivery sparkline. Points
// is the SVG polyline points attribute; Empty is true when the window
// holds no deliveries (the template renders an empty-state line instead
// of a flat zero line pretending to be data).
type sparklineView struct {
	Days   []sparkDay
	Points string
	Width  int
	Height int
	Total  int
	Empty  bool
}

// sparkDay is one day bucket of the sparkline (tooltips + tests).
type sparkDay struct {
	Day   string
	Count int
}

// statusTone maps a delivery status to its tile tone. Unknown statuses
// render informational — new engine statuses must not crash or alarm.
func statusTone(status string) tileTone {
	switch status {
	case "sent", "delivered", "read":
		return toneSuccess
	case "failed", "error", "bounced":
		return toneDanger
	case "pending", "queued", "throttled":
		return toneWarning
	}
	return toneInfo
}

// buildKPIView assembles the KPI fragment data for scope, filtered to
// channel when non-empty.
func (c *Console) buildKPIView(ctx context.Context, scope domain.Scope, channel string) (kpiView, error) {
	if ctx == nil {
		panic("buildKPIView: ctx is nil")
	}
	byChannel, err := c.deps.Analytics.DeliveriesByChannel(ctx, scope, store.AnalyticsFilter{})
	if err != nil {
		return kpiView{}, fmt.Errorf("deliveries by channel: %w", err)
	}
	byStatus := make(map[string]int)
	total := 0
	for ch, statuses := range byChannel {
		if channel != "" && ch != channel {
			continue
		}
		for status, n := range statuses {
			byStatus[status] += n
			total += n
		}
	}
	tiles := make([]tile, 0, len(byStatus)+1)
	tiles = append(tiles, tile{Label: "deliveries", Count: total, Tone: toneDefault})
	statuses := make([]string, 0, len(byStatus))
	for status := range byStatus {
		statuses = append(statuses, status)
	}
	sort.Strings(statuses)
	for _, status := range statuses {
		tiles = append(tiles, tile{Label: status, Count: byStatus[status], Tone: statusTone(status)})
	}

	workflows, err := c.deps.Authoring.List(ctx, scope)
	if err != nil {
		return kpiView{}, fmt.Errorf("list workflows: %w", err)
	}

	series, err := c.deps.Analytics.DeliveriesOverTime(ctx, scope, store.AnalyticsFilter{})
	if err != nil {
		return kpiView{}, fmt.Errorf("deliveries over time: %w", err)
	}

	return kpiView{
		Channel:       channel,
		Tiles:         tiles,
		WorkflowCount: len(workflows),
		Spark:         buildSparkline(series, channel, time.Now().UTC()),
	}, nil
}

// buildSparkline folds the per-(day, channel, status) series into one
// total per day over the trailing sparkDays window ending at now's UTC
// day, zero-filling days without deliveries, and renders the polyline
// points for the fixed-viewBox SVG in the template.
func buildSparkline(series []domain.DeliveryDayCount, channel string, now time.Time) sparklineView {
	if now.IsZero() {
		panic("buildSparkline: now is zero")
	}
	perDay := make(map[string]int, len(series))
	for _, row := range series {
		if channel != "" && row.Channel != channel {
			continue
		}
		perDay[row.Day] += row.Count
	}

	const width, height, pad = 240, 56, 4
	view := sparklineView{Width: width, Height: height}
	maxCount := 0
	for i := sparkDays - 1; i >= 0; i-- {
		day := now.AddDate(0, 0, -i).Format("2006-01-02")
		count := perDay[day]
		view.Days = append(view.Days, sparkDay{Day: day, Count: count})
		view.Total += count
		if count > maxCount {
			maxCount = count
		}
	}
	if view.Total == 0 {
		view.Empty = true
		return view
	}

	step := float64(width-2*pad) / float64(sparkDays-1)
	var points []string
	for i, d := range view.Days {
		x := float64(pad) + float64(i)*step
		// y axis points down; maxCount maps to the top padding line.
		y := float64(height - pad)
		if maxCount > 0 {
			y -= float64(d.Count) / float64(maxCount) * float64(height-2*pad)
		}
		points = append(points, fmt.Sprintf("%.1f,%.1f", x, y))
	}
	view.Points = strings.Join(points, " ")
	return view
}

// dashRecentLimit is the number of rows the dashboard's "Recent activity"
// panel shows.
const dashRecentLimit = 6

// buildDashboardView assembles the full "Delivery health" composition for
// scope: the four KPI cards, the per-channel chart, and the recent
// activity panel. Each sub-build degrades independently — a card with no
// backing query renders its structure with zeros rather than failing the
// page. Every value shown is backed by a real query; a card that cannot be
// backed honestly (agent responsiveness, dead-lettered count) omits the
// claim entirely instead of showing a placeholder.
func (c *Console) buildDashboardView(ctx context.Context, scope domain.Scope, now time.Time) (dashboardView, error) {
	return c.buildDashboardViewForRange(ctx, scope, now, "7d")
}

func parseDashboardRange(raw string) (string, int) {
	switch raw {
	case "24h":
		return "24h", 2
	case "30d":
		return "30d", 30
	default:
		return "7d", sparkDays
	}
}

func (c *Console) buildDashboardViewForRange(ctx context.Context, scope domain.Scope, now time.Time, rawRange string) (dashboardView, error) {
	rangeLabel, rangeDays := parseDashboardRange(rawRange)

	// Per-channel/day series backs "Sent today", "Errors · 24h", and the
	// deliveries chart below, so fetch it once up front.
	series, err := c.deps.Analytics.DeliveriesOverTime(ctx, scope, store.AnalyticsFilter{})
	if err != nil {
		return dashboardView{}, fmt.Errorf("deliveries over time: %w", err)
	}

	// "Sent today" and "Errors · 24h" are both scoped to today's UTC day
	// bucket so every 24h/today card reflects the labeled window honestly.
	todayKey := now.Format("2006-01-02")
	yesterdayKey := now.AddDate(0, 0, -1).Format("2006-01-02")
	todayByChannel := make(map[string]map[string]int)
	yesterdaySent := 0
	errCount := 0
	for _, row := range series {
		switch row.Day {
		case todayKey:
			byStatus := todayByChannel[row.Channel]
			if byStatus == nil {
				byStatus = make(map[string]int)
				todayByChannel[row.Channel] = byStatus
			}
			byStatus[row.Status] += row.Count
			switch row.Status {
			case "failed", "error", "bounced":
				errCount += row.Count
			}
		case yesterdayKey:
			if row.Status == "sent" {
				yesterdaySent += row.Count
			}
		}
	}

	sent := sentCard{}
	for ch, statuses := range todayByChannel {
		chSent := statuses["sent"]
		sent.Total += chSent
		// Only the named channels get a breakdown dot; count reflects sent only.
		for _, named := range dashChannels {
			if ch == named {
				sent.Channels = append(sent.Channels, channelStat{
					Channel: ch, Count: chSent, Class: channelClass(ch),
				})
			}
		}
	}
	// Stable channel order (in_app, email, push).
	sort.SliceStable(sent.Channels, func(i, j int) bool {
		return channelOrder(sent.Channels[i].Channel) < channelOrder(sent.Channels[j].Channel)
	})

	// Delta vs yesterday: a real comparison, gated to avoid a percentage off
	// a zero base. Both today's and yesterday's sent counts must be > 0.
	if sent.Total > 0 && yesterdaySent > 0 {
		diff := sent.Total - yesterdaySent
		pct := math.Abs(float64(diff)) / float64(yesterdaySent) * 100
		sent.DeltaPct = fmt.Sprintf("%.1f%%", pct)
		sent.DeltaUp = diff >= 0
		sent.DeltaAvailable = true
	}

	// Workflows card off authoring.List.
	wfCard := workflowsCard{}
	workflows, err := c.deps.Authoring.List(ctx, scope)
	if err != nil {
		return dashboardView{}, fmt.Errorf("list workflows: %w", err)
	}
	wfCard.Total = len(workflows)
	for _, wf := range workflows {
		if wf.Active {
			wfCard.Active++
		}
	}
	wfCard.Inactive = wfCard.Total - wfCard.Active

	// Agents card off agents.List, split by runtime.
	agCard := agentsCard{}
	if c.deps.Agents != nil {
		if agents, agErr := c.deps.Agents.Agents().List(ctx, scope); agErr == nil {
			agCard.Total = len(agents)
			for _, a := range agents {
				switch a.Runtime {
				case "mesh":
					agCard.Mesh++
				case "bridge":
					agCard.Bridge++
				}
			}
		} else {
			c.deps.Logger.Warn("console: dashboard agents", "err", agErr)
		}
	}

	errCard := errorsCard{Count: errCount}
	if c.deps.DagnatsConsoleURL != "" {
		errCard.DLQURL = c.deps.DagnatsConsoleURL + "/console/dlq"
	}

	// Per-channel chart off the requested time range (series was already
	// fetched above to scope the "Sent today" and "Errors · 24h" cards).
	chart := buildDeliveriesChartForDays(series, now, rangeDays)

	// Recent activity panel — reuse the activity feed builder, capped.
	recent, err := c.buildActivityListView(ctx, scope, activityFilters{}, "", dashRecentLimit)
	if err != nil {
		// Activity is best-effort on the dashboard; log and render empty.
		c.deps.Logger.Warn("console: dashboard recent activity", "err", err)
		recent = activityListView{}
	}

	return dashboardView{
		EnvName:  c.resolveEnvName(ctx, scope),
		DateLine: now.Format("Monday, Jan 2"),
		Range:    rangeLabel,
		ReadOnly: c.deps.ReadOnly,
		Cards: dashboardCards{
			Sent: sent, Workflows: wfCard, Agents: agCard, Errors: errCard,
		},
		Chart:    chart,
		Activity: recent.Rows,
	}, nil
}

// channelOrder ranks the named channels for stable display ordering.
func channelOrder(ch string) int {
	for i, named := range dashChannels {
		if ch == named {
			return i
		}
	}
	return len(dashChannels)
}

// buildDeliveriesChart folds the per-(day, channel) series into one
// polyline per named channel over the trailing sparkDays window ending at
// now's UTC day. All channels share one y-scale (the global max across the
// window) so the lines are comparable, matching the mockup's overlaid
// multi-line look.
func buildDeliveriesChartForDays(series []domain.DeliveryDayCount, now time.Time, numDays int) deliveriesChart {
	if numDays < 2 {
		numDays = 2
	}
	const width, height, pad = 760, 220, 8
	chart := deliveriesChart{Width: width, Height: height}

	days := make([]string, numDays)
	dayKeys := make([]string, numDays)
	for i := 0; i < numDays; i++ {
		d := now.AddDate(0, 0, -(numDays - 1 - i))
		dayKeys[i] = d.Format("2006-01-02")
		days[i] = d.Format("Jan 2")
	}
	if numDays > 7 {
		// Keep x-axis readable for 30d by sampling 7 evenly-spaced labels.
		sampled := make([]string, 0, 7)
		for i := 0; i < 7; i++ {
			idx := i * (numDays - 1) / 6
			sampled = append(sampled, days[idx])
		}
		chart.Days = sampled
	} else {
		chart.Days = days
	}

	// perChannel[ch][dayIndex] = count.
	perChannel := make(map[string][]int)
	for _, ch := range dashChannels {
		perChannel[ch] = make([]int, numDays)
	}
	dayIndex := make(map[string]int, numDays)
	for i, k := range dayKeys {
		dayIndex[k] = i
	}
	maxCount := 0
	for _, row := range series {
		idx, ok := dayIndex[row.Day]
		if !ok {
			continue
		}
		buckets, ok := perChannel[row.Channel]
		if !ok {
			continue // unnamed channel: not plotted
		}
		buckets[idx] += row.Count
		if buckets[idx] > maxCount {
			maxCount = buckets[idx]
		}
	}
	if maxCount == 0 {
		chart.Empty = true
		return chart
	}

	step := float64(width-2*pad) / float64(numDays-1)
	for _, ch := range dashChannels {
		buckets := perChannel[ch]
		pts := make([]string, numDays)
		for i, count := range buckets {
			x := float64(pad) + float64(i)*step
			y := float64(height-pad) - float64(count)/float64(maxCount)*float64(height-2*pad)
			pts[i] = fmt.Sprintf("%.1f,%.1f", x, y)
		}
		chart.Lines = append(chart.Lines, chartLine{
			Channel: ch, Class: channelClass(ch), Points: strings.Join(pts, " "),
		})
	}
	return chart
}

// serveDashboard renders the full dashboard page.
func (c *Console) serveDashboard(w http.ResponseWriter, r *http.Request) {
	if w == nil {
		panic("serveDashboard: w is nil")
	}
	if r == nil {
		panic("serveDashboard: r is nil")
	}
	scope, ok := domain.ScopeFromContext(r.Context())
	if !ok {
		panic("serveDashboard: no scope in context (route not behind sessionMiddleware)")
	}
	view, err := c.buildDashboardViewForRange(r.Context(), scope, time.Now().UTC(), r.URL.Query().Get("range"))
	if err != nil {
		c.deps.Logger.Error("console: build dashboard", "err", err)
		c.serveError(w, r)
		return
	}
	// KPIs powers the channel-filter fragment (#dashboard-kpis) the chart
	// pills still drive; build it best-effort so a fragment-query failure
	// never blocks the page.
	if kpis, kErr := c.buildKPIView(r.Context(), scope, ""); kErr == nil {
		view.KPIs = kpis
	} else {
		c.deps.Logger.Warn("console: dashboard kpis", "err", kErr)
	}
	header := pageHeader{
		Title:    "Dashboard",
		Subtitle: "Delivery health across every channel in this environment.",
	}
	if err := header.validate(); err != nil {
		c.deps.Logger.Error("console: dashboard header", "err", err)
		header = pageHeader{Title: "Dashboard"}
	}
	view.Header = header
	c.renderPage(w, r, http.StatusOK, "dashboard", "Dashboard", view)
}

// serveFragmentDashboardKPIs answers /console/api/fragments/dashboard-kpis
// with the re-rendered #dashboard-kpis card strip as one PatchElements
// SSE event. The kpiChannel Datastar signal (or an explicit ?channel=
// query param, which wins) narrows the cards + sparkline to one channel.
func (c *Console) serveFragmentDashboardKPIs(w http.ResponseWriter, r *http.Request) {
	if w == nil {
		panic("serveFragmentDashboardKPIs: w is nil")
	}
	if r == nil {
		panic("serveFragmentDashboardKPIs: r is nil")
	}
	scope, ok := domain.ScopeFromContext(r.Context())
	if !ok {
		panic("serveFragmentDashboardKPIs: no scope in context (route not behind sessionMiddleware)")
	}
	q := mergeFragmentParams(r, "kpiChannel")
	var channel string
	if vs := q["channel"]; len(vs) > 0 {
		channel = vs[0]
	}
	kpis, err := c.buildKPIView(r.Context(), scope, channel)
	if err != nil {
		c.deps.Logger.Error("console: kpi fragment", "err", err)
		http.Error(w, "build dashboard KPIs failed", http.StatusInternalServerError)
		return
	}
	html, err := renderFragment(c.ts.base, "dashboard-kpis", kpis)
	if err != nil {
		c.deps.Logger.Error("console: render kpi fragment", "err", err)
		http.Error(w, "render failed", http.StatusInternalServerError)
		return
	}
	c.patchHTML(w, r, html)
}
