package studio

import "net/http"

type funnel struct {
	Inquiries int64 `json:"inquiries"`
	Qualified int64 `json:"qualified"`
	Booked    int64 `json:"booked"`
	Completed int64 `json:"completed"`
}

type impact struct {
	OperatorRecorded funnel `json:"operator_recorded"`
	VisitorProvided  funnel `json:"visitor_provided"`
	Unknown          funnel `json:"unknown"`
}

// Count each linked lead once per milestone, even after a cancellation or reschedule.
// Keeping the target in the query distinguishes a missing record from one with no leads.
const impactSQL = `
WITH target AS (
    SELECT id, data->>'status' = 'published' AS published
    FROM desk_content WHERE id = $1
), lead_progress AS (
    SELECT lead.id, lead.content_evidence, stage.qualified, stage.booked, stage.completed
    FROM target
    JOIN office_leads AS lead ON lead.content_id = target.id
        AND lead.content_id <> '' AND NOT lead.is_test
    LEFT JOIN LATERAL (
        SELECT bool_or(action = 'qualify') AS qualified,
               bool_or(action = 'schedule') AS booked,
               bool_or(action = 'complete') AS completed
        FROM office_lead_events
        WHERE lead_id = lead.id AND action IN ('qualify', 'schedule', 'complete')
    ) AS stage ON true
    WHERE target.published
)
SELECT coalesce(progress.content_evidence, 'unknown'),
       count(progress.id),
       count(*) FILTER (WHERE progress.qualified),
       count(*) FILTER (WHERE progress.booked),
       count(*) FILTER (WHERE progress.completed)
FROM target
LEFT JOIN lead_progress AS progress ON true
GROUP BY coalesce(progress.content_evidence, 'unknown')
`

func (s *Studio) impact(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), impactSQL, r.PathValue("id"))
	if err != nil {
		fail(w, http.StatusInternalServerError, "内容的业务数据暂时无法读取")
		return
	}
	defer rows.Close()
	result := impact{}
	found := false
	for rows.Next() {
		found = true
		var evidence string
		var counts funnel
		if err := rows.Scan(&evidence, &counts.Inquiries, &counts.Qualified, &counts.Booked, &counts.Completed); err != nil {
			fail(w, http.StatusInternalServerError, "内容的业务数据暂时无法读取")
			return
		}
		switch evidence {
		case "operator_recorded":
			result.OperatorRecorded = counts
		case "visitor_provided":
			result.VisitorProvided = counts
		case "unknown":
			result.Unknown = counts
		}
	}
	if rows.Err() != nil {
		fail(w, http.StatusInternalServerError, "内容的业务数据暂时无法读取")
		return
	}
	if !found {
		fail(w, http.StatusNotFound, "未找到内容")
		return
	}
	reply(w, http.StatusOK, result)
}
