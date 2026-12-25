package studio

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func schedule(draft *Draft, value string, now time.Time) error {
	if draft.Status != "approved" {
		return errors.New("请先审核内容再排期")
	}
	at, err := time.Parse(time.RFC3339, value)
	if err != nil || at.Year() < 2000 || at.Year() > 2200 {
		return errors.New("请填写有效的未来发布时间")
	}
	if draft.ScheduledAt != nil && draft.ScheduledAt.Equal(at) {
		return nil
	}
	if !at.After(now) {
		return errors.New("请选择仍未到达的发布时间")
	}
	at = at.UTC()
	draft.ScheduledAt, draft.PublicationFailure = &at, ""
	return nil
}

func recordPublicationFailure(draft *Draft, reason string) error {
	if draft.Status != "approved" || draft.ScheduledAt == nil {
		return errors.New("只有已排期且待登记发布的内容可以记录失败")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > 500 || strings.ContainsRune(reason, 0) {
		return errors.New("请填写发布失败原因，最多 500 字")
	}
	draft.PublicationFailure = reason
	return nil
}

type publicationItem struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Channel            string     `json:"channel"`
	ScheduledAt        *time.Time `json:"scheduled_at"`
	PublicationFailure string     `json:"publication_failure,omitempty"`
	State              string     `json:"state"`
}

func publicationState(draft Draft, now time.Time) string {
	switch {
	case draft.ScheduledAt == nil:
		return ""
	case draft.PublicationFailure != "":
		return "failed"
	case !now.Before(draft.ScheduledAt.Add(24 * time.Hour)):
		return "overdue"
	case !now.Before(*draft.ScheduledAt):
		return "due"
	default:
		return "scheduled"
	}
}

func (s *Studio) publicationQueue(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `
		SELECT data FROM desk_content
		WHERE data->>'status' = 'approved' AND data->>'scheduled_at' IS NOT NULL
		ORDER BY (data->>'publication_failure' IS NULL), data->>'scheduled_at', id
		LIMIT 100`)
	if err != nil {
		fail(w, http.StatusInternalServerError, "发布排期暂时无法读取")
		return
	}
	defer rows.Close()
	now := time.Now().UTC()
	items := make([]publicationItem, 0)
	for rows.Next() {
		draft, err := scan(rows)
		if err != nil {
			fail(w, http.StatusInternalServerError, "发布排期暂时无法读取")
			return
		}
		items = append(items, publicationItem{
			ID: draft.ID, Title: draft.Title, Channel: draft.Channel, ScheduledAt: draft.ScheduledAt,
			PublicationFailure: draft.PublicationFailure, State: publicationState(draft, now),
		})
	}
	if rows.Err() != nil {
		fail(w, http.StatusInternalServerError, "发布排期暂时无法读取")
		return
	}
	reply(w, http.StatusOK, items)
}
