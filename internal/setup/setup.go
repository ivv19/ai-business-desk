package setup

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/experience"
	"pet-grooming-agent/internal/knowledge"
	"pet-grooming-agent/internal/model"
	"pet-grooming-agent/internal/reception"
)

// Service stores onboarding separately from the published service and lead records.
type Service struct {
	db         *pgxpool.Pool
	key        [32]byte
	trialModel *model.Client
}

func (s *Service) SetTrialModel(client *model.Client) {
	s.trialModel = client
}

type identity struct {
	Kind        string `json:"identity_kind"`
	DisplayName string `json:"display_name"`
	Business    string `json:"business"`
}

type state struct {
	Stage            string            `json:"stage"`
	Identity         identity          `json:"identity"`
	CanOpenWorkbench bool              `json:"can_open_workbench"`
	ConfigDraft      map[string]string `json:"config_draft"`
}

func New(ctx context.Context, db *pgxpool.Pool) (*Service, error) {
	service := &Service{db: db}
	if _, err := rand.Read(service.key[:]); err != nil {
		return nil, err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(602109449)"); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_setup (
		id boolean PRIMARY KEY CHECK (id),
		stage text NOT NULL CHECK (stage IN ('identity','setup','ready')),
		identity jsonb NOT NULL DEFAULT '{}',
		config_draft jsonb NOT NULL DEFAULT '{}'
	);
	ALTER TABLE desk_setup ADD COLUMN IF NOT EXISTS legacy_workbench boolean;
	INSERT INTO desk_setup (id, stage)
	SELECT true, 'identity' WHERE NOT EXISTS (SELECT 1 FROM desk_setup);
	WITH initialized AS (
		UPDATE desk_setup SET legacy_workbench =
			stage = 'ready'
			OR EXISTS (SELECT 1 FROM office_leads)
			OR EXISTS (SELECT 1 FROM office_services
				WHERE published IS NULL OR next_version > 2 OR draft IS DISTINCT FROM published)
			OR EXISTS (SELECT 1 FROM desk_content)
		WHERE legacy_workbench IS NULL
		RETURNING legacy_workbench
	)
	UPDATE office_services SET published = NULL
	WHERE next_version = 2 AND published = draft
		AND EXISTS (SELECT 1 FROM initialized WHERE NOT legacy_workbench);
	ALTER TABLE desk_setup ALTER COLUMN legacy_workbench SET NOT NULL;`); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return service, nil
}

func (s *Service) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/owner/setup", owner(s.get))
	mux.HandleFunc("PUT /api/owner/setup/identity", owner(s.saveIdentity))
	mux.HandleFunc("POST /api/owner/setup/trial", owner(func(w http.ResponseWriter, r *http.Request) {
		s.withAccess(w, r, s.trial, allowIdentitySaved)
	}))
	mux.HandleFunc("POST /api/owner/setup/apply", owner(s.apply))
	mux.HandleFunc("POST /api/owner/setup/finish", owner(s.finish))
}

type access int

const (
	allowIdentitySaved access = iota
	allowKnowledgeDraft
	allowWorkbench
)

func (s *Service) withAccess(w http.ResponseWriter, r *http.Request, next http.HandlerFunc, needed access) {
	var stage string
	var legacy bool
	if err := s.db.QueryRow(r.Context(), "SELECT stage, legacy_workbench FROM desk_setup WHERE id").Scan(&stage, &legacy); err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法核对经营设置。")
		return
	}
	switch needed {
	case allowIdentitySaved:
		if stage == "identity" {
			fail(w, http.StatusConflict, "请先保存经营身份，再运行试跑。")
			return
		}
	case allowKnowledgeDraft:
		if stage == "identity" && !legacy {
			fail(w, http.StatusConflict, "请先保存经营身份，再上传和预览资料。")
			return
		}
	case allowWorkbench:
		if stage != "ready" && !legacy {
			fail(w, http.StatusConflict, "请先完成初始设置，再发布资料或进入工作台。")
			return
		}
	}
	next(w, r)
}

// Guard retains existing workbench access and enforces the setup order for
// direct API requests from a newly provisioned workspace.
func (s *Service) Guard(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) http.Handler {
	workbench := owner(func(w http.ResponseWriter, r *http.Request) {
		s.withAccess(w, r, mux.ServeHTTP, allowWorkbench)
	})
	knowledgeDraft := owner(func(w http.ResponseWriter, r *http.Request) {
		s.withAccess(w, r, mux.ServeHTTP, allowKnowledgeDraft)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.Path; {
		case path == "/api/owner/setup" || strings.HasPrefix(path, "/api/owner/setup/"):
			mux.ServeHTTP(w, r)
		case path == "/api/owner/knowledge" || path == "/api/owner/knowledge/upload":
			knowledgeDraft(w, r)
		case strings.HasPrefix(path, "/api/owner/"):
			workbench(w, r)
		default:
			mux.ServeHTTP(w, r)
		}
	})
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	write(w, status, map[string]string{"error": message})
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil || decoder.Decode(new(any)) != io.EOF {
		fail(w, http.StatusBadRequest, "请检查表单内容后重试。")
		return false
	}
	return true
}

func bounded(value *string, max int) bool {
	*value = strings.TrimSpace(*value)
	return utf8.RuneCountInString(*value) <= max && !strings.ContainsRune(*value, 0)
}

func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	var result state
	err := s.db.QueryRow(r.Context(), `SELECT stage, identity, config_draft,
		stage = 'ready' OR legacy_workbench
		FROM desk_setup WHERE id`).Scan(&result.Stage, &result.Identity, &result.ConfigDraft, &result.CanOpenWorkbench)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法读取经营设置。")
		return
	}
	write(w, http.StatusOK, result)
}

func (s *Service) saveIdentity(w http.ResponseWriter, r *http.Request) {
	var input identity
	if !readJSON(w, r, &input) {
		return
	}
	if !bounded(&input.Kind, 40) || !bounded(&input.DisplayName, 100) ||
		!bounded(&input.Business, 240) || input.Kind == "" || input.DisplayName == "" || input.Business == "" {
		fail(w, http.StatusBadRequest, "请填写经营身份、对外称呼和主营业务。")
		return
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE desk_setup SET identity=$1,
		stage=CASE WHEN stage='identity' THEN 'setup' ELSE stage END WHERE id`, input); err != nil {
		fail(w, http.StatusServiceUnavailable, "经营身份暂时无法保存。")
		return
	}
	s.get(w, r)
}

type trialInput struct {
	Task          string `json:"task"`
	BusinessNotes string `json:"business_notes"`
	UseModel      bool   `json:"use_model,omitempty"`
}

type field struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

type simulation struct {
	Status         string            `json:"status"`
	Fields         []field           `json:"fields"`
	Message        string            `json:"message"`
	TrialToken     string            `json:"trial_token"`
	Analysis       *model.Extraction `json:"model_analysis,omitempty"`
	AnalysisStatus string            `json:"model_status,omitempty"`
}

func (input *trialInput) valid() bool {
	return bounded(&input.Task, 800) && bounded(&input.BusinessNotes, 1600) &&
		input.Task != ""
}

var fieldLabels = map[string]string{
	"服务名称": "title", "服务说明": "summary", "适合谁": "audience", "服务对象": "audience",
	"交付内容": "deliverable", "报价方式": "price", "服务时长": "duration",
}

var fieldLimits = map[string]int{
	"title": 120, "summary": 800, "audience": 200, "deliverable": 400, "price": 120, "duration": 3,
}

func extract(notes string) []field {
	result := []field{}
	seen := map[string]string{}
	conflicting := map[string]bool{}
	for _, line := range strings.Split(notes, "\n") {
		line = strings.TrimSpace(line)
		index := strings.IndexAny(line, ":：")
		if index < 0 {
			continue
		}
		label := strings.TrimSpace(line[:index])
		_, separatorWidth := utf8.DecodeRuneInString(line[index:])
		value := strings.TrimSpace(line[index+separatorWidth:])
		key := fieldLabels[label]
		if key == "" || value == "" {
			continue
		}
		if key == "duration" {
			minutes, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(value, "分钟")))
			if err != nil || minutes < 5 || minutes > 480 {
				continue
			}
			value = strconv.Itoa(minutes)
		}
		if !bounded(&value, fieldLimits[key]) {
			continue
		}
		if previous, exists := seen[key]; exists {
			conflicting[key] = conflicting[key] || previous != value
			continue
		}
		seen[key] = value
		result = append(result, field{Key: key, Value: value, Source: line})
	}
	approved := result[:0]
	for _, entry := range result {
		if !conflicting[entry.Key] {
			approved = append(approved, entry)
		}
	}
	return approved
}

func (s *Service) sign(input trialInput) string {
	mac := hmac.New(sha256.New, s.key[:])
	_, _ = mac.Write([]byte(input.Task))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(input.BusinessNotes))
	if input.UseModel {
		_, _ = mac.Write([]byte{0, 1})
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Service) trial(w http.ResponseWriter, r *http.Request) {
	var input trialInput
	if !readJSON(w, r, &input) {
		return
	}
	if !input.valid() {
		fail(w, http.StatusBadRequest, "请填写客户问题，并确认业务说明没有超出字数限制。")
		return
	}
	fields := extract(input.BusinessNotes)
	result := simulation{Status: "simulated", Fields: fields, TrialToken: s.sign(input)}
	if input.UseModel && (reception.StopsContact(input.Task) || reception.RestrictedRequest(input.Task) || reception.RequiresHuman(input.Task)) {
		result.AnalysisStatus = "rule_only"
	} else if input.UseModel {
		analysis, err := s.trialModel.Extract(r.Context(), input.Task)
		if err == nil {
			result.Analysis = &analysis
			result.AnalysisStatus = "succeeded"
		} else {
			result.AnalysisStatus = model.Failure(err)
		}
	}
	var facts []knowledge.Fact
	if s.db != nil && photoQuestion(input.Task) {
		var err error
		facts, err = knowledge.Load(r.Context(), s.db, knowledge.DefaultScope)
		if err != nil {
			fail(w, http.StatusServiceUnavailable, "暂时无法核对已发布的摄影资料。")
			return
		}
	}
	result.Message = simulateWithAnalysis(input.Task, fields, result.Analysis, facts)
	write(w, http.StatusOK, result)
}

func simulate(task string, fields []field) string {
	return simulateWithAnalysis(task, fields, nil, nil)
}

func photoQuestion(task string) bool {
	photo := reception.PhotoConsultation(strings.ToLower(task), nil)
	return len(photo.Lines) > 0 || photo.Policy != ""
}

func simulateWithAnalysis(task string, fields []field, analysis *model.Extraction, facts []knowledge.Fact) string {
	if reception.StopsContact(task) {
		return "客户已要求停止联系，不生成回复。"
	}
	if reception.RestrictedRequest(task) || reception.RequiresHuman(task) {
		return "这条咨询需要经营者核对后再回复。"
	}
	if photoQuestion(task) {
		return experience.TrialReply(task, facts)
	}
	values := make(map[string]string, len(fields))
	for _, entry := range fields {
		values[entry.Key] = entry.Value
	}
	var steps []string
	has := func(intent model.Intent) bool { return analysis != nil && analysis.Has(intent) }
	if has(model.IntentPrice) || reception.AsksPrice(task) {
		if price := values["price"]; price != "" {
			steps = append(steps, "材料里写的报价方式是「"+price+"」。正式回复前核对已发布的价目。")
		} else {
			steps = append(steps, "目前缺报价依据。先问客户想了解哪个服务或套餐。")
		}
	}
	if has(model.IntentAvailability) || has(model.IntentBook) || has(model.IntentReschedule) || reception.AsksForAppointment(task) {
		requested := reception.AppointmentFrom(task)
		steps = append(steps, requested.PendingReply("这段时间还没确定能不能约。"))
	}
	if has(model.IntentRawFiles) || strings.Contains(task, "交付") || strings.Contains(task, "原片") || strings.Contains(task, "成片") {
		if deliverable := values["deliverable"]; deliverable != "" {
			steps = append(steps, "已填写的交付内容为「"+deliverable+"」。未注明的交付条件交给人工。")
		} else {
			steps = append(steps, "缺交付说明，请人工补充原片或成品交付规则。")
		}
	}
	if has(model.IntentHumanHandoff) || has(model.IntentCancel) {
		steps = append(steps, "请经营者核对这条咨询并决定下一步。")
	}
	if len(steps) == 0 {
		steps = append(steps, "先问清客户要什么服务和期望结果，再用审核后的资料准备回复。")
	}
	return strings.Join(steps, "")
}

type application struct {
	trialInput
	TrialToken string   `json:"trial_token"`
	Selected   []string `json:"selected"`
}

func (s *Service) apply(w http.ResponseWriter, r *http.Request) {
	var input application
	if !readJSON(w, r, &input) {
		return
	}
	if !input.valid() || !hmac.Equal([]byte(input.TrialToken), []byte(s.sign(input.trialInput))) {
		fail(w, http.StatusConflict, "试跑内容已变化，请重新试跑并确认。")
		return
	}
	selected := make(map[string]string, len(input.Selected))
	for _, key := range input.Selected {
		selected[key] = ""
	}
	if len(selected) == 0 || len(selected) != len(input.Selected) || len(selected) > 6 {
		fail(w, http.StatusBadRequest, "请勾选至少一个要带入的字段。")
		return
	}
	for _, entry := range extract(input.BusinessNotes) {
		if _, ok := selected[entry.Key]; ok {
			selected[entry.Key] = entry.Value
		}
	}
	for _, value := range selected {
		if value == "" {
			fail(w, http.StatusBadRequest, "只能带入本次试跑已预览的字段。")
			return
		}
	}
	tag, err := s.db.Exec(r.Context(), `UPDATE desk_setup SET config_draft=config_draft || $1::jsonb
		WHERE id AND stage IN ('setup','ready')`, selected)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "配置草稿暂时无法保存。")
		return
	}
	if tag.RowsAffected() == 0 {
		fail(w, http.StatusConflict, "请先保存经营身份。")
		return
	}
	s.get(w, r)
}

func (s *Service) finish(w http.ResponseWriter, r *http.Request) {
	var input struct{}
	if !readJSON(w, r, &input) {
		return
	}
	var stage string
	err := s.db.QueryRow(r.Context(), `UPDATE desk_setup SET stage = 'ready'
		WHERE id AND stage IN ('setup','ready') RETURNING stage`).Scan(&stage)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusConflict, "请先保存经营身份。")
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法完成设置。")
		return
	}
	s.get(w, r)
}
