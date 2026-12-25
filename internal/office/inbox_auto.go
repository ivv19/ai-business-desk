package office

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/knowledge"
)

const autoReplySchema = `
CREATE TABLE IF NOT EXISTS office_reply_jobs (
	lead_id text PRIMARY KEY REFERENCES office_leads(id),
	event_id bigint NOT NULL REFERENCES office_lead_events(id),
	ready_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS office_reply_jobs_ready ON office_reply_jobs(ready_at,lead_id);
`

const inboxReplyBatch = 8

func enqueueInboxReply(ctx context.Context, tx pgx.Tx, leadID string, eventID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO office_reply_jobs(lead_id,event_id,ready_at)
		SELECT $1,$2,clock_timestamp()+interval '1200 milliseconds'
		WHERE NOT EXISTS(SELECT 1 FROM office_inbox_pauses WHERE lead_id=$1)
		AND NOT EXISTS(SELECT 1 FROM office_wechat_threads WHERE lead_id=$1 AND (owner_paused OR native_paused))
		AND NOT EXISTS(SELECT 1 FROM office_followup_signals WHERE lead_id=$1 AND kind='do_not_contact')
		ON CONFLICT (lead_id) DO UPDATE SET event_id=excluded.event_id,
			ready_at=LEAST(office_reply_jobs.ready_at,excluded.ready_at)
		WHERE office_reply_jobs.event_id < excluded.event_id`, leadID, eventID)
	return err
}

type inboxReplyJob struct {
	LeadID  string
	EventID int64
}

// RunInboxReplies prepares drafts from persisted inbound events while the
// desk is running. This worker uses approved knowledge and local rules.
func (a *App) RunInboxReplies(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		batch, cancel := context.WithTimeout(ctx, 8*time.Second)
		err := a.prepareInboxReplyBatch(batch)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("inbox draft batch failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) prepareInboxReplyBatch(ctx context.Context) error {
	rows, err := a.pool.Query(ctx, `SELECT lead_id,event_id FROM office_reply_jobs
		WHERE ready_at <= now() ORDER BY ready_at, lead_id LIMIT $1`, inboxReplyBatch)
	if err != nil {
		return err
	}
	jobs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[inboxReplyJob])
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if err := a.prepareInboxReply(ctx, job); err != nil {
			if ctx.Err() != nil {
				return err
			}
			slog.Warn("inbox draft job will retry", "error", err)
			_, err = a.pool.Exec(ctx, `UPDATE office_reply_jobs SET ready_at=clock_timestamp()+interval '10 seconds'
				WHERE lead_id=$1 AND event_id=$2`, job.LeadID, job.EventID)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) prepareInboxReply(ctx context.Context, job inboxReplyJob) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	lead, err := loadReplyLead(ctx, tx, job.LeadID, true)
	if err != nil {
		return err
	}
	// Inbound writers also lock the lead first. Consume only the observed
	// event. A newer queue row or an already completed job survives untouched.
	claim, err := tx.Exec(ctx, `DELETE FROM office_reply_jobs WHERE lead_id=$1 AND event_id=$2 AND ready_at<=now()`, lead.ID, job.EventID)
	if err != nil {
		return err
	}
	if claim.RowsAffected() == 0 || lead.Status == "handoff" || lead.Status == "closed" {
		return tx.Commit(ctx)
	}
	var stopped bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM office_followup_signals
		WHERE lead_id=$1 AND kind='do_not_contact')
		OR EXISTS (SELECT 1 FROM office_inbox_pauses WHERE lead_id=$1)
		OR EXISTS (SELECT 1 FROM office_wechat_threads WHERE lead_id=$1 AND (owner_paused OR native_paused))`, lead.ID).Scan(&stopped); err != nil {
		return err
	}
	if stopped {
		return tx.Commit(ctx)
	}
	existing, _, err := loadReply(ctx, tx, lead.ID)
	if err != nil {
		return err
	}
	if existing != nil && existing.InboundEventID == job.EventID {
		return tx.Commit(ctx)
	}
	if err := knowledge.Lock(ctx, tx, knowledge.DefaultScope); err != nil {
		return err
	}
	basis, inboundID, _, err := deriveReply(ctx, tx, lead, replyModelSnapshot{})
	if err != nil {
		return err
	}
	if inboundID == job.EventID && basis.Route != "no_reply" {
		if _, err := createReplyDraft(ctx, tx, lead, basis, replyModelSnapshot{}, inboundID, true); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
