package office

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const outreachSchema = `
CREATE TABLE IF NOT EXISTS office_outreach (
	id text PRIMARY KEY,
	source_url text NOT NULL,
	source_key text NOT NULL,
	demand text NOT NULL,
	service text NOT NULL,
	next_question text NOT NULL DEFAULT '',
	invited boolean NOT NULL,
	channel_allows boolean NOT NULL,
	service_fits boolean NOT NULL,
	is_test boolean NOT NULL DEFAULT false,
	valid_until timestamptz NOT NULL,
	state text NOT NULL CHECK (state IN ('review','ready','contacted','replied','declined','closed')),
	created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	reserved_at timestamptz,
	contacted_at timestamptz,
	contact_note text NOT NULL DEFAULT '',
	outcome_note text NOT NULL DEFAULT '',
	lead_id text REFERENCES office_leads(id),
	UNIQUE (source_key,is_test)
);
CREATE INDEX IF NOT EXISTS office_outreach_reserved ON office_outreach(is_test,reserved_at) WHERE reserved_at IS NOT NULL;
ALTER TABLE office_outreach ADD COLUMN IF NOT EXISTS first_reply_at timestamptz;
ALTER TABLE office_outreach ADD COLUMN IF NOT EXISTS acknowledgement_note text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS office_outreach_contacted ON office_outreach(is_test,contacted_at) WHERE contacted_at IS NOT NULL;
`

type outreachItem struct {
	ID            string     `json:"id"`
	SourceURL     string     `json:"source_url"`
	Demand        string     `json:"demand"`
	Service       string     `json:"service"`
	NextQuestion  string     `json:"next_question"`
	Invited       bool       `json:"invited"`
	ChannelAllows bool       `json:"channel_allows"`
	ServiceFits   bool       `json:"service_fits"`
	IsTest        bool       `json:"is_test"`
	ValidUntil    time.Time  `json:"valid_until"`
	State         string     `json:"state"`
	ReservedAt    *time.Time `json:"reserved_at,omitempty"`
	CanReserve    bool       `json:"can_reserve"`
	ContactedAt   *time.Time `json:"contacted_at,omitempty"`
	FirstReplyAt  *time.Time `json:"first_reply_at,omitempty"`
	AppointmentAt *time.Time `json:"first_appointment_at,omitempty"`
	ContactNote   string     `json:"contact_note,omitempty"`
	AckNote       string     `json:"acknowledgement_note,omitempty"`
	OutcomeNote   string     `json:"outcome_note,omitempty"`
	LeadID        string     `json:"lead_id,omitempty"`
	Draft         string     `json:"draft,omitempty"`
	Blockers      []string   `json:"blockers"`
}

const outreachColumns = `id,source_url,demand,service,next_question,invited,channel_allows,service_fits,is_test,valid_until,
	state,reserved_at,contacted_at,first_reply_at,contact_note,acknowledgement_note,outcome_note,coalesce(lead_id,'')`

func scanOutreach(row rowScanner, now time.Time, withAppointment bool) (outreachItem, error) {
	var item outreachItem
	fields := []any{&item.ID, &item.SourceURL, &item.Demand, &item.Service, &item.NextQuestion, &item.Invited, &item.ChannelAllows,
		&item.ServiceFits, &item.IsTest, &item.ValidUntil, &item.State, &item.ReservedAt, &item.ContactedAt, &item.FirstReplyAt,
		&item.ContactNote, &item.AckNote, &item.OutcomeNote, &item.LeadID}
	if withAppointment {
		fields = append(fields, &item.AppointmentAt)
	}
	err := row.Scan(fields...)
	if err != nil {
		return item, err
	}
	item.Blockers = item.blockers(now)
	approvalCurrent := item.ReservedAt != nil && !item.ReservedAt.Before(outreachDay(now))
	item.CanReserve = len(item.Blockers) == 0 && (item.State == "review" || item.State == "ready" && !approvalCurrent)
	if item.State == "ready" && approvalCurrent && len(item.Blockers) == 0 {
		question := item.NextQuestion
		if question == "" {
			question = "如果您还在找，方便在原帖聊一下具体安排吗？"
		}
		item.Draft = "您好，看到您在原帖提到「" + item.Demand + "」。我这边可以提供「" + item.Service + "」。" + question
	}
	return item, nil
}

func outreachDay(now time.Time) time.Time {
	local := now.In(followupLocation)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, followupLocation)
}

func (item outreachItem) blockers(now time.Time) []string {
	reasons := []string{}
	if !item.Invited {
		reasons = append(reasons, "原帖尚未明确邀请服务方回应。")
	}
	if !item.ChannelAllows {
		reasons = append(reasons, "尚未确认平台允许在原入口回应。")
	}
	if !item.ServiceFits {
		reasons = append(reasons, "尚未确认服务符合对方的需求。")
	}
	if !item.ValidUntil.After(now) {
		reasons = append(reasons, "需求有效期已过。")
	}
	return reasons
}

type outreachInput struct {
	RequestKey    string `json:"request_key"`
	SourceURL     string `json:"source_url"`
	Demand        string `json:"demand"`
	Service       string `json:"service"`
	NextQuestion  string `json:"next_question"`
	Invited       bool   `json:"invited"`
	ChannelAllows bool   `json:"channel_allows"`
	ServiceFits   bool   `json:"service_fits"`
	IsTest        bool   `json:"is_test"`
	ValidUntil    string `json:"valid_until"`
}

func outreachSourceKey(raw string) (string, error) {
	source, err := url.Parse(raw)
	if err != nil || source.Scheme != "https" || source.Hostname() == "" || source.User != nil {
		return "", badInput("请填写公开需求原帖的 HTTPS 地址。")
	}
	source.Host = strings.ToLower(source.Host)
	if source.Port() == "443" {
		source.Host = strings.TrimSuffix(source.Host, ":443")
	}
	if source.Path == "" {
		source.Path = "/"
	}
	source.Fragment, source.RawFragment = "", ""
	values, err := url.ParseQuery(source.RawQuery)
	if err != nil {
		return "", badInput("原帖地址的参数格式无效。")
	}
	for name := range values {
		key := strings.ToLower(name)
		if strings.HasPrefix(key, "utm_") || key == "fbclid" || key == "gclid" || key == "igshid" || key == "mibextid" {
			values.Del(name)
		}
	}
	source.RawQuery = values.Encode()
	return source.String(), nil
}

func (a *App) registerOutreach(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/owner/outreach", a.RequireOwner(a.listOutreach))
	mux.HandleFunc("POST /api/owner/outreach", a.RequireOwner(a.saveOutreach))
	mux.HandleFunc("PUT /api/owner/outreach/{id}", a.RequireOwner(a.saveOutreach))
	mux.HandleFunc("POST /api/owner/outreach/{id}/actions", a.RequireOwner(a.changeOutreach))
}

func (a *App) saveOutreach(w http.ResponseWriter, r *http.Request) {
	var in outreachInput
	if err := decode(w, r, &in); err != nil {
		respondError(w, err)
		return
	}
	if !trimField(&in.SourceURL, 600) || !trimField(&in.Demand, 600) || in.Demand == "" ||
		!trimField(&in.Service, 120) || in.Service == "" || !trimField(&in.NextQuestion, 150) {
		respondError(w, badInput("请填写原帖链接、需求摘要和可提供的服务。"))
		return
	}
	key, err := outreachSourceKey(in.SourceURL)
	if err != nil {
		respondError(w, err)
		return
	}
	deadline, err := time.Parse(time.RFC3339, in.ValidUntil)
	if err != nil || deadline.Year() < 2000 || deadline.Year() > 2200 {
		respondError(w, badInput("请填写可核对的需求有效期。"))
		return
	}
	ctx, existingID := r.Context(), r.PathValue("id")
	status, body, err := a.once(ctx, "outreach-save:"+existingID, in.RequestKey, in, func(tx pgx.Tx) (int, any, error) {
		if existingID != "" {
			item, err := scanOutreach(tx.QueryRow(ctx, `UPDATE office_outreach SET
				demand=$3,service=$4,invited=$5,channel_allows=$6,service_fits=$7,valid_until=$8,source_url=$10,next_question=$11
				WHERE id=$1 AND source_key=$2 AND state='review' AND is_test=$9 RETURNING `+outreachColumns,
				existingID, key, in.Demand, in.Service, in.Invited, in.ChannelAllows, in.ServiceFits,
				deadline, in.IsTest, in.SourceURL, in.NextQuestion), time.Now().UTC(), false)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil, conflict("outreach_state", "只有待核对的需求可以修改，原帖地址须对应同一条需求。")
			}
			return http.StatusOK, item, err
		}
		id, err := randomID()
		if err != nil {
			return 0, nil, err
		}
		item, err := scanOutreach(tx.QueryRow(ctx, `INSERT INTO office_outreach
			(id,source_url,source_key,demand,service,invited,channel_allows,service_fits,is_test,valid_until,next_question,state)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'review') ON CONFLICT (source_key,is_test) DO NOTHING
			RETURNING `+outreachColumns, id, in.SourceURL, key, in.Demand, in.Service, in.Invited,
			in.ChannelAllows, in.ServiceFits, in.IsTest, deadline, in.NextQuestion), time.Now().UTC(), false)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, conflict("outreach_duplicate", "这个原帖已有记录，请处理已有记录。")
		}
		return http.StatusCreated, item, err
	})
	replyReceipt(w, status, body, err)
}

type outreachAction struct {
	RequestKey string `json:"request_key"`
	Action     string `json:"action"`
	Note       string `json:"note,omitempty"`
	Rechecked  bool   `json:"rechecked,omitempty"`
}

func (a *App) changeOutreach(w http.ResponseWriter, r *http.Request) {
	var in outreachAction
	if err := decode(w, r, &in); err != nil {
		respondError(w, err)
		return
	}
	if !trimField(&in.Note, 600) || (in.Action != "reserve" && in.Note == "") {
		respondError(w, badInput("请填写实际联系凭据、收到的回复或停止原因。"))
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	status, body, err := a.once(ctx, "outreach-action:"+id, in.RequestKey, in, func(tx pgx.Tx) (int, any, error) {
		item, err := applyOutreachAction(ctx, tx, id, in, time.Now().UTC())
		return http.StatusOK, item, err
	})
	replyReceipt(w, status, body, err)
}

func applyOutreachAction(ctx context.Context, tx pgx.Tx, id string, in outreachAction, now time.Time) (outreachItem, error) {
	if in.Action == "reserve" {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109444)"); err != nil {
			return outreachItem{}, err
		}
	}
	item, err := scanOutreach(tx.QueryRow(ctx, `SELECT `+outreachColumns+` FROM office_outreach WHERE id=$1 FOR UPDATE`, id), now, false)
	if errors.Is(err, pgx.ErrNoRows) {
		return item, missing("没有找到这条公开需求。")
	}
	if err != nil {
		return item, err
	}
	switch in.Action {
	case "reserve":
		if !item.CanReserve || !in.Rechecked {
			return item, conflict("outreach_ineligible", "请先复核原帖仍有效、邀请回应、平台允许，并确认服务匹配。每条需求只处理一次首联。")
		}
		var daily, weekly int
		err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE reserved_at >= $1),count(*) FROM office_outreach
			WHERE reserved_at >= $2 AND is_test=$3 AND id <> $4`, outreachDay(now), now.Add(-7*24*time.Hour), item.IsTest, id).Scan(&daily, &weekly)
		if err != nil {
			return item, err
		}
		if daily >= 3 || weekly >= 10 {
			return item, conflict("outreach_limit", "首联已达到今日 3 条或过去 7 天 10 条的上限。")
		}
		_, err = tx.Exec(ctx, "UPDATE office_outreach SET state='ready',reserved_at=$2 WHERE id=$1", id, now)
	case "contacted":
		if item.Draft == "" {
			return item, conflict("outreach_state", "首联须在批准当天且需求仍有效时处理，并只登记一次。")
		}
		_, err = tx.Exec(ctx, "UPDATE office_outreach SET state='contacted',contacted_at=$2,contact_note=$3 WHERE id=$1", id, now, in.Note)
	case "acknowledged", "replied":
		if item.ContactedAt == nil || (item.State != "contacted" && item.State != "closed") {
			return item, conflict("outreach_state", "请先登记实际首联，再登记收到的回复。")
		}
		if directContactStop(in.Note) {
			_, err = tx.Exec(ctx, `UPDATE office_outreach SET state='declined',outcome_note=$2,
				first_reply_at=coalesce(first_reply_at,$3) WHERE id=$1`, id, in.Note, now)
			break
		}
		if in.Action == "acknowledged" || isAcknowledgement(in.Note) {
			if item.AckNote != "" {
				return item, conflict("outreach_state", "这条需求已有确认收到的记录。")
			}
			_, err = tx.Exec(ctx, `UPDATE office_outreach SET acknowledgement_note=$2,
				first_reply_at=coalesce(first_reply_at,$3) WHERE id=$1`, id, in.Note, now)
			break
		}
		lead, createErr := insertLead(ctx, tx, leadInput{Contact: "公开需求咨询", Scenario: in.Note,
			Goal: item.Demand, Source: "other", OriginRef: item.SourceURL, IsTest: item.IsTest}, true)
		if createErr != nil {
			return item, createErr
		}
		_, err = tx.Exec(ctx, `UPDATE office_outreach SET state='replied',outcome_note=$2,lead_id=$3,
			first_reply_at=coalesce(first_reply_at,$4) WHERE id=$1`, id, in.Note, lead.ID, now)
	case "declined", "closed":
		lateDecline := in.Action == "declined" && item.State == "closed" && item.ContactedAt != nil
		if item.State != "review" && item.State != "ready" && item.State != "contacted" && !lateDecline {
			return item, conflict("outreach_state", "这条需求已有处理结果。")
		}
		_, err = tx.Exec(ctx, `UPDATE office_outreach SET state=$2,outcome_note=$3,
			first_reply_at=CASE WHEN $2='declined' AND contacted_at IS NOT NULL THEN coalesce(first_reply_at,$4)
				ELSE first_reply_at END WHERE id=$1`, id, in.Action, in.Note, now)
	default:
		return item, badInput("不支持这个首联操作。")
	}
	if err != nil {
		return item, err
	}
	return scanOutreach(tx.QueryRow(ctx, `SELECT `+outreachColumns+` FROM office_outreach WHERE id=$1`, id), now, false)
}
