package office

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"pet-grooming-agent/internal/model"
)

// SetReplyModel sets the optional extractor before serving requests.
func (a *App) SetReplyModel(client *model.Client) {
	a.replyModel = client
}

type replyModelIntent struct {
	Status   string         `json:"status"`
	Topics   []model.Intent `json:"topics,omitempty"`
	PhotoTip string         `json:"photo_tip,omitempty"`
}

type replyModelSnapshot struct {
	contextText    string
	Intent         *replyModelIntent
	InputHash      string
	InboundEventID int64
}

func (s replyModelSnapshot) matches(other replyModelSnapshot) bool {
	if s.Intent == nil || other.Intent == nil {
		return s.Intent == nil && other.Intent == nil
	}
	return s.InputHash == other.InputHash && s.Intent.Status == other.Intent.Status && s.Intent.PhotoTip == other.Intent.PhotoTip && slices.Equal(s.Intent.Topics, other.Intent.Topics)
}

func replyExcerpt(lead Lead, latest string) string {
	if latest != "" {
		return strings.TrimSpace(latest)
	}
	return strings.TrimSpace(lead.Scenario + "\n" + lead.Goal)
}

func excerptHash(text string) string {
	hash := sha256.Sum256([]byte(text))
	return hex.EncodeToString(hash[:])
}

func (s replyModelSnapshot) applies(lead Lead, latest string) bool {
	return s.InputHash == "" || s.InputHash == s.hash(replyExcerpt(lead, latest))
}

func (s replyModelSnapshot) hash(text string) string {
	if s.contextText == "" {
		return excerptHash(text)
	}
	return "local:" + excerptHash(s.contextText+"\x00"+text)
}

func recentCreativeContext(history []string) string {
	if len(history) > 2 {
		history = history[len(history)-2:]
	}
	var selected []string
	for _, previous := range history {
		if !safePhotoQuestion(previous) || len(previous) > 1200 || !creativeInquiry(previous) {
			selected = nil
			continue
		}
		selected = append(selected, previous)
	}
	return strings.Join(selected, "\n")
}

func (s replyModelSnapshot) suggestsRawFiles(lead Lead, latest string) bool {
	return s.InputHash != "" && s.applies(lead, latest) && s.Intent != nil && s.Intent.Status == "used" &&
		slices.Contains(s.Intent.Topics, model.IntentRawFiles)
}

// Read the current excerpt in a brief read-only transaction, then release all
// SQL resources before invoking the explicitly requested provider.
func (a *App) extractReplyModel(ctx context.Context, id string) (replyModelSnapshot, error) {
	text, snapshot, err := a.captureReplyExcerpt(ctx, id)
	if err != nil || snapshot.Intent != nil {
		return snapshot, err
	}
	// Multiple tabs asking about the same current excerpt share extraction.
	// Their separate writes still use each request's own idempotency receipt.
	result, _, _ := a.replyModelRequests.Do("extract\x00"+id+"\x00"+snapshot.InputHash, func() (any, error) {
		return a.extractIntent(ctx, text, snapshot.contextText), nil
	})
	snapshot.Intent = result.(*replyModelIntent)
	return snapshot, nil
}

func (a *App) extractIntent(ctx context.Context, text, previous string) *replyModelIntent {
	if a.replyModel.LocalPhotoEnabled() && safePhotoQuestion(text) && (creativeInquiry(text) || previous != "" && includesAny(text, "哪", "怎么", "能不能", "可以吗", "还是", "别", "换成", "改成", "摆", "放", "好看", "方向", "构图")) {
		topic, tip, err := a.replyModel.PhotoTip(ctx, text, previous)
		if err != nil {
			return &replyModelIntent{Status: model.Failure(err)}
		}
		if !safePhotoTip(tip) || !relevantTip(text, tip) {
			return &replyModelIntent{Status: "invalid_output"}
		}
		return &replyModelIntent{Status: "used", Topics: []model.Intent{topic}, PhotoTip: tip}
	}
	extraction, modelErr := a.replyModel.Extract(ctx, text)
	intent := &replyModelIntent{Status: model.Failure(modelErr)}
	if modelErr == nil {
		intent.Status = "used"
		for _, topic := range extraction.Topics {
			intent.Topics = append(intent.Topics, topic.Intent)
		}
		slices.Sort(intent.Topics)
	}
	return intent
}

// Only replace generic clarifications or broad creative tips. Never change a decision backed by
// published terms, a prior appointment, or a refusal to contact.
func (s replyModelSnapshot) assist(lead Lead, latest string, basis *replyBasis) {
	generic := basis.Route == "need_info" && slices.Equal(basis.MissingFields, []string{"service"})
	creative := basis.generalCreative && basis.Route == "ready" && len(basis.MissingFields) == 0
	if (!generic && !creative) || len(basis.References) != 0 || s.Intent == nil || s.Intent.Status != "used" || s.InputHash == "" || !s.applies(lead, latest) {
		return
	}
	question := replyExcerpt(lead, latest)
	if !s.Intent.photoOnly() || !safePhotoQuestion(question) {
		return
	}
	if !safePhotoTip(s.Intent.PhotoTip) || !relevantTip(question, s.Intent.PhotoTip) {
		return
	}
	basis.Reply = s.Intent.PhotoTip
	basis.MissingFields = []string{}
	basis.Route = "ready"
}

func (a *App) captureReplyExcerpt(ctx context.Context, id string) (string, replyModelSnapshot, error) {
	var snapshot replyModelSnapshot
	tx, err := a.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return "", snapshot, err
	}
	defer tx.Rollback(ctx)
	lead, err := loadReplyLead(ctx, tx, id, false)
	if err != nil {
		return "", snapshot, err
	}
	if lead.Status == "closed" {
		return "", snapshot, conflict("lead_closed", "该咨询已结束，请先核对办理状态。")
	}
	if err := ensureInboxNotPaused(ctx, tx, id); err != nil {
		return "", snapshot, err
	}
	latest, inboundID, err := latestReplyInput(ctx, tx, id)
	if err != nil {
		return "", snapshot, err
	}
	text := replyExcerpt(lead, latest)
	if latest != "" && a.replyModel.LocalPhotoEnabled() && safePhotoQuestion(text) {
		history, err := replyHistory(ctx, tx, id, inboundID)
		if err != nil {
			return "", snapshot, err
		}
		if len(history) < 2 {
			history = append([]string{lead.Scenario}, history...)
		}
		snapshot.contextText = recentCreativeContext(history)
	}
	snapshot.InputHash, snapshot.InboundEventID = snapshot.hash(text), inboundID
	if lead.Status == "handoff" || replyCanUseRulesOnly(text) {
		snapshot.Intent = &replyModelIntent{Status: "rule_only"}
	} else {
		saved, _, err := loadReply(ctx, tx, id)
		if err != nil {
			return "", snapshot, err
		}
		if saved != nil && saved.ModelIntent != nil && saved.ModelIntent.Status == "used" && saved.modelInputHash == snapshot.InputHash {
			snapshot.Intent = saved.ModelIntent
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", snapshot, err
	}
	return text, snapshot, nil
}

type replyReceiptData struct {
	status int
	data   []byte
}

// Check for a completed receipt before transmitting a repeated request to the
// provider. The regular transaction still serializes state writes across desk
// instances. In-process duplicate requests also share the same provider call.
func (a *App) modelReply(ctx context.Context, id string, req replyGenerateRequest) (replyReceiptData, error) {
	result := a.replyModelRequests.DoChan("request\x00"+id+"\x00"+req.RequestKey, func() (any, error) {
		receipt, found, err := a.replayModelReply(ctx, id, req)
		if err != nil || found {
			return receipt, err
		}
		snapshot, err := a.extractReplyModel(ctx, id)
		if err != nil {
			return replyReceiptData{}, err
		}
		return a.commitReply(ctx, id, req, snapshot)
	})
	select {
	case <-ctx.Done():
		return replyReceiptData{}, ctx.Err()
	case result := <-result:
		if result.Err != nil {
			return replyReceiptData{}, result.Err
		}
		return result.Val.(replyReceiptData), nil
	}
}

func (a *App) replayModelReply(ctx context.Context, id string, req replyGenerateRequest) (replyReceiptData, bool, error) {
	var receipt replyReceiptData
	var fingerprint []byte
	err := a.pool.QueryRow(ctx, "SELECT fingerprint,status,body FROM office_receipts WHERE scope=$1 AND request_key=$2",
		replyGenerateScope(id), req.RequestKey).Scan(&fingerprint, &receipt.status, &receipt.data)
	if errors.Is(err, pgx.ErrNoRows) {
		return receipt, false, nil
	}
	if err != nil {
		return receipt, false, err
	}
	data, err := json.Marshal(req)
	if err != nil {
		return receipt, false, err
	}
	hash := sha256.Sum256(data)
	if !bytes.Equal(fingerprint, hash[:]) {
		return receipt, false, conflict("idempotency_conflict", "这个请求编号已有不同内容。")
	}
	return receipt, true, nil
}
