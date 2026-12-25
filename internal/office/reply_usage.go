package office

import (
	"net/http"
	"time"
)

type replyUsageExample struct {
	Original string    `json:"original"`
	Approved string    `json:"approved"`
	At       time.Time `json:"at"`
}

type replyUsageReport struct {
	Unchanged int                 `json:"unchanged"`
	Edited    int                 `json:"edited"`
	Handoff   int                 `json:"handoff"`
	Examples  []replyUsageExample `json:"examples"`
}

// The current draft on a lead is overwritten by later messages. Count each
// reviewed draft once, using the same event snapshot for totals and examples.
const replyUsageQuery = `
WITH decisions AS (
	SELECT DISTINCT ON (e.lead_id, e.payload->>'draft_id')
		e.id, e.created_at, e.action, e.payload->>'edited' = 'true' AS edited
	FROM office_lead_events e
	JOIN office_leads l ON l.id = e.lead_id
	WHERE l.is_test = $1 AND e.created_at >= $2 AND e.created_at <= $3
		AND e.action IN ('reply_approved', 'reply_handoff')
		AND nullif(e.payload->>'draft_id', '') IS NOT NULL
	ORDER BY e.lead_id, e.payload->>'draft_id', e.created_at DESC, e.id DESC
), recent AS (
	SELECT d.id, d.created_at, e.payload->>'original_reply' AS original, e.payload->>'reply' AS approved
	FROM decisions d JOIN office_lead_events e ON e.id = d.id
	WHERE d.action = 'reply_approved' AND d.edited
		AND nullif(e.payload->>'original_reply', '') IS NOT NULL AND nullif(e.payload->>'reply', '') IS NOT NULL
	ORDER BY d.created_at DESC, d.id DESC LIMIT 5
)
SELECT count(*) FILTER (WHERE action = 'reply_approved' AND edited IS NOT TRUE),
	count(*) FILTER (WHERE action = 'reply_approved' AND edited),
	count(*) FILTER (WHERE action = 'reply_handoff'),
	coalesce((SELECT jsonb_agg(jsonb_build_object(
		'original', original, 'approved', approved, 'at', created_at
	) ORDER BY created_at DESC, id DESC) FROM recent), '[]'::jsonb)
FROM decisions`

func (a *App) replyUsage(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	scope := values.Get("scope")
	if len(values["scope"]) > 1 || (scope != "" && scope != "live" && scope != "test") {
		respondError(w, badInput("请选择正式或演练记录。"))
		return
	}
	now := time.Now().UTC()
	since := outreachDay(now).AddDate(0, 0, -29)
	var report replyUsageReport
	err := a.pool.QueryRow(r.Context(), replyUsageQuery, scope == "test", since, now).
		Scan(&report.Unchanged, &report.Edited, &report.Handoff, &report.Examples)
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
