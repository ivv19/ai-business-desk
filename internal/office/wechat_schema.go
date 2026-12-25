package office

import "context"

const wechatSchema = `
CREATE TABLE IF NOT EXISTS office_wechat_sync (
	account text PRIMARY KEY,
	cursor text NOT NULL DEFAULT '',
	callback_token text NOT NULL,
	notified_at timestamptz NOT NULL,
	ready_at timestamptz,
	revision bigint NOT NULL DEFAULT 1,
	failures integer NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS office_wechat_threads (
	account text NOT NULL,
	customer text NOT NULL,
	lead_id text NOT NULL UNIQUE REFERENCES office_leads(id),
	simulated boolean NOT NULL,
	last_customer_at timestamptz,
	last_customer_event bigint REFERENCES office_lead_events(id),
	owner_paused boolean NOT NULL DEFAULT false,
	native_paused boolean NOT NULL DEFAULT false,
	native_changed_at timestamptz,
	PRIMARY KEY (account, customer)
);
CREATE TABLE IF NOT EXISTS office_wechat_messages (
	account text NOT NULL,
	message_id text NOT NULL,
	lead_id text REFERENCES office_leads(id),
	origin smallint NOT NULL,
	sent_at timestamptz NOT NULL,
	PRIMARY KEY (account,message_id)
);
CREATE INDEX IF NOT EXISTS office_wechat_message_quota ON office_wechat_messages(lead_id,sent_at)
	WHERE origin=5;
CREATE TABLE IF NOT EXISTS office_wechat_outbox (
	id text PRIMARY KEY,
	lead_id text NOT NULL REFERENCES office_leads(id),
	draft_id text NOT NULL UNIQUE,
	inbound_event_id bigint NOT NULL REFERENCES office_lead_events(id),
	status text NOT NULL CHECK (status IN ('queued','sending','accepted','failed','uncertain','cancelled')),
	provider_id text,
	provider_code integer,
	created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	attempted_at timestamptz,
	accepted_at timestamptz,
	UNIQUE(lead_id,inbound_event_id)
);
CREATE INDEX IF NOT EXISTS office_wechat_outbox_queue ON office_wechat_outbox(created_at,id)
	WHERE status='queued';
CREATE INDEX IF NOT EXISTS office_wechat_outbox_lead ON office_wechat_outbox(lead_id,created_at DESC);
CREATE INDEX IF NOT EXISTS office_wechat_outbox_provider ON office_wechat_outbox(provider_id)
	WHERE provider_id IS NOT NULL;
`

func (a *App) migrateWeChat(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109443)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, wechatSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
