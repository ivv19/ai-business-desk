package studio

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

type analysisInput struct {
	Title      string `json:"title"`
	SourceURL  string `json:"source_url"`
	Evidence   string `json:"evidence"`
	Hook       string `json:"hook"`
	Structure  string `json:"structure"`
	CTA        string `json:"cta"`
	Views      *int64 `json:"views,omitempty"`
	Likes      *int64 `json:"likes,omitempty"`
	Comments   *int64 `json:"comments,omitempty"`
	Authorized bool   `json:"authorized"`
}

type analysisHypothesis struct {
	Idea       string `json:"idea"`
	Metric     string `json:"metric"`
	Comparison string `json:"comparison"`
}

type contentAnalysis struct {
	analysisInput
	ID           string               `json:"id"`
	Observations []string             `json:"observations"`
	Hypotheses   []analysisHypothesis `json:"hypotheses"`
	Video        *videoMetadata       `json:"video,omitempty"`
	CreatedAt    time.Time            `json:"created_at"`
}

func (input *analysisInput) normalize() error {
	if !input.Authorized {
		return errors.New("请确认你可以使用所提交的参考内容")
	}
	fields := []struct {
		value *string
		max   int
	}{
		{&input.Title, 160}, {&input.SourceURL, 1200}, {&input.Evidence, 4000},
		{&input.Hook, 320}, {&input.Structure, 640}, {&input.CTA, 320},
	}
	for _, field := range fields {
		*field.value = strings.TrimSpace(*field.value)
		if utf8.RuneCountInString(*field.value) > field.max || strings.ContainsRune(*field.value, 0) {
			return errors.New("请检查栏目字数和内容")
		}
	}
	if input.Title == "" || input.Evidence == "" {
		return errors.New("请填写标题和你核实的文字记录，例如视频逐字稿或带时间点的观察")
	}
	if input.SourceURL != "" {
		link, err := url.Parse(input.SourceURL)
		if err != nil || link.Scheme != "https" || link.Hostname() == "" || link.User != nil {
			return errors.New("参考链接请填写 HTTPS 地址")
		}
	}
	for _, value := range []*int64{input.Views, input.Likes, input.Comments} {
		if value != nil && (*value < 0 || *value > 1_000_000_000_000) {
			return errors.New("参考数据请填写有效的非负整数")
		}
	}
	return nil
}

func makeAnalysis(input analysisInput, video *videoMetadata, now time.Time) contentAnalysis {
	result := contentAnalysis{
		analysisInput: input,
		Video:         video,
		CreatedAt:     now,
		Observations:  []string{"经营者核实的参考记录：" + input.Evidence},
		Hypotheses: []analysisHypothesis{
			{
				Idea:       "用你自己的素材，先展示客户会遇到的具体问题，再给出一个做得到的步骤。",
				Metric:     "每千次观看带来的有效咨询，按工作台记录核对",
				Comparison: "同渠道用相近题材和时长，对照「客户问题开场」和「直接讲服务」的两条内容。",
			},
			{
				Idea:       "结尾只保留一个行动，明确告诉观众咨询时要提供什么。",
				Metric:     "每千次观看带来的有效咨询，按工作台记录核对",
				Comparison: "同一渠道内组合相近题材，对照一个明确行动与原有结尾。",
			},
		},
	}
	for _, field := range []struct{ label, value string }{
		{"记录的开头", input.Hook}, {"记录的结构", input.Structure}, {"记录的行动提示", input.CTA},
	} {
		if field.value != "" {
			result.Observations = append(result.Observations, field.label+"："+field.value)
		}
	}
	for _, metric := range []struct {
		label string
		value *int64
	}{
		{"观看", input.Views}, {"点赞", input.Likes}, {"评论", input.Comments},
	} {
		if metric.value != nil {
			result.Observations = append(result.Observations, fmt.Sprintf("经营者填写的%s数：%d", metric.label, *metric.value))
		}
	}
	if input.Views != nil && *input.Views > 0 && input.Likes != nil {
		result.Observations = append(result.Observations, fmt.Sprintf("按所填数据，平均每千次观看有 %.1f 次点赞。", float64(*input.Likes)*1000/float64(*input.Views)))
	}
	if video != nil {
		result.Observations = append(result.Observations, fmt.Sprintf("视频文件元数据：%.1f 秒，%d × %d 像素。", video.DurationSeconds, video.Width, video.Height))
	}
	if input.Hook != "" {
		result.Hypotheses[0].Idea = "用自己的案例采用参考记录里的开场方式，再拍一版在开头直接说明服务。"
		result.Hypotheses[0].Comparison = "同渠道、相近题材和时长，对照参考开场方式与直接说明服务的开场。"
	}
	if input.CTA != "" {
		result.Hypotheses[1].Idea = "先保留参考记录里的行动类型，用自己的业务信息明确观众咨询时要提供什么。"
	}
	return result
}

func (s *Studio) listAnalyses(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), "SELECT data FROM desk_content_analyses ORDER BY created_at DESC,id DESC LIMIT 100")
	if err != nil {
		fail(w, http.StatusInternalServerError, "参考内容暂时无法读取")
		return
	}
	defer rows.Close()
	results := make([]contentAnalysis, 0)
	for rows.Next() {
		item, err := scanAnalysis(rows)
		if err != nil {
			fail(w, http.StatusInternalServerError, "参考内容暂时无法读取")
			return
		}
		results = append(results, item)
	}
	if rows.Err() != nil {
		fail(w, http.StatusInternalServerError, "参考内容暂时无法读取")
		return
	}
	reply(w, http.StatusOK, results)
}

func scanAnalysis(row pgx.Row) (contentAnalysis, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return contentAnalysis{}, err
	}
	var item contentAnalysis
	err := json.Unmarshal(data, &item)
	return item, err
}

func (s *Studio) getAnalysis(w http.ResponseWriter, r *http.Request) (contentAnalysis, bool) {
	item, err := scanAnalysis(s.db.QueryRow(r.Context(), "SELECT data FROM desk_content_analyses WHERE id=$1", r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "未找到这份参考内容")
		return contentAnalysis{}, false
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "参考内容暂时无法读取")
		return contentAnalysis{}, false
	}
	return item, true
}

func (s *Studio) createAnalysis(w http.ResponseWriter, r *http.Request) {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var input analysisInput
	var video *videoMetadata
	var err error
	if contentType == "multipart/form-data" {
		input, video, err = s.readAnalysisForm(w, r)
	} else if decode(w, r, &input) != nil {
		err = errors.New("参考内容表单有误")
	} else {
		err = input.normalize()
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	result := makeAnalysis(input, video, time.Now().UTC())
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		fail(w, http.StatusInternalServerError, "参考内容暂时无法保存")
		return
	}
	result.ID = hex.EncodeToString(id)
	data, err := json.Marshal(result)
	if err == nil {
		_, err = s.db.Exec(r.Context(), "INSERT INTO desk_content_analyses(id,created_at,data) VALUES($1,$2,$3)",
			result.ID, result.CreatedAt, data)
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "参考内容暂时无法保存")
		return
	}
	reply(w, http.StatusCreated, result)
}

func (s *Studio) readAnalysisForm(w http.ResponseWriter, r *http.Request) (analysisInput, *videoMetadata, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxAnalysisVideo+64*1024)
	if err := r.ParseMultipartForm(1024 * 1024); err != nil {
		return analysisInput{}, nil, errors.New("请检查上传格式，视频最多 30 MiB")
	}
	defer r.MultipartForm.RemoveAll()
	value := func(name string) string {
		if entries := r.MultipartForm.Value[name]; len(entries) != 0 {
			return entries[0]
		}
		return ""
	}
	var input analysisInput
	input.Title = value("title")
	input.SourceURL = value("source_url")
	input.Evidence = value("evidence")
	input.Hook = value("hook")
	input.Structure = value("structure")
	input.CTA = value("cta")
	authorized := value("authorized")
	input.Authorized = authorized == "true" || authorized == "on"
	for _, metric := range []struct {
		label string
		value **int64
	}{
		{"views", &input.Views}, {"likes", &input.Likes}, {"comments", &input.Comments},
	} {
		if raw := strings.TrimSpace(value(metric.label)); raw != "" {
			count, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return analysisInput{}, nil, errors.New("参考数据请填写有效的非负整数")
			}
			*metric.value = &count
		}
	}
	if err := input.normalize(); err != nil {
		return analysisInput{}, nil, err
	}
	files := r.MultipartForm.File["video"]
	switch len(files) {
	case 0:
		return input, nil, nil
	case 1:
		probe, err := s.probeAnalysisVideo(r.Context(), files[0])
		return input, probe, err
	default:
		return analysisInput{}, nil, errors.New("一次上传一个参考视频")
	}
}

func (s *Studio) analysisDraft(w http.ResponseWriter, r *http.Request) {
	var brief Brief
	if decode(w, r, &brief) != nil {
		fail(w, http.StatusBadRequest, "内容字段有误")
		return
	}
	if err := normalizeBrief(&brief); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	analysis, ok := s.getAnalysis(w, r)
	if !ok {
		return
	}
	draft := generate(brief, time.Now().UTC())
	draft.AnalysisID = analysis.ID
	if len(analysis.Hypotheses) > 0 {
		draft.Hypothesis += "\n\n参考内容的验证方式：" + analysis.Hypotheses[0].Comparison
	}
	draft, err := saveDraft(r.Context(), s.db, draft)
	if err != nil {
		fail(w, http.StatusInternalServerError, "内容暂时无法创建")
		return
	}
	reply(w, http.StatusCreated, draft)
}
