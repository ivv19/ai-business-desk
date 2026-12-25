package studio

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema embed.FS

type Studio struct {
	db    *pgxpool.Pool
	media *Renderer
}

type Brief struct {
	Channel         string `json:"channel"`
	Format          string `json:"format,omitempty"`
	Title           string `json:"title"`
	Topic           string `json:"topic"`
	Audience        string `json:"audience"`
	CustomerProfile string `json:"customer_profile"`
	Scene           string `json:"scene"`
	Proof           string `json:"proof"`
	CTA             string `json:"cta"`
}

type Draft struct {
	Brief
	ID                 string     `json:"id"`
	Status             string     `json:"status"`
	Copy               string     `json:"copy"`
	Shots              []string   `json:"shots"`
	ImageBrief         string     `json:"image_brief"`
	QualityChecks      []string   `json:"quality_checks"`
	Hypothesis         string     `json:"hypothesis"`
	Link               string     `json:"link"`
	Views              int        `json:"views"`
	Inquiries          int        `json:"inquiries"`
	Qualified          int        `json:"qualified"`
	CreatedAt          time.Time  `json:"created_at"`
	MeasuredAt         *time.Time `json:"measured_at"`
	ScheduledAt        *time.Time `json:"scheduled_at,omitempty"`
	PublishedAt        *time.Time `json:"published_at,omitempty"`
	PublicationFailure string     `json:"publication_failure,omitempty"`
	AnalysisID         string     `json:"analysis_id,omitempty"`
}

func New(ctx context.Context, db *pgxpool.Pool, media *Renderer) (*Studio, error) {
	sql, err := schema.ReadFile("schema.sql")
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(ctx, string(sql)); err != nil {
		return nil, err
	}
	return &Studio{db: db, media: media}, nil
}

func (s *Studio) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("GET /api/owner/content", owner(s.list))
	mux.HandleFunc("POST /api/owner/content", owner(s.create))
	mux.HandleFunc("GET /api/owner/content/plans", owner(s.listCadence))
	mux.HandleFunc("PUT /api/owner/content/plans/{channel}", owner(s.setCadence))
	mux.HandleFunc("POST /api/owner/content/plans/run", owner(s.requestCadence))
	mux.HandleFunc("GET /api/owner/content/queue", owner(s.publicationQueue))
	mux.HandleFunc("GET /api/owner/content/analyses", owner(s.listAnalyses))
	mux.HandleFunc("POST /api/owner/content/analyses", owner(s.createAnalysis))
	mux.HandleFunc("POST /api/owner/content/analyses/{id}/draft", owner(s.analysisDraft))
	mux.HandleFunc("GET /api/owner/content/{id}", owner(s.readDraft))
	mux.HandleFunc("POST /api/owner/content/{id}/actions", owner(s.act))
	mux.HandleFunc("GET /api/owner/content/{id}/media/{kind}", owner(s.export))
	mux.HandleFunc("GET /api/owner/content/{id}/impact", owner(s.impact))
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"error": message})
}

func decode(w http.ResponseWriter, r *http.Request, dst any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("extra input")
	}
	return nil
}

func scan(row pgx.Row) (Draft, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return Draft{}, err
	}
	var draft Draft
	err := json.Unmarshal(data, &draft)
	return draft, err
}

func (s *Studio) list(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), "select data from desk_content order by created_at desc, id desc limit 100")
	if err != nil {
		fail(w, 500, "内容暂时无法读取")
		return
	}
	defer rows.Close()
	drafts := make([]Draft, 0)
	for rows.Next() {
		draft, err := scan(rows)
		if err != nil {
			fail(w, 500, "内容暂时无法读取")
			return
		}
		drafts = append(drafts, draft)
	}
	if rows.Err() != nil {
		fail(w, 500, "内容暂时无法读取")
		return
	}
	reply(w, 200, drafts)
}

func (s *Studio) readDraft(w http.ResponseWriter, r *http.Request) {
	draft, err := scan(s.db.QueryRow(r.Context(), "select data from desk_content where id=$1", r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "未找到内容")
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "内容暂时无法读取")
		return
	}
	reply(w, http.StatusOK, draft)
}

var formats = map[string]string{
	"douyin":       "30 秒竖屏，开头直接展示客户问题",
	"xiaohongshu":  "6 页清单，封面标题明确服务对象",
	"wechat":       "朋友圈动态，先讲一个亲历的业务问题",
	"wechat_video": "短视频，先展示一个明确过程",
	"qq":           "QQ 动态，用一个简短问题邀请讨论",
}

const (
	graphicFormat = "graphic"
	videoFormat   = "video"
)

func generate(b Brief, now time.Time) Draft {
	hypothesis := "假设遇到「" + b.Scene + "」的" + b.CustomerProfile + "会关心「" + b.Topic + "」。比较这条内容带来的有效咨询，记录样本和时间。"
	draft := Draft{
		Brief: b, Status: "draft", CreatedAt: now,
		Copy:          channelDraft(b),
		Shots:         []string{"0–4 秒｜用模拟情境呈现：" + b.Scene, "4–12 秒｜说清遇到这个问题的是谁：" + b.CustomerProfile, "12–23 秒｜用户看到的过程或证据：" + b.Proof, "23–30 秒｜给一个下一步：" + b.CTA},
		ImageBrief:    "以「" + b.Topic + "」为主视觉。" + formats[b.Channel] + "。深蓝字、浅底，保留空白，封面只讲一个问题。素材场景：" + b.Scene,
		QualityChecks: []string{"封面或首帧在手机上可读，一个画面只讲一件事", "开头明确谁遇到什么问题，避免用未验证的群体推断", "示例、实绩和待核事实分别标注，核对素材授权", "使用该账号已开通的咨询入口，结尾只给一个行动", "发布后记录观看数、咨询数和有效咨询数"},
		Hypothesis:    hypothesis,
	}
	switch b.Format {
	case graphicFormat:
		draft.Copy = graphicCopy(b)
		draft.Shots = []string{}
		draft.ImageBrief = "为「" + b.Topic + "」设计五页图卡。首图放标题和简洁的场景图，其余图卡用独立小标题、短句和同一套版式。"
	case videoFormat:
		draft.Copy = videoCopy(b)
		draft.Shots = []string{
			"0–4 秒｜用一个画面呈现" + b.Scene,
			"4–12 秒｜标出适用对象「" + b.CustomerProfile + "」",
			"12–23 秒｜展示" + b.Proof,
			"23–30 秒｜结尾字幕「" + b.CTA + "」",
		}
		draft.ImageBrief = "制作「" + b.Topic + "」的 30 秒竖屏短视频封面。选一张能说明「" + b.Scene +
			"」的自有或获授权画面，标题放在画面中部的可读区域。"
	}
	return draft
}

func graphicCopy(b Brief) string {
	return "第 1 页｜封面\n" + b.Title +
		"\n\n第 2 页｜常见场景\n" + b.Scene +
		"\n\n第 3 页｜先把这件事弄清楚\n" + b.Topic +
		"\n\n第 4 页｜具体怎么做\n" + b.Proof +
		"\n\n第 5 页｜下一步\n" + b.CTA
}

func videoCopy(b Brief) string {
	return "30 秒口播稿｜" + b.Title +
		"\n\n0–4 秒｜开场\n" + b.Scene +
		"\n\n4–12 秒｜要点\n" + b.Topic +
		"\n\n12–23 秒｜说明\n" + b.Proof +
		"\n\n23–30 秒｜收尾\n" + b.CTA
}

func channelDraft(b Brief) string {
	switch b.Channel {
	case "xiaohongshu":
		return b.Title + "\n\n第 1 页｜封面：" + b.Topic +
			"\n第 2 页｜谁会遇到：" + b.CustomerProfile + "\n第 3 页｜实际情境：" + b.Scene +
			"\n第 4 页｜自查：记下上次在哪一步停住\n第 5 页｜给读者看一份依据：" + b.Proof +
			"\n第 6 页｜" + b.CTA
	case "wechat":
		return "最近整理了一次「" + b.Scene + "」的接待场景。\n\n我把最容易卡住的「" + b.Topic +
			"」写成了一份示意，材料是：" + b.Proof + "。\n\n" + b.CTA
	case "qq":
		return "碰上「" + b.Scene + "」时，你会先回消息，还是先记待办？\n我在整理「" +
			b.Topic + "」的样例，准备了：" + b.Proof + "。\n" + b.CTA
	default:
		return b.Title + "\n\n开头｜把「" + b.Scene + "」拍出来。\n中段｜告诉" +
			b.CustomerProfile + "，先确认「" + b.Topic + "」的哪一步。\n画面依据｜" + b.Proof +
			"\n结尾｜" + b.CTA
	}
}

func (s *Studio) create(w http.ResponseWriter, r *http.Request) {
	var b Brief
	if decode(w, r, &b) != nil {
		fail(w, 400, "内容字段有误")
		return
	}
	if err := normalizeBrief(&b); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	draft, err := saveDraft(r.Context(), s.db, generate(b, time.Now().UTC()))
	if err != nil {
		fail(w, 500, "内容暂时无法创建")
		return
	}
	reply(w, 201, draft)
}

func normalizeBrief(b *Brief) error {
	fields := []*string{&b.Channel, &b.Title, &b.Topic, &b.Audience, &b.CustomerProfile, &b.Scene, &b.Proof, &b.CTA}
	for _, field := range fields {
		*field = strings.TrimSpace(*field)
		if *field == "" || utf8.RuneCountInString(*field) > 320 || strings.ContainsRune(*field, 0) {
			return errors.New("请填写完整，每项最多 320 字")
		}
	}
	if _, ok := formats[b.Channel]; !ok {
		return errors.New("请选择支持的渠道")
	}
	b.Format = strings.TrimSpace(b.Format)
	switch b.Format {
	case "", graphicFormat, videoFormat:
	default:
		return errors.New("请选择图文或短视频")
	}
	return nil
}

func saveDraft(ctx context.Context, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, draft Draft) (Draft, error) {
	id := make([]byte, 12)
	if _, err := rand.Read(id); err != nil {
		return Draft{}, err
	}
	draft.ID = hex.EncodeToString(id)
	data, err := json.Marshal(draft)
	if err == nil {
		_, err = db.Exec(ctx, "insert into desk_content (id,created_at,data) values ($1,$2,$3)", draft.ID, draft.CreatedAt, data)
	}
	return draft, err
}

type action struct {
	Action      string `json:"action"`
	Link        string `json:"link"`
	Copy        string `json:"copy"`
	Views       int    `json:"views"`
	Inquiries   int    `json:"inquiries"`
	Qualified   int    `json:"qualified"`
	ScheduledAt string `json:"scheduled_at"`
	Failure     string `json:"failure"`
}

func apply(d *Draft, a action, now time.Time) error {
	switch a.Action {
	case "approve":
		if d.Status != "draft" && d.Status != "approved" {
			return errors.New("已发布内容不能再审核")
		}
		if copyText := strings.TrimSpace(a.Copy); copyText != "" {
			if utf8.RuneCountInString(copyText) > 4000 {
				return errors.New("文案最多 4000 字")
			}
			if d.ScheduledAt != nil && copyText != d.Copy {
				return errors.New("请先取消排期，再修改文案并重新审核")
			}
			d.Copy = copyText
		}
		d.Status = "approved"
	case "schedule":
		return schedule(d, a.ScheduledAt, now)
	case "unschedule":
		if d.Status != "approved" {
			return errors.New("只有已审核的内容可以取消排期")
		}
		d.ScheduledAt, d.PublicationFailure = nil, ""
	case "publication_failed":
		return recordPublicationFailure(d, a.Failure)
	case "publish":
		if d.Status != "approved" && d.Status != "published" {
			return errors.New("请先审核内容")
		}
		link := strings.TrimSpace(a.Link)
		parsed, err := url.Parse(link)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || len(link) > 1500 {
			return errors.New("请登记已发布内容的 HTTPS 链接")
		}
		if d.Status == "published" && d.Link != link {
			return errors.New("已登记的发布链接不能覆盖")
		}
		if d.Status != "published" {
			d.PublishedAt = &now
		}
		d.Link = link
		d.Status = "published"
		d.PublicationFailure = ""
	case "measure":
		if d.Status != "published" {
			return errors.New("请先登记发布")
		}
		if a.Views < 0 || a.Inquiries < 0 || a.Qualified < 0 || a.Inquiries > a.Views || a.Qualified > a.Inquiries {
			return errors.New("请核对观看、咨询与有效咨询数")
		}
		d.Views, d.Inquiries, d.Qualified, d.MeasuredAt = a.Views, a.Inquiries, a.Qualified, &now
	default:
		return errors.New("未知操作")
	}
	return nil
}

func (s *Studio) act(w http.ResponseWriter, r *http.Request) {
	var a action
	if decode(w, r, &a) != nil {
		fail(w, 400, "操作字段有误")
		return
	}
	tx, err := s.db.Begin(r.Context())
	if err != nil {
		fail(w, 500, "内容暂时无法保存")
		return
	}
	defer tx.Rollback(r.Context())
	draft, err := scan(tx.QueryRow(r.Context(), "select data from desk_content where id=$1 for update", r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "未找到内容")
		return
	}
	if err != nil {
		fail(w, 500, "内容暂时无法读取")
		return
	}
	if err := apply(&draft, a, time.Now().UTC()); err != nil {
		fail(w, 409, err.Error())
		return
	}
	data, err := json.Marshal(draft)
	if err == nil {
		_, err = tx.Exec(r.Context(), "update desk_content set data=$2 where id=$1", draft.ID, data)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		fail(w, 500, "内容暂时无法保存")
		return
	}
	reply(w, 200, draft)
}
