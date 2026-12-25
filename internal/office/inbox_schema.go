package office

import "context"

const inboxSchema = `
CREATE TABLE IF NOT EXISTS office_inbox_clock (
	id boolean PRIMARY KEY DEFAULT true CHECK (id),
	version bigint NOT NULL DEFAULT 0
);
INSERT INTO office_inbox_clock(id) VALUES (true) ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS office_inbox_threads (
	lead_id text PRIMARY KEY REFERENCES office_leads(id),
	revision bigint NOT NULL,
	attention boolean NOT NULL,
	reason text NOT NULL,
	preview text NOT NULL,
	updated_at timestamptz NOT NULL,
	incoming_id bigint NOT NULL,
	seen_id bigint NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS office_inbox_threads_order ON office_inbox_threads (attention DESC,updated_at DESC,lead_id DESC);
CREATE INDEX IF NOT EXISTS office_inbox_threads_revision ON office_inbox_threads (revision);
ALTER TABLE office_inbox_threads ADD COLUMN IF NOT EXISTS priority smallint NOT NULL DEFAULT 0;
ALTER TABLE office_inbox_threads ADD COLUMN IF NOT EXISTS priority_reason text NOT NULL DEFAULT 'pending_backfill';
CREATE INDEX IF NOT EXISTS office_inbox_priority_order ON office_inbox_threads (priority DESC,attention DESC,updated_at DESC,lead_id DESC);

CREATE TABLE IF NOT EXISTS office_inbox_pauses (
	lead_id text PRIMARY KEY REFERENCES office_leads(id)
);

CREATE INDEX IF NOT EXISTS office_inbox_incoming ON office_lead_events (lead_id,id DESC)
	WHERE action IN ('created','followup_customer_reply');
CREATE INDEX IF NOT EXISTS office_inbox_outcome ON office_lead_events (lead_id,id DESC)
	WHERE action IN ('reply_drafted','reply_approved','reply_handoff','inbox_reply_sent_manually',
		'followup_quote_sent','agent_reply_sent','resume','followup_do_not_contact');
CREATE INDEX IF NOT EXISTS office_inbox_draft_sent ON office_lead_events (lead_id,(payload->>'draft_id'))
	WHERE action='inbox_reply_sent_manually';

CREATE OR REPLACE FUNCTION office_inbox_refresh(target text) RETURNS void LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
	next_revision bigint;
BEGIN
	UPDATE office_inbox_clock SET version=version+1 WHERE id RETURNING version INTO next_revision;
	INSERT INTO office_inbox_threads(lead_id,revision,attention,reason,preview,updated_at,incoming_id,priority,priority_reason)
	SELECT l.id,next_revision,state.reason IN ('new_message','pending_review','approved_unsent','handoff','wechat_failed','wechat_uncertain','wechat_cancelled'),
		state.reason,left(COALESCE(NULLIF(CASE
			WHEN state.reason IN ('new_message','pending_review','approved_unsent','handoff','wechat_failed','wechat_uncertain','wechat_cancelled') THEN request_event.note
			WHEN outcome.action IN ('inbox_reply_sent_manually','agent_reply_sent','followup_quote_sent','wechat_accepted')
				AND outcome.id>COALESCE(latest_customer.id,0) THEN outcome.message
			ELSE latest_customer.note
		END,''),l.scenario),160),
		GREATEST(l.updated_at,recent.created_at),COALESCE(incoming.id,0),
		CASE priority.reason WHEN 'customer_dispute' THEN 2 WHEN '' THEN 0 ELSE 1 END,priority.reason
	FROM office_leads l
	LEFT JOIN office_wechat_threads w ON w.lead_id=l.id
	LEFT JOIN office_inbox_pauses pause ON pause.lead_id=l.id
	LEFT JOIN LATERAL (
		SELECT id FROM office_lead_events WHERE lead_id=l.id
			AND action IN ('created','followup_customer_reply') ORDER BY id DESC LIMIT 1
	) incoming ON true
	LEFT JOIN LATERAL (
		SELECT e.id,e.note FROM office_followup_signals s JOIN office_lead_events e ON e.id=s.event_id
			WHERE s.lead_id=l.id AND s.kind='customer_reply' ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 1
	) latest_customer ON true
	LEFT JOIN LATERAL (
		SELECT COALESCE((
			SELECT s.event_id FROM office_followup_signals s JOIN office_lead_events e ON e.id=s.event_id
			WHERE s.lead_id=l.id AND s.kind='customer_reply' AND (e.payload->>'reply_needed') IS DISTINCT FROM 'false'
			ORDER BY s.occurred_at DESC,s.event_id DESC LIMIT 1
		),(
			SELECT id FROM office_lead_events WHERE lead_id=l.id AND action='created'
			AND (payload->>'reply_needed') IS DISTINCT FROM 'false' ORDER BY id DESC LIMIT 1
		)) AS id
	) request ON true
	LEFT JOIN office_lead_events request_event ON request_event.id=request.id
	LEFT JOIN office_followup_signals request_signal ON request_signal.event_id=request.id
	LEFT JOIN LATERAL (
		SELECT e.id,e.action,e.payload->>'route' AS route,COALESCE(NULLIF(e.payload->>'reply',''),e.note) AS message FROM office_lead_events e WHERE e.lead_id=l.id
			AND e.action IN ('reply_drafted','reply_approved','reply_handoff','inbox_reply_sent_manually',
				'followup_quote_sent','agent_reply_sent','resume','followup_do_not_contact',
				'wechat_accepted','wechat_failed','wechat_uncertain','wechat_cancelled')
			AND CASE e.action
				WHEN 'followup_do_not_contact' THEN true
				WHEN 'followup_quote_sent' THEN
					(COALESCE((e.payload->>'occurred_at')::timestamptz,e.created_at),e.id)>
					(COALESCE(request_signal.occurred_at,'-infinity'::timestamptz),COALESCE(request.id,0))
				WHEN 'wechat_accepted' THEN e.payload->>'inbound_event_id'=request.id::text
				WHEN 'wechat_failed' THEN e.payload->>'inbound_event_id'=request.id::text
				WHEN 'wechat_uncertain' THEN e.payload->>'inbound_event_id'=request.id::text
				WHEN 'wechat_cancelled' THEN e.payload->>'inbound_event_id'=request.id::text
				ELSE e.id>COALESCE(request.id,0)
			END
			ORDER BY (e.action='followup_do_not_contact') DESC,e.id DESC LIMIT 1
	) outcome ON true
	LEFT JOIN LATERAL (
		SELECT created_at FROM office_lead_events WHERE lead_id=l.id ORDER BY id DESC LIMIT 1
	) recent ON true
	CROSS JOIN LATERAL (
		SELECT CASE
			WHEN l.status IN ('closed','completed') THEN 'closed'
			WHEN outcome.action='followup_do_not_contact' THEN 'do_not_contact'
			WHEN l.status='handoff' OR outcome.action='reply_handoff' OR pause.lead_id IS NOT NULL OR w.owner_paused OR w.native_paused THEN 'handoff'
			WHEN outcome.action IN ('inbox_reply_sent_manually','followup_quote_sent') THEN 'operator_sent'
			WHEN outcome.action='agent_reply_sent' THEN 'agent_sent'
			WHEN outcome.action IN ('wechat_accepted','wechat_failed','wechat_uncertain','wechat_cancelled') THEN outcome.action
			WHEN outcome.action='reply_approved' THEN 'approved_unsent'
			WHEN outcome.action='reply_drafted' AND outcome.route='handoff' THEN 'handoff'
			WHEN outcome.action='reply_drafted' THEN 'pending_review'
			WHEN request.id IS NULL AND incoming.id IS NOT NULL THEN 'acknowledged'
			ELSE 'new_message'
		END AS reason
	) state
	CROSS JOIN LATERAL (
		SELECT COALESCE(NULLIF(request_event.note,''),CASE WHEN request_event.action='created' THEN l.scenario ELSE '' END) AS message
	) inquiry
	CROSS JOIN LATERAL (
		SELECT CASE
			WHEN state.reason IN ('new_message','pending_review','approved_unsent','handoff','wechat_failed','wechat_uncertain','wechat_cancelled')
				AND inquiry.message ~ '((我要|我想|我要求|我希望|我们要|请帮我|帮我|要求)[[:space:]]*(申请)?(全额|部分)?(退款|退钱|退定金|退押金|投诉|赔偿)|已经(向[^，。；！？]{1,8})?投诉|退款(一直|还|仍)没到|已经申请退款|隐私(被|遭)泄露|泄露了(我的|我们的)隐私)'
				THEN 'customer_dispute'
			WHEN state.reason='handoff' THEN 'handoff'
			WHEN state.reason='wechat_failed' THEN 'send_failed'
			WHEN state.reason='wechat_uncertain' THEN 'send_uncertain'
			WHEN state.reason='wechat_cancelled' THEN 'send_cancelled'
			WHEN state.reason='approved_unsent' THEN 'approved_unsent'
			ELSE ''
		END AS reason
	) priority
	WHERE l.id=target
	ON CONFLICT (lead_id) DO UPDATE SET revision=excluded.revision,attention=excluded.attention,reason=excluded.reason,
		preview=excluded.preview,updated_at=excluded.updated_at,incoming_id=excluded.incoming_id,
		priority=excluded.priority,priority_reason=excluded.priority_reason;
END;
$$;

CREATE OR REPLACE FUNCTION office_inbox_event_trigger() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
	PERFORM office_inbox_refresh(NEW.lead_id);
	RETURN NULL;
END;
$$;

DROP TRIGGER IF EXISTS office_inbox_refresh_on_event ON office_lead_events;
CREATE CONSTRAINT TRIGGER office_inbox_refresh_on_event AFTER INSERT ON office_lead_events
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION office_inbox_event_trigger();

SELECT office_inbox_refresh(l.id) FROM office_leads l
	LEFT JOIN office_inbox_threads t ON t.lead_id=l.id
	WHERE t.lead_id IS NULL OR t.priority_reason='pending_backfill';
ALTER TABLE office_inbox_threads ALTER COLUMN priority_reason SET DEFAULT '';
`

func (a *App) migrateInbox(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109441)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, inboxSchema); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
