package office

import (
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const inboxPageSize = 24

type inboxConversation struct {
	ID             string    `json:"id"`
	Contact        string    `json:"contact"`
	Source         string    `json:"source"`
	Status         string    `json:"status"`
	Owner          string    `json:"owner,omitempty"`
	Queue          string    `json:"queue"`
	Reason         string    `json:"reason"`
	Priority       string    `json:"priority"`
	PriorityReason string    `json:"priority_reason,omitempty"`
	Preview        string    `json:"preview"`
	UpdatedAt      time.Time `json:"updated_at"`
	IsTest         bool      `json:"is_test"`
	WeChatChannel  bool      `json:"wechat_channel"`
	OwnerPaused    bool      `json:"owner_paused"`
	Unread         bool      `json:"unread"`
	SeenThrough    string    `json:"seen_through"`
	priorityRank   int16
}

var inboxPriorityNames = [...]string{"normal", "high", "urgent"}

type inboxList struct {
	Items      []inboxConversation `json:"items"`
	NextCursor string              `json:"next_cursor"`
	Version    string              `json:"version"`
}

type inboxUpdate struct {
	Version    string   `json:"version"`
	ChangedIDs []string `json:"changed_ids"`
	Reset      bool     `json:"reset"`
}

type inboxMessage struct {
	ID        string    `json:"id"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type inboxDetail struct {
	Conversation inboxConversation   `json:"conversation"`
	Messages     []inboxMessage      `json:"messages"`
	NextCursor   string              `json:"next_cursor"`
	Draft        *replyDraft         `json:"draft"`
	WeChat       *wechatConversation `json:"wechat,omitempty"`
}

func (a *App) registerInbox(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/owner/inbox", a.RequireOwner(a.listInbox))
	mux.HandleFunc("GET /api/owner/inbox/updates", a.RequireOwner(a.inboxUpdates))
	mux.HandleFunc("GET /api/owner/inbox/{id}", a.RequireOwner(a.getInboxConversation))
	mux.HandleFunc("PUT /api/owner/inbox/{id}/seen", a.RequireOwner(a.markInboxSeen))
	mux.HandleFunc("PUT /api/owner/inbox/{id}/pause", a.RequireOwner(a.setInboxPause))
	mux.HandleFunc("POST /api/owner/inbox/{id}/sent", a.RequireOwner(a.recordInboxSent))
}

const inboxColumns = `l.id,l.contact,l.source,l.status,l.owner,t.attention,t.reason,t.preview,t.updated_at,l.is_test,t.incoming_id,t.seen_id,
	t.priority,t.priority_reason,EXISTS(SELECT 1 FROM office_wechat_threads w WHERE w.lead_id=l.id),
	EXISTS(SELECT 1 FROM office_inbox_pauses p WHERE p.lead_id=l.id)`

func scanInboxConversation(row rowScanner) (inboxConversation, error) {
	var c inboxConversation
	var attention bool
	var incoming, seen int64
	err := row.Scan(&c.ID, &c.Contact, &c.Source, &c.Status, &c.Owner, &attention, &c.Reason, &c.Preview, &c.UpdatedAt, &c.IsTest, &incoming, &seen,
		&c.priorityRank, &c.PriorityReason, &c.WeChatChannel, &c.OwnerPaused)
	c.Queue = "handled"
	if attention {
		c.Queue = "attention"
	}
	c.Priority = "normal"
	if c.priorityRank >= 0 && int(c.priorityRank) < len(inboxPriorityNames) {
		c.Priority = inboxPriorityNames[c.priorityRank]
	}
	c.Unread = incoming > seen
	c.SeenThrough = strconv.FormatInt(incoming, 10)
	return c, err
}

func inboxLimit(r *http.Request, max int) (int, error) {
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > max {
			return 0, badInput("分页范围无效。")
		}
		return n, nil
	}
	return inboxPageSize, nil
}

func inboxCursor(c inboxConversation) string {
	key := strconv.Itoa(int(c.priorityRank)) + "/" + strconv.FormatBool(c.Queue == "attention") + "/" + strconv.FormatInt(c.UpdatedAt.UnixMicro(), 10) + "/" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

type inboxPosition struct {
	priority  int16
	attention bool
	updatedAt *time.Time
	id        string
}

func decodeInboxCursor(raw string) (inboxPosition, error) {
	var cursor inboxPosition
	problem := badInput("会话分页标记无效。")
	if len(raw) > 160 {
		return cursor, problem
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	parts := strings.Split(string(data), "/")
	if len(parts) == 3 {
		parts = append([]string{"0"}, parts...)
	}
	if err != nil || len(parts) != 4 || !validKey(parts[3]) {
		return cursor, problem
	}
	priority, rankErr := strconv.ParseInt(parts[0], 10, 16)
	attention, flagErr := strconv.ParseBool(parts[1])
	micro, timeErr := strconv.ParseInt(parts[2], 10, 64)
	if rankErr != nil || priority < 0 || priority >= int64(len(inboxPriorityNames)) || flagErr != nil || timeErr != nil {
		return cursor, problem
	}
	at := time.UnixMicro(micro)
	return inboxPosition{priority: int16(priority), attention: attention, updatedAt: &at, id: parts[3]}, nil
}

func (a *App) listInbox(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	if state == "" {
		state = "all"
	}
	q := r.URL.Query().Get("q")
	if !slices.Contains([]string{"all", "attention", "handled"}, state) || !trimField(&q, 120) {
		respondError(w, badInput("请检查会话范围和搜索词。"))
		return
	}
	priority := -1
	if raw := r.URL.Query().Get("priority"); raw != "" {
		priority = slices.Index(inboxPriorityNames[:], raw)
		if priority == -1 {
			respondError(w, badInput("请选择有效的紧急程度。"))
			return
		}
	}
	unread := false
	if raw := r.URL.Query().Get("unread"); raw != "" {
		var err error
		unread, err = strconv.ParseBool(raw)
		if err != nil {
			respondError(w, badInput("未读筛选值无效。"))
			return
		}
	}
	limit, err := inboxLimit(r, 50)
	if err != nil {
		respondError(w, err)
		return
	}
	var cursor inboxPosition
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		cursor, err = decodeInboxCursor(raw)
		if err != nil {
			respondError(w, err)
			return
		}
	}

	ctx := r.Context()
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	result := inboxList{Items: []inboxConversation{}}
	if err := tx.QueryRow(ctx, `SELECT version::text FROM office_inbox_clock WHERE id`).Scan(&result.Version); err != nil {
		respondError(w, err)
		return
	}
	rows, err := tx.Query(ctx, `SELECT `+inboxColumns+`
		FROM office_inbox_threads t JOIN office_leads l ON l.id=t.lead_id
		WHERE ($1='all' OR t.attention=($1='attention'))
		AND ($2='' OR strpos(lower(concat_ws(' ',l.contact,l.id,l.source,l.scenario,l.goal,l.owner,t.preview)),lower($2))>0)
		AND ($3::timestamptz IS NULL OR (t.priority,t.attention,t.updated_at,t.lead_id)<($4,$5,$3,$6))
		AND ($7::smallint=-1 OR t.priority=$7)
		AND (NOT $8 OR t.incoming_id>t.seen_id)
		ORDER BY t.priority DESC,t.attention DESC,t.updated_at DESC,t.lead_id DESC LIMIT $9`,
		state, q, cursor.updatedAt, cursor.priority, cursor.attention, cursor.id, int16(priority), unread, limit+1)
	if err != nil {
		respondError(w, err)
		return
	}
	result.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (inboxConversation, error) {
		return scanInboxConversation(row)
	})
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		result.NextCursor = inboxCursor(result.Items[limit-1])
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *App) inboxUpdates(w http.ResponseWriter, r *http.Request) {
	var after *int64
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			respondError(w, badInput("会话更新标记无效。"))
			return
		}
		after = &n
	}
	const maxChanges = 100
	var version int64
	result := inboxUpdate{}
	err := a.pool.QueryRow(r.Context(), `SELECT version,ARRAY(
		SELECT lead_id FROM office_inbox_threads WHERE revision>$1::bigint ORDER BY revision LIMIT $2
	) FROM office_inbox_clock WHERE id`, after, maxChanges+1).Scan(&version, &result.ChangedIDs)
	if err != nil {
		respondError(w, err)
		return
	}
	result.Version = strconv.FormatInt(version, 10)
	if len(result.ChangedIDs) > maxChanges || after != nil && *after > version {
		result.Reset = true
		result.ChangedIDs = []string{}
	}
	writeJSON(w, http.StatusOK, result)
}

const inboxMessages = `SELECT e.id,
	CASE e.action
		WHEN 'created' THEN 'customer'
		WHEN 'followup_customer_reply' THEN 'customer'
		WHEN 'reply_drafted' THEN CASE WHEN text.reply IS NOT NULL THEN 'agent' ELSE 'system' END
		WHEN 'inbox_reply_sent_manually' THEN 'operator'
		WHEN 'followup_quote_sent' THEN 'operator'
		WHEN 'agent_reply_sent' THEN 'agent'
		WHEN 'wechat_operator' THEN 'operator'
		WHEN 'wechat_accepted' THEN 'operator'
		ELSE 'system'
	END,
	CASE e.action
		WHEN 'created' THEN CASE WHEN e.payload->>'reply_needed'='false' THEN 'acknowledged'
			WHEN l.source_evidence='operator_recorded' OR l.is_test THEN 'recorded' ELSE 'inquiry' END
		WHEN 'followup_customer_reply' THEN CASE WHEN e.payload->>'skip_draft'='true' THEN 'recorded'
			WHEN e.payload->>'reply_needed'='false' THEN 'acknowledged'
			WHEN e.payload->>'evidence_source'='wechat_api' THEN 'inquiry' ELSE 'recorded' END
		WHEN 'reply_drafted' THEN CASE WHEN text.reply IS NULL THEN 'legacy_draft' WHEN e.payload->>'route'='handoff' THEN 'handoff'
			WHEN e.payload->>'automatic'='true' THEN 'auto_draft' ELSE 'draft' END
		WHEN 'reply_approved' THEN 'approved_unsent'
		WHEN 'reply_handoff' THEN 'handoff'
		WHEN 'inbox_reply_sent_manually' THEN 'sent_manually'
		WHEN 'followup_quote_sent' THEN 'quote_recorded'
		WHEN 'agent_reply_sent' THEN 'agent_sent'
		WHEN 'wechat_operator' THEN e.action
		WHEN 'wechat_accepted' THEN e.action
		WHEN 'wechat_queued' THEN e.action
		WHEN 'wechat_failed' THEN e.action
		WHEN 'wechat_uncertain' THEN e.action
		WHEN 'wechat_cancelled' THEN e.action
		WHEN 'wechat_paused' THEN e.action
		WHEN 'wechat_resumed' THEN e.action
		WHEN 'inbox_paused' THEN e.action
		WHEN 'inbox_resumed' THEN e.action
		ELSE 'do_not_contact'
	END,
	CASE WHEN e.action='created' THEN l.scenario
		WHEN e.action IN ('reply_drafted','inbox_reply_sent_manually','agent_reply_sent','wechat_accepted') THEN COALESCE(text.reply,e.note)
		ELSE e.note END,
	COALESCE((e.payload->>'occurred_at')::timestamptz,e.created_at)
	FROM office_lead_events e JOIN office_leads l ON l.id=e.lead_id
	LEFT JOIN office_inquiry_replies d ON d.lead_id=e.lead_id AND d.body->>'id'=e.payload->>'draft_id'
	CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(e.payload->>'reply',''),NULLIF(d.body->>'reply','')) AS reply) text
	WHERE e.lead_id=$1 AND ($2::bigint=0 OR e.id<$2)
	AND e.action IN ('created','followup_customer_reply','reply_drafted','reply_approved','reply_handoff',
		'inbox_reply_sent_manually','followup_quote_sent','agent_reply_sent','followup_do_not_contact','inbox_paused','inbox_resumed',
		'wechat_operator','wechat_accepted','wechat_queued','wechat_failed','wechat_uncertain','wechat_cancelled','wechat_paused','wechat_resumed')
	ORDER BY e.id DESC LIMIT $3`

func (a *App) getInboxConversation(w http.ResponseWriter, r *http.Request) {
	limit, err := inboxLimit(r, 60)
	if err != nil {
		respondError(w, err)
		return
	}
	var before int64
	if raw := r.URL.Query().Get("before"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before < 1 {
			respondError(w, badInput("消息分页标记无效。"))
			return
		}
	}
	ctx, id := r.Context(), r.PathValue("id")
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		respondError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var result inboxDetail
	result.Conversation, err = scanInboxConversation(tx.QueryRow(ctx, `SELECT `+inboxColumns+`
		FROM office_inbox_threads t JOIN office_leads l ON l.id=t.lead_id WHERE t.lead_id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		err = missing("没有找到这段对话。")
	}
	if err != nil {
		respondError(w, err)
		return
	}
	rows, err := tx.Query(ctx, inboxMessages, id, before, limit+1)
	if err != nil {
		respondError(w, err)
		return
	}
	result.Messages, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (inboxMessage, error) {
		var m inboxMessage
		var id int64
		err := row.Scan(&id, &m.Role, &m.Status, &m.Text, &m.CreatedAt)
		m.ID = strconv.FormatInt(id, 10)
		return m, err
	})
	if err == nil && before == 0 {
		result.Draft, _, err = loadReply(ctx, tx, id)
		if result.Draft != nil {
			// The review route validates the draft against current facts before offering actions.
			result.Draft.BasisCurrent = false
			result.Draft.Actions = []string{}
		}
		if err == nil {
			result.WeChat, err = a.readWeChatConversation(ctx, tx, result.Conversation, result.Draft)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		respondError(w, err)
		return
	}
	if len(result.Messages) > limit {
		result.Messages = result.Messages[:limit]
		result.NextCursor = result.Messages[limit-1].ID
	}
	slices.Reverse(result.Messages)
	writeJSON(w, http.StatusOK, result)
}
