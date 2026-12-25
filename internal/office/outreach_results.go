package office

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

const outreachPageSize = 20

const outreachAppointments = `
	SELECT min(event.created_at) FROM office_lead_events event
	WHERE event.lead_id=o.lead_id AND event.action='schedule'
`

type outreachTotals struct {
	Contacted int `json:"contacted"`
	Replied   int `json:"replied"`
	Qualified int `json:"qualified"`
	Booked    int `json:"booked"`
}

type outreachResults struct {
	Items   []outreachItem `json:"items"`
	Totals  outreachTotals `json:"totals"`
	Offset  int            `json:"offset"`
	HasMore bool           `json:"has_more"`
}

type outreachView struct {
	Test   bool
	Since  *time.Time
	Filter string
	Offset int
}

func readOutreachView(r *http.Request, now time.Time) (outreachView, error) {
	params := r.URL.Query()
	view := outreachView{Test: params.Get("scope") == "test", Filter: params.Get("stage")}
	if scope := params.Get("scope"); scope != "" && scope != "live" && scope != "test" {
		return view, badInput("请选择正式或演练记录。")
	}
	switch view.Filter {
	case "", "contacted", "replied", "qualified", "booked":
	default:
		return view, badInput("无效的首联筛选条件。")
	}
	period := params.Get("period")
	if period == "" {
		period = "30"
	}
	if period != "all" {
		days, err := strconv.Atoi(period)
		if err != nil || days != 7 && days != 30 {
			return view, badInput("请选择近 7 天、近 30 天或全部时间。")
		}
		since := outreachDay(now).AddDate(0, 0, 1-days)
		view.Since = &since
	}
	if offset := params.Get("offset"); offset != "" {
		value, err := strconv.Atoi(offset)
		if err != nil || value < 0 || value > 1_000_000 {
			return view, badInput("无效的列表位置。")
		}
		view.Offset = value
	}
	return view, nil
}

func (a *App) listOutreach(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	view, err := readOutreachView(r, now)
	if err != nil {
		respondError(w, err)
		return
	}
	var result outreachResults
	err = pgx.BeginTxFunc(r.Context(), a.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = loadOutreachResults(r.Context(), tx, view, now)
		return err
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// Existing contacts recorded business replies and explicit declines without a timestamp.
// Count the recorded outcome while leaving their first-reply time unknown.
const outreachReplied = `(first_reply_at IS NOT NULL OR state IN ('replied','declined'))`
const outreachInCohort = `contacted_at IS NOT NULL AND ($2::timestamptz IS NULL OR contacted_at >= $2)`

func loadOutreachResults(ctx context.Context, tx pgx.Tx, view outreachView, now time.Time) (outreachResults, error) {
	result := outreachResults{Items: []outreachItem{}, Offset: view.Offset}
	err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE `+outreachReplied+`),
		count(*) FILTER (WHERE lead_id IS NOT NULL), count(*) FILTER (WHERE (`+outreachAppointments+`) IS NOT NULL)
		FROM office_outreach o WHERE is_test=$1 AND `+outreachInCohort, view.Test, view.Since).
		Scan(&result.Totals.Contacted, &result.Totals.Replied, &result.Totals.Qualified, &result.Totals.Booked)
	if err != nil {
		return result, err
	}
	rows, err := tx.Query(ctx, `SELECT `+outreachColumns+`, (`+outreachAppointments+`) AS first_appointment_at
		FROM office_outreach o WHERE is_test=$1 AND ($3='' OR (`+outreachInCohort+` AND CASE $3
			WHEN 'contacted' THEN true WHEN 'replied' THEN `+outreachReplied+`
			WHEN 'qualified' THEN lead_id IS NOT NULL WHEN 'booked' THEN (`+outreachAppointments+`) IS NOT NULL END))
		ORDER BY (state IN ('review','ready','contacted')) DESC, created_at DESC,id OFFSET $4 LIMIT $5`,
		view.Test, view.Since, view.Filter, view.Offset, outreachPageSize+1)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanOutreach(rows, now, true)
		if err != nil {
			return result, err
		}
		if len(result.Items) == outreachPageSize {
			result.HasMore = true
			break
		}
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}
