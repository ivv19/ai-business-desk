package wechatkf

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	OriginCustomer = 3
	OriginEvent    = 4
	OriginServicer = 5
	syncPageSize   = 100
)

type Message struct {
	ID, OpenKFID, ExternalUserID string
	Kind, Text, Event            string
	FailedMsgID, RecallMsgID     string
	Origin, FailureType          int
	ChangeType, RejectSwitch     int
	SentAt                       time.Time
}

type SyncPage struct {
	NextCursor string
	HasMore    bool
	Messages   []Message
}

type wireText struct {
	Content string `json:"content"`
}

type wireEvent struct {
	Kind           string `json:"event_type"`
	OpenKFID       string `json:"open_kfid"`
	ExternalUserID string `json:"external_userid"`
	FailedMsgID    string `json:"fail_msgid"`
	RecallMsgID    string `json:"recall_msgid"`
	FailureType    int    `json:"fail_type"`
	ChangeType     int    `json:"change_type"`
	RejectSwitch   int    `json:"reject_switch"`
}

type wireMessage struct {
	ID             string     `json:"msgid"`
	OpenKFID       string     `json:"open_kfid"`
	ExternalUserID string     `json:"external_userid"`
	Kind           string     `json:"msgtype"`
	Text           *wireText  `json:"text"`
	Event          *wireEvent `json:"event"`
	Origin         int        `json:"origin"`
	SendTime       int64      `json:"send_time"`
}

func (c *Client) Sync(ctx context.Context, openKFID, token, cursor string) (SyncPage, error) {
	if !c.Allows(openKFID) || token != "" && !opaque(token, 128) || cursor != "" && !opaque(cursor, 64) {
		return SyncPage{}, &protocolError{kind: "invalid sync request"}
	}
	input := struct {
		OpenKFID string `json:"open_kfid"`
		Token    string `json:"token,omitempty"`
		Cursor   string `json:"cursor,omitempty"`
		Limit    int    `json:"limit"`
	}{openKFID, token, cursor, syncPageSize}
	var result struct {
		Cursor   string        `json:"next_cursor"`
		HasMore  *int          `json:"has_more"`
		Messages []wireMessage `json:"msg_list"`
	}
	if err := c.readOperation(ctx, "/cgi-bin/kf/sync_msg", input, &result); err != nil {
		return SyncPage{}, err
	}
	if result.HasMore == nil || (*result.HasMore != 0 && *result.HasMore != 1) || len(result.Messages) > syncPageSize ||
		(result.Cursor != "" && !opaque(result.Cursor, 64)) ||
		(*result.HasMore == 1 && (result.Cursor == "" || cursor == result.Cursor)) ||
		(len(result.Messages) != 0 && result.Cursor == "") {
		return SyncPage{}, &protocolError{kind: "invalid sync page"}
	}
	if result.Cursor == "" {
		result.Cursor = cursor
	}
	page := SyncPage{NextCursor: result.Cursor, HasMore: *result.HasMore == 1, Messages: make([]Message, 0, len(result.Messages))}
	for _, raw := range result.Messages {
		if item, ok := readMessage(openKFID, raw); ok {
			page.Messages = append(page.Messages, item)
		}
	}
	return page, nil
}

func readMessage(account string, raw wireMessage) (Message, bool) {
	if !opaque(raw.ID, 256) || !validID(raw.Kind, 64) || raw.SendTime <= 0 || raw.SendTime > 253402300799 {
		return Message{}, false
	}
	item := Message{ID: raw.ID, OpenKFID: raw.OpenKFID, ExternalUserID: raw.ExternalUserID,
		Kind: raw.Kind, Origin: raw.Origin, SentAt: time.Unix(raw.SendTime, 0).UTC()}
	switch raw.Origin {
	case OriginEvent:
		ev := raw.Event
		if raw.Kind != "event" || ev == nil || !validID(ev.Kind, 64) || ev.OpenKFID != "" && ev.OpenKFID != account ||
			raw.OpenKFID != "" && raw.OpenKFID != account {
			return Message{}, false
		}
		if ev.ExternalUserID != "" && !validID(ev.ExternalUserID, 128) {
			return Message{}, false
		}
		item.OpenKFID, item.ExternalUserID, item.Event = account, ev.ExternalUserID, ev.Kind
		item.FailureType, item.ChangeType, item.RejectSwitch = ev.FailureType, ev.ChangeType, ev.RejectSwitch
		if opaque(ev.FailedMsgID, 256) {
			item.FailedMsgID = ev.FailedMsgID
		}
		if opaque(ev.RecallMsgID, 256) {
			item.RecallMsgID = ev.RecallMsgID
		}
	case OriginCustomer, OriginServicer:
		if raw.Kind == "event" || raw.OpenKFID != account || !validID(raw.ExternalUserID, 128) {
			return Message{}, false
		}
		if raw.Kind == "text" && raw.Text != nil && utf8.ValidString(raw.Text.Content) &&
			!strings.ContainsRune(raw.Text.Content, 0) && len(raw.Text.Content) <= 16<<10 {
			item.Text = raw.Text.Content
		}
	default:
		return Message{}, false
	}
	return item, true
}

type sessionAddress struct {
	OpenKFID       string `json:"open_kfid"`
	ExternalUserID string `json:"external_userid"`
}

func (c *Client) ServiceState(ctx context.Context, openKFID, externalUserID string) (int, error) {
	if !c.Allows(openKFID) || !validID(externalUserID, 128) {
		return 0, &protocolError{kind: "invalid service state request"}
	}
	var result struct {
		State *int `json:"service_state"`
	}
	if err := c.readOperation(ctx, "/cgi-bin/kf/service_state/get", sessionAddress{openKFID, externalUserID}, &result); err != nil {
		return 0, err
	}
	if result.State == nil || *result.State < 0 || *result.State > 4 {
		return 0, &protocolError{kind: "invalid service state response"}
	}
	return *result.State, nil
}

// Send uses a caller-owned stable message ID and submits exactly one request.
// The receipt identifies platform acceptance; later events can record failure.
func (c *Client) Send(ctx context.Context, openKFID, externalUserID, msgID, text string) (string, error) {
	if !c.Allows(openKFID) || !validID(externalUserID, 128) || !validID(msgID, 32) ||
		len(text) > 2048 || strings.TrimSpace(text) == "" || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", &protocolError{kind: "preflight"}
	}
	token, err := c.exchange(ctx)
	if err != nil {
		return "", &protocolError{kind: "preflight", code: APIErrorCode(err)}
	}
	input := struct {
		OpenKFID string   `json:"open_kfid"`
		ToUser   string   `json:"touser"`
		ID       string   `json:"msgid"`
		Kind     string   `json:"msgtype"`
		Text     wireText `json:"text"`
	}{openKFID, externalUserID, msgID, "text", wireText{Content: text}}
	var result struct {
		ID string `json:"msgid"`
	}
	err = c.request(ctx, http.MethodPost, "/cgi-bin/kf/send_msg", url.Values{"access_token": {token}}, input, &result)
	if err != nil {
		code := APIErrorCode(err)
		if invalidAccessToken(err) {
			c.invalidate(token)
		}
		kind := "rejected"
		if code <= 0 || code == 95033 {
			kind = "uncertain"
		}
		return "", &protocolError{kind: kind, code: code}
	}
	if !opaque(result.ID, 256) {
		return "", &protocolError{kind: "uncertain"}
	}
	return result.ID, nil
}
