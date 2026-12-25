package progress

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const maxItems = 20

type query string

const (
	leadProgress      query = "lead_progress"
	handoffs          query = "handoffs"
	ownerAttention    query = "owner_attention"
	todayAppointments query = "today_appointments"
	unknown           query = "unknown"
)

type question struct {
	Text   string `json:"question"`
	LeadID string `json:"lead_id"`
}

type answer struct {
	Query   query  `json:"query"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Count   *int   `json:"count"`
	Items   []item `json:"items"`
}

type item struct {
	LeadID            string     `json:"lead_id"`
	Status            string     `json:"status"`
	AppointmentStatus string     `json:"appointment_status"`
	ScheduledAt       *time.Time `json:"scheduled_at,omitempty"`
	NextStep          string     `json:"next_step"`
	NextStepLabel     string     `json:"next_step_label"`
	Events            []event    `json:"events"`
}

type event struct {
	ID         int64     `json:"event_id"`
	Action     string    `json:"action"`
	OccurredAt time.Time `json:"occurred_at"`
}

type Service struct {
	db *pgxpool.Pool
}

func New(db *pgxpool.Pool) *Service {
	return &Service{db: db}
}

func (s *Service) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /api/owner/progress", owner(s.ask))
}

func write(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Service) ask(w http.ResponseWriter, r *http.Request) {
	var input question
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		write(w, http.StatusBadRequest, map[string]string{"error": "请求应包含问题和可选的线索编号。", "code": "invalid_input"})
		return
	}
	input.Text = strings.TrimSpace(input.Text)
	if input.Text == "" || utf8.RuneCountInString(input.Text) > 200 || !validLeadID(input.LeadID) {
		write(w, http.StatusBadRequest, map[string]string{"error": "请填写 200 字以内的问题并检查线索编号。", "code": "invalid_input"})
		return
	}
	result, err := s.answer(r.Context(), input, time.Now())
	if err != nil {
		slog.Error("progress lookup failed", "error_type", fmt.Sprintf("%T", err))
		write(w, http.StatusServiceUnavailable, map[string]string{"error": "暂时无法读取工作台记录，请稍后再问。", "code": "progress_unavailable"})
		return
	}
	write(w, http.StatusOK, result)
}

func validLeadID(id string) bool {
	return len(id) <= 120 && strings.IndexFunc(id, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:", r))
	}) == -1
}

func identify(text string) query {
	text = strings.Trim(text, " \t\n\r？?。！!，,")
	for _, prefix := range []string{"请问", "帮我查一下", "帮我看看", "查一下", "我想知道"} {
		if after, ok := strings.CutPrefix(text, prefix); ok {
			text = strings.TrimLeft(after, " ，,：:")
			break
		}
	}
	switch text {
	case "做到哪一步", "做到哪一步了", "现在做到哪一步了", "下一步", "下一步是什么", "下一步做什么", "这条线索下一步是什么", "这条咨询下一步是什么",
		"这条咨询做到哪一步了", "这条线索做到哪一步了", "这条咨询现在做到哪一步了", "这条线索现在做到哪一步了", "这条咨询现在怎么样了", "这条线索现在怎么样了",
		"这条线索现在怎么样", "这条咨询现在怎么样", "这条线索的进度", "这条咨询的进度", "当前线索进度", "当前咨询进度", "客户现在怎么样了":
		return leadProgress
	case "哪些在等人工", "哪些在等人工处理", "哪些等人工", "哪些线索在等人工", "哪些客户在等人工", "哪些客户在等人工处理", "哪些需要转人工", "有哪些待人工", "待人工的有哪些":
		return handoffs
	case "哪些需要我处理", "哪些要我处理", "哪些需要我接手", "有哪些需要我处理", "哪些客户在等我", "今天哪些客户在等我", "我有哪些待办", "待我处理的有哪些":
		return ownerAttention
	case "今天有哪些预约", "今天有多少预约", "今天有几个预约", "今天多少个预约", "今天预约了多少", "今天的预约", "今天的预约有哪些", "今天预约多少", "今天的预约有多少":
		return todayAppointments
	default:
		return unknown
	}
}

func (s *Service) answer(ctx context.Context, input question, now time.Time) (answer, error) {
	kind := identify(input.Text)
	out := answer{Query: kind, Status: "insufficient_evidence", Items: []item{}}
	if kind == unknown {
		out.Message = "目前可查询这条咨询的进度、等待人工或审核的线索，以及今天的预约。请用其中一种问法。"
		return out, nil
	}
	if kind == leadProgress && input.LeadID == "" {
		out.Message = "请先在工作台选中一条正式线索，再查询它的进度。"
		return out, nil
	}
	items, count, err := s.lookup(ctx, kind, input.LeadID, now)
	if err != nil {
		return answer{}, err
	}
	if kind == leadProgress && count == 0 {
		out.Message = "没有找到可用于回答的正式线索。请检查当前选中的记录。"
		return out, nil
	}
	out.Status, out.Items, out.Count = "known", items, &count
	switch kind {
	case leadProgress:
		out.Message = fmt.Sprintf("当前状态为「%s」。%s", statusLabels[items[0].Status], items[0].NextStepLabel)
	case handoffs:
		out.Message = fmt.Sprintf("共有 %d 条正式线索正在等待人工处理或核实。", count)
	case ownerAttention:
		out.Message = fmt.Sprintf("共有 %d 条正式线索等待人工处理、核实或审核回复。", count)
	case todayAppointments:
		out.Message = fmt.Sprintf("按北京时间，今天有 %d 条已确认或已完成的正式预约。", count)
	}
	if count > maxItems {
		out.Message += fmt.Sprintf("以下显示前 %d 条。", maxItems)
	}
	return out, nil
}

var statusLabels = map[string]string{
	"new": "待处理", "needs_info": "待补充", "qualified": "有效咨询", "handoff": "待人工",
	"scheduled": "已预约", "cancelled": "已取消", "completed": "已交付", "closed": "已结束",
}

var beijing = time.FixedZone("UTC+08:00", 8*60*60)

func dayBounds(now time.Time) (time.Time, time.Time) {
	local := now.In(beijing)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, beijing)
	return start, start.AddDate(0, 0, 1)
}

const pendingReview = `r.body->>'status' = 'pending_review'`
const waitingHandoff = `(l.status = 'handoff' OR (` + pendingReview + ` AND r.body->>'route' = 'handoff'))`

func (s *Service) lookup(ctx context.Context, kind query, leadID string, now time.Time) ([]item, int, error) {
	filter, order := "l.id = $1::text", "l.updated_at DESC, l.id"
	var args []any
	eventFilter := "true"
	switch kind {
	case leadProgress:
		args = []any{leadID}
	case handoffs:
		filter = `l.status <> 'closed' AND ` + waitingHandoff
		eventFilter = `action IN ('handoff','reply_handoff','reply_drafted')`
	case ownerAttention:
		filter = `l.status <> 'closed' AND (l.status = 'handoff' OR (` + pendingReview + `))`
		eventFilter = `action IN ('handoff','reply_handoff','reply_drafted')`
	case todayAppointments:
		filter = `l.appointment_status IN ('scheduled','completed') AND l.scheduled_at >= $1 AND l.scheduled_at < $2`
		order = "l.scheduled_at, l.id"
		eventFilter = `action IN ('schedule','complete')`
		start, end := dayBounds(now)
		args = []any{start, end}
	}
	// The desk's existing single-owner workspace is the database bound at startup.
	// Only identifiers and event facts are selected. Notes and message bodies stay out of answers.
	rows, err := s.db.Query(ctx, `WITH selected AS (
		SELECT l.id, l.status, l.appointment_status,
			CASE WHEN l.appointment_status IN ('scheduled','completed') THEN l.scheduled_at END AS scheduled_at,
			l.updated_at, COALESCE(r.body->>'status', '') AS reply_status,
			COALESCE(r.body->>'route', '') AS reply_route, count(*) OVER() AS total
		FROM office_leads l
		LEFT JOIN office_inquiry_replies r ON r.lead_id = l.id AND r.lead_revision = l.updated_at
		WHERE NOT l.is_test AND `+filter+`
		ORDER BY `+order+`
		LIMIT 20
	)
	SELECT l.id, l.status, l.appointment_status, l.scheduled_at, l.reply_status, l.reply_route, l.total,
		COALESCE(e.events, '[]'::jsonb)
	FROM selected l
	LEFT JOIN LATERAL (
		SELECT jsonb_agg(jsonb_build_object('event_id', id, 'action', action, 'occurred_at', created_at)
			ORDER BY id DESC) AS events
		FROM (
			SELECT id, action, created_at FROM office_lead_events WHERE lead_id = l.id AND `+eventFilter+`
			ORDER BY id DESC LIMIT 4
		) recent
	) e ON true
	ORDER BY `+order, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	return scanItems(rows, now, kind)
}

func scanItems(rows pgx.Rows, now time.Time, kind query) ([]item, int, error) {
	items := make([]item, 0)
	var total int
	for rows.Next() {
		var result item
		var replyStatus, replyRoute string
		if err := rows.Scan(&result.LeadID, &result.Status, &result.AppointmentStatus, &result.ScheduledAt,
			&replyStatus, &replyRoute, &total, &result.Events); err != nil {
			return nil, 0, err
		}
		// The appointment list explains the recorded appointment even when a reply
		// for the same lead happens to be waiting for review.
		if kind == todayAppointments {
			replyStatus, replyRoute = "", ""
		}
		result.NextStep, result.NextStepLabel = nextStep(result, replyStatus, replyRoute, now)
		items = append(items, result)
	}
	return items, total, rows.Err()
}

func nextStep(i item, replyStatus, replyRoute string, now time.Time) (string, string) {
	switch {
	case i.Status == "closed":
		return "closed", "线索已结束。"
	case i.Status == "handoff" || replyStatus == "handoff" || replyStatus == "pending_review" && replyRoute == "handoff":
		return "handle_manually", "打开咨询，查看需要人工核实或处理的事项。"
	case replyStatus == "pending_review":
		return "review_reply", "打开待审回复，核对内容和当前依据。"
	case replyStatus == "approved":
		return "check_approved_reply", "已有回复审核记录。请查看当前依据及实际发送情况。"
	case i.AppointmentStatus == "scheduled" && i.ScheduledAt == nil:
		return "verify_record", "该线索缺少已预约的时间，请核对业务记录。"
	case i.Status == "scheduled" && i.ScheduledAt != nil && i.ScheduledAt.Before(now):
		return "verify_appointment_outcome", "已登记的预约时间已到，请核对交付或改约结果。"
	case i.Status == "scheduled":
		return "follow_appointment", "按工作台已确认的预约时段跟进。"
	case i.Status == "completed":
		return "delivery_recorded", "已登记交付，打开咨询可查看记录。"
	case i.Status == "cancelled":
		return "check_reschedule", "原预约已取消，请核对客户是否需要重新预约。"
	case i.Status == "qualified":
		return "confirm_appointment", "与客户确认下一步，有明确时段后再登记预约。"
	case i.Status == "needs_info":
		return "collect_details", "查看咨询并补问安排服务所需的信息。"
	default:
		return "review_inquiry", "先核对客户需求，再决定回复或交给人工。"
	}
}
