package office

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type customerFilters struct {
	Query           string `json:"q"`
	Status          string `json:"status"`
	Source          string `json:"source"`
	Priority        string `json:"priority"`
	Appointment     string `json:"appointment"`
	BookingIntent   string `json:"booking_intent"`
	RebookingIntent string `json:"rebooking_intent"`
	Scope           string `json:"scope"`
}

type customerRecord struct {
	customerInsights
	ID                string     `json:"id"`
	Contact           string     `json:"contact"`
	Source            string     `json:"source"`
	Status            string     `json:"status"`
	Scenario          string     `json:"scenario"`
	Goal              string     `json:"goal"`
	Owner             string     `json:"owner"`
	AppointmentStatus string     `json:"appointment_status"`
	ScheduledAt       *time.Time `json:"scheduled_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	InboxReason       string     `json:"inbox_reason"`
	Priority          string     `json:"priority"`
	PriorityReason    string     `json:"priority_reason"`
	IsTest            bool       `json:"is_test"`
}

type customerView struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Filters   customerFilters `json:"filters"`
	CreatedAt time.Time       `json:"created_at"`
}

type customerViewInput struct {
	RequestKey string          `json:"request_key"`
	Name       string          `json:"name"`
	Filters    customerFilters `json:"filters"`
}

const customerViewSchema = `
CREATE TABLE IF NOT EXISTS office_customer_views (
	id text PRIMARY KEY,
	name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 50),
	filters jsonb NOT NULL CHECK (jsonb_typeof(filters)='object'),
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS office_customer_views_names ON office_customer_views (lower(name));
`

func (a *App) migrateCustomerRecords(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109445)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, customerViewSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *App) registerCustomerRecords(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/owner/customers", a.RequireOwner(a.listCustomers))
	mux.HandleFunc("GET /api/owner/customers.xlsx", a.RequireOwner(a.exportCustomers))
	mux.HandleFunc("GET /api/owner/customer-views", a.RequireOwner(a.listCustomerViews))
	mux.HandleFunc("POST /api/owner/customer-views", a.RequireOwner(a.createCustomerView))
	mux.HandleFunc("DELETE /api/owner/customer-views/{id}", a.RequireOwner(a.deleteCustomerView))
}

func (f *customerFilters) normalize() error {
	if !trimField(&f.Query, 120) {
		return badInput("客户搜索词最多 120 个字。")
	}
	for _, field := range []*string{&f.Status, &f.Source, &f.Priority, &f.Appointment, &f.BookingIntent, &f.RebookingIntent, &f.Scope} {
		*field = strings.ToLower(strings.TrimSpace(*field))
		if *field == "all" {
			*field = ""
		}
	}
	if !slices.Contains([]string{"", "new", "needs_info", "qualified", "handoff", "scheduled", "cancelled", "completed", "closed"}, f.Status) {
		return badInput("请选择已有的跟进进度。")
	}
	if f.Source != "" {
		source, ok := normalizeSource(f.Source)
		if !ok {
			return badInput("请选择已有的客户来源。")
		}
		f.Source = source
	}
	if priorityNumber(f.Priority) == -1 && f.Priority != "" {
		return badInput("请选择已有的优先级。")
	}
	if !slices.Contains([]string{"", "none", "scheduled", "cancelled", "completed"}, f.Appointment) {
		return badInput("请选择已有的预约状态。")
	}
	if !customerIntentOK(f.BookingIntent) || !customerIntentOK(f.RebookingIntent) {
		return badInput("请选择已有的预约意向。")
	}
	if !slices.Contains([]string{"", "live", "test"}, f.Scope) {
		return badInput("请选择正式或演练客户档案。")
	}
	return nil
}

func priorityNumber(value string) int16 {
	switch value {
	case "urgent":
		return 2
	case "high":
		return 1
	case "normal":
		return 0
	default:
		return -1
	}
}

func customerFiltersForRequest(ctx context.Context, tx pgx.Tx, query url.Values) (customerFilters, error) {
	var f customerFilters
	if viewID := query.Get("view_id"); viewID != "" {
		if !validKey(viewID) {
			return f, badInput("请重新选择客户表格。")
		}
		err := tx.QueryRow(ctx, `SELECT filters FROM office_customer_views WHERE id=$1`, viewID).Scan(&f)
		if errors.Is(err, pgx.ErrNoRows) {
			return f, missing("这个客户表格已不存在。")
		}
		if err != nil {
			return f, err
		}
	}
	for key, field := range map[string]*string{
		"q": &f.Query, "status": &f.Status, "source": &f.Source, "priority": &f.Priority,
		"appointment": &f.Appointment, "booking_intent": &f.BookingIntent, "rebooking_intent": &f.RebookingIntent,
		"scope": &f.Scope,
	} {
		if query.Has(key) {
			*field = query.Get(key)
		}
	}
	err := f.normalize()
	return f, err
}

const customerRecordsWhere = `
	WHERE ($1='' OR l.status=$1)
	AND ($2='' OR l.source=$2)
	AND ($3::smallint=-1 OR COALESCE(t.priority,0)=$3)
	AND ($4='' OR strpos(lower(concat_ws(' ',l.contact,l.scenario,l.goal,l.owner)),lower($4))>0)
	AND ($5='' OR l.appointment_status=$5)
	AND ($6='' OR l.is_test=($6='test'))`

const customerRecordsFrom = `FROM office_leads l LEFT JOIN office_inbox_threads t ON t.lead_id=l.id`

const customerMessagesJoin = `
	LEFT JOIN LATERAL (
		SELECT jsonb_agg(jsonb_build_object('text', recent.note, 'source','customer_message',
			'event_id',recent.event_id, 'occurred_at',recent.occurred_at) ORDER BY recent.occurred_at DESC, recent.event_id DESC) AS messages
		FROM (
			SELECT e.note,s.event_id,s.occurred_at FROM office_followup_signals s
			JOIN office_lead_events e ON e.id=s.event_id
			WHERE s.lead_id=l.id AND s.kind='customer_reply'
			ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 8
		) recent
	) AS inbound ON true
	LEFT JOIN LATERAL (
		SELECT jsonb_build_object('text',e.note,'source','contact_stop','event_id',s.event_id,'occurred_at',s.occurred_at) AS evidence
		FROM office_followup_signals s JOIN office_lead_events e ON e.id=s.event_id
		WHERE s.lead_id=l.id AND s.kind='do_not_contact' ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 1
	) AS stopped ON true
	LEFT JOIN LATERAL (
		SELECT e.created_at AS delivered_at FROM office_lead_events e
		WHERE l.appointment_status='completed' AND e.lead_id=l.id AND e.action='complete'
		ORDER BY e.id DESC LIMIT 1
	) AS delivery ON true`

const customerCandidates = `SELECT l.*,GREATEST(l.updated_at,t.updated_at) AS customer_updated_at,COALESCE(t.reason,'') AS inbox_reason,
	CASE COALESCE(t.priority,0) WHEN 2 THEN 'urgent' WHEN 1 THEN 'high' ELSE 'normal' END AS customer_priority,
	COALESCE(t.priority_reason,'') AS priority_reason ` + customerRecordsFrom + customerRecordsWhere

const customerRecordsOrder = ` ORDER BY l.customer_updated_at DESC,l.id DESC`

func customerRecordsQuery(window string) string {
	return `WITH customers AS (` + customerCandidates + window + `)
		SELECT l.id,l.contact,l.source,l.status,l.scenario,l.goal,l.owner,l.appointment_status,l.scheduled_at,
		l.customer_updated_at,l.inbox_reason,l.customer_priority,l.priority_reason,l.is_test,l.created_at,
		inbound.messages,stopped.evidence,delivery.delivered_at FROM customers l ` + customerMessagesJoin + customerRecordsOrder
}

func (f customerFilters) args() []any {
	return []any{f.Status, f.Source, priorityNumber(f.Priority), f.Query, f.Appointment, f.Scope}
}

func (f customerFilters) hasIntentFilters() bool {
	return f.BookingIntent != "" || f.RebookingIntent != ""
}

func (f customerFilters) matchesIntents(item customerRecord) bool {
	return (f.BookingIntent == "" || f.BookingIntent == item.BookingIntent) &&
		(f.RebookingIntent == "" || f.RebookingIntent == item.RebookingIntent)
}

func scanCustomerRecord(row rowScanner) (customerRecord, error) {
	var item customerRecord
	var createdAt time.Time
	var deliveredAt *time.Time
	var rawMessages, rawStop []byte
	err := row.Scan(&item.ID, &item.Contact, &item.Source, &item.Status, &item.Scenario, &item.Goal, &item.Owner,
		&item.AppointmentStatus, &item.ScheduledAt, &item.UpdatedAt, &item.InboxReason, &item.Priority, &item.PriorityReason, &item.IsTest,
		&createdAt, &rawMessages, &rawStop, &deliveredAt)
	if err != nil {
		return item, err
	}
	var messages []customerEvidence
	if len(rawMessages) > 0 {
		if err := json.Unmarshal(rawMessages, &messages); err != nil {
			return item, err
		}
	}
	var stop *customerEvidence
	if len(rawStop) > 0 {
		if err := json.Unmarshal(rawStop, &stop); err != nil {
			return item, err
		}
	}
	item.customerInsights = inferCustomerInsights(item.Scenario, createdAt, deliveredAt, messages, stop)
	return item, nil
}

func collectCustomerRecords(ctx context.Context, tx pgx.Tx, f customerFilters, consume func(customerRecord) error) error {
	rows, err := tx.Query(ctx, customerRecordsQuery(""), f.args()...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanCustomerRecord(rows)
		if err != nil {
			return err
		}
		if f.matchesIntents(item) {
			if err := consume(item); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

func customerPage(ctx context.Context, tx pgx.Tx, f customerFilters, limit, offset int) ([]customerRecord, int64, error) {
	var total int64
	if f.hasIntentFilters() {
		items := make([]customerRecord, 0, limit)
		err := collectCustomerRecords(ctx, tx, f, func(item customerRecord) error {
			if total >= int64(offset) && len(items) < limit {
				items = append(items, item)
			}
			total++
			return nil
		})
		return items, total, err
	}
	args := f.args()
	if err := tx.QueryRow(ctx, `SELECT count(*) `+customerRecordsFrom+customerRecordsWhere, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := tx.Query(ctx, customerRecordsQuery(` ORDER BY customer_updated_at DESC,l.id DESC LIMIT $7 OFFSET $8`), append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (customerRecord, error) {
		return scanCustomerRecord(row)
	})
	return items, total, err
}

func (a *App) listCustomers(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, offset := 30, 0
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			respondError(w, badInput("每页可显示 1 到 100 条客户记录。"))
			return
		}
		limit = value
	}
	if raw := query.Get("offset"); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || value < 0 {
			respondError(w, badInput("客户表格的分页位置无效。"))
			return
		}
		offset = int(value)
	}
	ctx := r.Context()
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	f, err := customerFiltersForRequest(ctx, tx, query)
	if err != nil {
		respondError(w, err)
		return
	}
	items, total, err := customerPage(ctx, tx, f, limit, offset)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Items   []customerRecord `json:"items"`
		Total   int64            `json:"total"`
		Filters customerFilters  `json:"filters"`
	}{items, total, f})
}

func scanCustomerView(row rowScanner) (customerView, error) {
	var view customerView
	err := row.Scan(&view.ID, &view.Name, &view.Filters, &view.CreatedAt)
	return view, err
}

func (a *App) listCustomerViews(w http.ResponseWriter, r *http.Request) {
	rows, err := a.pool.Query(r.Context(), `SELECT id,name,filters,created_at FROM office_customer_views ORDER BY created_at,id`)
	if err != nil {
		respondError(w, err)
		return
	}
	views, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (customerView, error) {
		return scanCustomerView(row)
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]customerView{"items": views})
}

func (a *App) createCustomerView(w http.ResponseWriter, r *http.Request) {
	var req customerViewInput
	if err := decode(w, r, &req); err != nil {
		respondError(w, err)
		return
	}
	if !trimField(&req.Name, 50) || req.Name == "" || strings.ContainsAny(req.Name, "\r\n\t") {
		respondError(w, badInput("请为表格取一个 1 到 50 字的名字。"))
		return
	}
	if err := req.Filters.normalize(); err != nil {
		respondError(w, err)
		return
	}
	ctx := r.Context()
	status, response, err := a.once(ctx, "create-customer-view", req.RequestKey, req, func(tx pgx.Tx) (int, any, error) {
		id, err := randomID()
		if err != nil {
			return 0, nil, err
		}
		view, err := scanCustomerView(tx.QueryRow(ctx, `INSERT INTO office_customer_views(id,name,filters)
			VALUES($1,$2,$3) ON CONFLICT (lower(name)) DO NOTHING RETURNING id,name,filters,created_at`, id, req.Name, req.Filters))
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, conflict("customer_view_name_taken", "已有同名表格，请换一个名字。")
		}
		return http.StatusCreated, view, err
	})
	replyReceipt(w, status, response, err)
}

func (a *App) deleteCustomerView(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		respondError(w, &apiError{http.StatusForbidden, "origin_forbidden", "请求来源与当前站点不一致。"})
		return
	}
	id := r.PathValue("id")
	if !validKey(id) {
		respondError(w, badInput("请重新选择要删除的表格。"))
		return
	}
	result, err := a.pool.Exec(r.Context(), `DELETE FROM office_customer_views WHERE id=$1`, id)
	if err != nil {
		respondError(w, err)
		return
	}
	if result.RowsAffected() == 0 {
		respondError(w, missing("这个客户表格已不存在。"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}
