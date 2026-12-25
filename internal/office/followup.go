package office

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/reception"
)

const followupBatchSize = 5

const followupSchema = `
CREATE TABLE IF NOT EXISTS office_followup_signals (
	event_id bigint PRIMARY KEY REFERENCES office_lead_events(id),
	lead_id text NOT NULL REFERENCES office_leads(id),
	kind text NOT NULL CHECK (kind IN ('callback_requested','quote_sent','customer_reply','do_not_contact')),
	occurred_at timestamptz NOT NULL,
	due_at timestamptz,
	CHECK ((kind = 'callback_requested') = (due_at IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS office_followup_signals_recent
	ON office_followup_signals(lead_id,kind,occurred_at DESC,event_id DESC);
CREATE TABLE IF NOT EXISTS office_followup_drafts (
	id text PRIMARY KEY,
	lead_id text NOT NULL REFERENCES office_leads(id),
	evidence_event_id bigint NOT NULL UNIQUE REFERENCES office_followup_signals(event_id),
	cycle_event_id bigint NOT NULL,
	reason text NOT NULL CHECK (reason IN ('callback_due','quote_unanswered')),
	due_at timestamptz NOT NULL,
	draft text NOT NULL,
	created_at timestamptz NOT NULL,
	cancelled_at timestamptz,
	UNIQUE (lead_id,cycle_event_id)
);
CREATE INDEX IF NOT EXISTS office_followup_drafts_pending
	ON office_followup_drafts(lead_id) WHERE cancelled_at IS NULL;
`

func (a *App) migrateFollowups(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109439)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, followupSchema+followupScheduleSchema+autoReplySchema+outreachSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type followupEventInput struct {
	RequestKey string `json:"request_key"`
	Kind       string `json:"kind"`
	Note       string `json:"note"`
	OccurredAt string `json:"occurred_at,omitempty"`
	DueAt      string `json:"due_at,omitempty"`
}

func (in *followupEventInput) validate() error {
	switch in.Kind {
	case "callback_requested", "quote_sent", "customer_reply", "do_not_contact":
	default:
		return badInput("不支持该项跟进记录。")
	}
	if !trimField(&in.Note, 2000) || in.Note == "" {
		return badInput("请填写实际沟通的原话、报价发出记录或停止联系的原因。")
	}
	if !trimField(&in.OccurredAt, 50) || !trimField(&in.DueAt, 50) {
		return badInput("请填写带时区的有效时间。")
	}
	if in.Kind != "callback_requested" && in.DueAt != "" {
		return badInput("只有客户约定回访才需要填写回访时间。")
	}
	return nil
}

func (in followupEventInput) times(now time.Time) (time.Time, *time.Time, error) {
	occurredAt := now
	if in.OccurredAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, in.OccurredAt)
		if err != nil || parsed.Year() < 2000 || parsed.After(now) {
			return time.Time{}, nil, badInput("请输入带时区的实际沟通时间，时间不得晚于现在。")
		}
		occurredAt = parsed.UTC()
	}
	if in.Kind != "callback_requested" {
		return occurredAt, nil, nil
	}
	dueAt, err := time.Parse(time.RFC3339Nano, in.DueAt)
	if err != nil || dueAt.Before(occurredAt) || dueAt.Year() > 2200 {
		return time.Time{}, nil, badInput("请填写带时区的回访时间，且不能早于客户约定时间。")
	}
	due := dueAt.UTC()
	return occurredAt, &due, nil
}

type followupEventResult struct {
	EventID        int64      `json:"event_id"`
	LeadID         string     `json:"lead_id"`
	Kind           string     `json:"kind"`
	OccurredAt     time.Time  `json:"occurred_at"`
	DueAt          *time.Time `json:"due_at,omitempty"`
	CancelledCount int64      `json:"cancelled_count"`
	LeadStatus     string     `json:"lead_status"`
}

func (a *App) recordFollowupEvent(w http.ResponseWriter, r *http.Request) {
	var in followupEventInput
	if err := decode(w, r, &in); err != nil {
		respondError(w, err)
		return
	}
	if err := in.validate(); err != nil {
		respondError(w, err)
		return
	}
	ctx, id := r.Context(), r.PathValue("id")
	status, body, err := a.once(ctx, "followup-event:"+id, in.RequestKey, in, func(tx pgx.Tx) (int, any, error) {
		result, err := recordFollowupEvent(ctx, tx, id, in)
		return http.StatusCreated, result, err
	})
	replyReceipt(w, status, body, err)
}

func recordFollowupEvent(ctx context.Context, tx pgx.Tx, id string, in followupEventInput) (followupEventResult, error) {
	if in.Kind == "customer_reply" && directContactStop(in.Note) {
		in.Kind = "do_not_contact"
	}
	return recordFollowupEvidence(ctx, tx, id, in, "operator_recorded", false)
}

func directContactStop(text string) bool {
	return reception.StopsContact(text)
}

func recordFollowupEvidence(ctx context.Context, tx pgx.Tx, id string, in followupEventInput, source string, skipReply bool) (followupEventResult, error) {
	lead, err := loadReplyLead(ctx, tx, id, true)
	if err != nil {
		return followupEventResult{}, err
	}
	now := time.Now().UTC()
	occurredAt, dueAt, err := in.times(now)
	if err != nil {
		return followupEventResult{}, err
	}
	result := followupEventResult{LeadID: id, Kind: in.Kind, OccurredAt: occurredAt, DueAt: dueAt, LeadStatus: lead.Status}
	payload := map[string]any{"occurred_at": occurredAt, "due_at": dueAt, "evidence_source": source}
	replyNeeded := in.Kind == "customer_reply" && !skipReply && !isAcknowledgement(in.Note)
	if in.Kind == "customer_reply" {
		payload["reply_needed"] = replyNeeded
		if skipReply {
			payload["skip_draft"] = true
		}
	}
	err = tx.QueryRow(ctx, `INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
		VALUES ($1,$2,$3,$4,$5) RETURNING id`, id, "followup_"+in.Kind, in.Note, payload, now).Scan(&result.EventID)
	if err != nil {
		return followupEventResult{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO office_followup_signals(event_id,lead_id,kind,occurred_at,due_at)
		VALUES ($1,$2,$3,$4,$5)`, result.EventID, id, in.Kind, occurredAt, dueAt)
	if err != nil {
		return followupEventResult{}, err
	}
	switch in.Kind {
	case "customer_reply":
		var latest bool
		err = tx.QueryRow(ctx, `SELECT event_id = $2 FROM office_followup_signals
			WHERE lead_id = $1 AND kind = 'customer_reply' ORDER BY occurred_at DESC,event_id DESC LIMIT 1`,
			id, result.EventID).Scan(&latest)
		if err != nil {
			return result, err
		}
		latestActionable := replyNeeded && latest
		if replyNeeded && !latest {
			_, actionableID, err := latestReplyInput(ctx, tx, id)
			if err != nil {
				return result, err
			}
			latestActionable = actionableID == result.EventID
		}
		if latestActionable && canResumeIntake(lead) {
			result.LeadStatus = "needs_info"
			if _, err := tx.Exec(ctx, `UPDATE office_leads SET status = 'needs_info',
				updated_at = clock_timestamp() WHERE id = $1`, id); err != nil {
				return followupEventResult{}, err
			}
		}
		if latest {
			result.CancelledCount, err = cancelFollowups(ctx, tx, id, result.EventID, "customer_reply", now)
		}
		if err == nil && latestActionable && lead.Status != "closed" && lead.Status != "handoff" {
			err = enqueueInboxReply(ctx, tx, id, result.EventID)
		}
	case "do_not_contact":
		result.CancelledCount, err = cancelFollowups(ctx, tx, id, result.EventID, "do_not_contact", now)
		if err == nil {
			_, err = tx.Exec(ctx, `DELETE FROM office_reply_jobs WHERE lead_id=$1`, id)
		}
	}
	return result, err
}

func canResumeIntake(lead Lead) bool {
	return lead.AppointmentStatus != "scheduled" && lead.AppointmentStatus != "completed" &&
		lead.PilotStatus != "declined" &&
		(lead.Status == "new" || lead.Status == "needs_info" || lead.Status == "qualified")
}

func latestReplyInput(ctx context.Context, tx pgx.Tx, leadID string) (string, int64, error) {
	var note string
	var eventID int64
	err := tx.QueryRow(ctx, `SELECT coalesce(latest.note,''), coalesce(latest.event_id, original.id, 0)
		FROM (SELECT 1) singleton
		LEFT JOIN LATERAL (
			SELECT e.note, s.event_id FROM office_followup_signals s
			JOIN office_lead_events e ON e.id = s.event_id
			WHERE s.lead_id = $1 AND s.kind = 'customer_reply'
			AND e.payload->>'reply_needed' IS DISTINCT FROM 'false'
			ORDER BY s.occurred_at DESC, s.event_id DESC LIMIT 1
		) latest ON true
		LEFT JOIN LATERAL (
			SELECT id FROM office_lead_events WHERE lead_id = $1 AND action = 'created'
			ORDER BY id LIMIT 1
		) original ON latest.event_id IS NULL`, leadID).Scan(&note, &eventID)
	return note, eventID, err
}

func replyHistory(ctx context.Context, tx pgx.Tx, leadID string, currentEvent int64) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT note FROM (SELECT e.note,s.occurred_at,s.event_id FROM office_followup_signals s
		JOIN office_lead_events e ON e.id=s.event_id
		WHERE s.lead_id=$1 AND s.kind='customer_reply' AND e.payload->>'reply_needed' IS DISTINCT FROM 'false'
		AND (s.occurred_at,s.event_id)<(SELECT occurred_at,event_id FROM office_followup_signals WHERE event_id=$2)
		ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 11) recent ORDER BY occurred_at,event_id`, leadID, currentEvent)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func cancelFollowups(ctx context.Context, tx pgx.Tx, leadID string, signalID int64, reason string, now time.Time) (int64, error) {
	const query = `WITH cancelled AS (
		UPDATE office_followup_drafts d SET cancelled_at = $4
		FROM office_followup_signals trigger, office_followup_signals recorded
		WHERE d.lead_id = $1 AND d.cancelled_at IS NULL
		AND trigger.event_id = d.evidence_event_id AND recorded.event_id = $2
		AND ($3 = 'do_not_contact' OR (recorded.occurred_at,recorded.event_id) > (trigger.occurred_at,trigger.event_id))
		RETURNING d.id
	)
	INSERT INTO office_lead_events(lead_id,action,note,payload,created_at)
	SELECT $1,'followup_cancelled','待跟进草稿已撤销。',jsonb_build_object('draft_id',id,'reason',$3::text,'signal_id',$2::bigint),$4
	FROM cancelled`
	tag, err := tx.Exec(ctx, query, leadID, signalID, reason, now)
	return tag.RowsAffected(), err
}
