package office

import (
	"context"
	"encoding/json"
	"time"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS office_services (
	id boolean PRIMARY KEY DEFAULT true CHECK (id),
	draft jsonb NOT NULL,
	published jsonb,
	next_version integer NOT NULL DEFAULT 2
);
CREATE TABLE IF NOT EXISTS office_service_versions (
	version integer PRIMARY KEY,
	body jsonb NOT NULL,
	published_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS office_leads (
	id text PRIMARY KEY,
	contact text NOT NULL,
	scenario text NOT NULL,
	goal text NOT NULL,
	preferred_time text NOT NULL,
	source text NOT NULL,
	content_id text NOT NULL,
	origin_ref text NOT NULL,
	owner text NOT NULL DEFAULT '',
	status text NOT NULL DEFAULT 'new'
		CHECK (status IN ('new','needs_info','qualified','handoff','scheduled','cancelled','completed','closed')),
	appointment_status text NOT NULL DEFAULT 'none'
		CHECK (appointment_status IN ('none','scheduled','cancelled','completed')),
	pilot_status text NOT NULL DEFAULT 'none'
		CHECK (pilot_status IN ('none','invited','accepted','declined','activated')),
	scheduled_at timestamptz,
	duration integer NOT NULL DEFAULT 30 CHECK (duration BETWEEN 5 AND 480),
	is_test boolean NOT NULL DEFAULT false,
	amount_minor bigint NOT NULL DEFAULT 0 CHECK (amount_minor >= 0),
	created_at timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS office_leads_recent ON office_leads (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS office_leads_appointments ON office_leads (scheduled_at)
	WHERE appointment_status IN ('scheduled','completed');
ALTER TABLE office_leads ADD COLUMN IF NOT EXISTS source_evidence text NOT NULL DEFAULT 'unknown'
	CHECK (source_evidence IN ('unknown','self_reported','operator_recorded'));
ALTER TABLE office_leads ADD COLUMN IF NOT EXISTS content_evidence text NOT NULL DEFAULT 'unknown'
	CHECK (content_evidence IN ('unknown','visitor_provided','operator_recorded'));
UPDATE office_leads SET content_evidence = CASE
	WHEN source_evidence = 'self_reported' THEN 'visitor_provided'
	ELSE 'operator_recorded' END
	WHERE content_evidence = 'unknown' AND content_id <> ''
		AND source_evidence IN ('self_reported','operator_recorded');
CREATE INDEX IF NOT EXISTS office_leads_content ON office_leads (content_id)
	WHERE NOT is_test AND content_id <> '';
ALTER TABLE office_leads ADD COLUMN IF NOT EXISTS service_version integer NOT NULL DEFAULT 0
	CHECK (service_version >= 0);
CREATE TABLE IF NOT EXISTS office_lead_events (
	id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	lead_id text NOT NULL REFERENCES office_leads (id),
	action text NOT NULL,
	note text NOT NULL,
	payload jsonb NOT NULL DEFAULT '{}',
	created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS office_lead_events_lead ON office_lead_events (lead_id, id);
CREATE TABLE IF NOT EXISTS office_inquiry_replies (
	lead_id text PRIMARY KEY REFERENCES office_leads (id),
	lead_revision timestamptz NOT NULL,
	body jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS office_receipts (
	scope text NOT NULL,
	request_key text NOT NULL,
	fingerprint bytea NOT NULL,
	status integer NOT NULL,
	body bytea NOT NULL,
	created_at timestamptz NOT NULL DEFAULT now(),
	PRIMARY KEY(scope, request_key)
);
`

func (a *App) migrate(ctx context.Context) error {
	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109437)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, schemaSQL); err != nil {
		return err
	}
	initial := &Service{
		Title:       "AI 接待与预约流程诊断",
		Summary:     "带一个实际接待场景，和我们一起梳理从客户来问到确认下一步的流程。",
		Audience:    "独立接单者、工作室和小型专业服务团队",
		Deliverable: "一次 30 分钟沟通和一页流程建议",
		Price:       "提交后确认费用",
		Duration:    30,
		Version:     1,
		UpdatedAt:   time.Now().UTC(),
	}
	data, err := json.Marshal(initial)
	if err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `INSERT INTO office_services(id,draft,published)
		VALUES (TRUE,$1,$1) ON CONFLICT (id) DO NOTHING`, data)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 1 {
		if _, err := tx.Exec(ctx, "INSERT INTO office_service_versions(version,body) VALUES (1,$1)", data); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
