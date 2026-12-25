package knowledge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pet-grooming-agent/internal/retrieval"
)

type Scope struct {
	Workspace string
	Service   string
}

// The current desk uses one trusted scope. HTTP clients cannot choose it.
var DefaultScope = Scope{Workspace: "default", Service: "default"}

type Fact struct {
	ID            string `json:"id"`
	Key           string `json:"key"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	PriceMinor    int64  `json:"price_minor"`
	Applicability string `json:"applicability"`
	Text          string `json:"text"`
	DocumentID    string `json:"document_id"`
	Version       int    `json:"version"`
	Filename      string `json:"filename"`
	Line          int    `json:"line"`
	Sheet         string `json:"sheet,omitempty"`
	Page          int    `json:"page,omitempty"`
}

type Document struct {
	ID          string     `json:"id"`
	Filename    string     `json:"filename"`
	Version     int        `json:"version"`
	Visibility  string     `json:"visibility"`
	Status      string     `json:"status"`
	SourceText  string     `json:"source_text"`
	Pages       []PDFPage  `json:"pages,omitempty"`
	Facts       []Fact     `json:"facts"`
	Issues      []Issue    `json:"issues"`
	UploadedAt  time.Time  `json:"uploaded_at"`
	PublishedAt *time.Time `json:"published_at"`
}

type Library struct {
	pool      *pgxpool.Pool
	scope     Scope
	retrieval *retrieval.Client
}

const schema = `
CREATE TABLE IF NOT EXISTS knowledge_documents (
	id text PRIMARY KEY,
	workspace text NOT NULL,
	service text NOT NULL,
	slug text NOT NULL,
	filename text NOT NULL,
	version integer NOT NULL CHECK (version > 0),
	visibility text NOT NULL CHECK (visibility IN ('public','internal')),
	status text NOT NULL CHECK (status IN ('draft','published','superseded')),
	source_text text NOT NULL,
	facts jsonb NOT NULL,
	issues jsonb NOT NULL,
	uploaded_at timestamptz NOT NULL DEFAULT clock_timestamp(),
	published_at timestamptz,
	UNIQUE (workspace, service, slug, version),
	CHECK ((status = 'draft') = (published_at IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS knowledge_one_published_version
	ON knowledge_documents (workspace, service, slug) WHERE status = 'published';
ALTER TABLE knowledge_documents ADD COLUMN IF NOT EXISTS pages jsonb NOT NULL DEFAULT '[]'::jsonb;
`

func New(ctx context.Context, pool *pgxpool.Pool) (*Library, error) {
	// Serialize schema creation even when two desk processes start together.
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := Lock(ctx, tx, DefaultScope); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, schema); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &Library{pool: pool, scope: DefaultScope}, nil
}

func (l *Library) Register(mux *http.ServeMux, owner func(http.HandlerFunc) http.HandlerFunc) {
	mux.HandleFunc("POST /api/owner/knowledge/search", owner(l.search))
	mux.HandleFunc("GET /api/owner/knowledge", owner(l.list))
	mux.HandleFunc("POST /api/owner/knowledge/upload", owner(l.upload))
	mux.HandleFunc("POST /api/owner/knowledge/{id}/publish", owner(l.publish))
}

type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// Lock coordinates publication with actions that must re-check citations in the
// same transaction that persists a decision.
func Lock(ctx context.Context, tx pgx.Tx, scope Scope) error {
	key := scope.Workspace + "\x1f" + scope.Service
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 1109255411))", key)
	return err
}

// Load returns only current, published facts from documents marked public in
// the requested workspace and service. Keep all matches so a caller can detect
// conflicts across separate documents instead of favoring the newest by default.
func Load(ctx context.Context, q Queryer, scope Scope) ([]Fact, error) {
	return loadFacts(ctx, q, scope, "")
}

func loadFacts(ctx context.Context, q Queryer, scope Scope, excludeSlug string) ([]Fact, error) {
	rows, err := q.Query(ctx, `SELECT facts FROM knowledge_documents
		WHERE workspace=$1 AND service=$2 AND status='published' AND visibility='public'
		AND ($3 = '' OR slug <> $3) ORDER BY slug,version`, scope.Workspace, scope.Service, excludeSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make([]Fact, 0)
	for rows.Next() {
		var group []Fact
		if err := rows.Scan(&group); err != nil {
			return nil, err
		}
		facts = append(facts, group...)
	}
	return facts, rows.Err()
}

const fields = "id,filename,version,visibility,status,source_text,pages,facts,issues,uploaded_at,published_at"

type scanner interface{ Scan(...any) error }

func scanDocument(row scanner) (Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.Filename, &d.Version, &d.Visibility, &d.Status, &d.SourceText, &d.Pages, &d.Facts, &d.Issues, &d.UploadedAt, &d.PublishedAt)
	return d, err
}

type problem struct {
	status  int
	code    string
	message string
}

func (p *problem) Error() string { return p.message }

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func replyError(w http.ResponseWriter, err error) {
	var issue *problem
	if !errors.As(err, &issue) {
		// Do not include uploaded text in logs or error responses.
		slog.Error("knowledge persistence failed", "error_type", fmt.Sprintf("%T", err))
		issue = &problem{http.StatusInternalServerError, "knowledge_unavailable", "资料暂未处理成功，请稍后重试。"}
	}
	reply(w, issue.status, map[string]string{"error": issue.message, "code": issue.code})
}

func (l *Library) list(w http.ResponseWriter, r *http.Request) {
	rows, err := l.pool.Query(r.Context(), `SELECT `+fields+` FROM knowledge_documents
		WHERE workspace=$1 AND service=$2 ORDER BY uploaded_at DESC,id DESC LIMIT 30`, l.scope.Workspace, l.scope.Service)
	if err != nil {
		replyError(w, err)
		return
	}
	defer rows.Close()
	docs := make([]Document, 0)
	for rows.Next() {
		doc, err := scanDocument(rows)
		if err != nil {
			replyError(w, err)
			return
		}
		docs = append(docs, doc)
	}
	if err := rows.Err(); err != nil {
		replyError(w, err)
		return
	}
	reply(w, http.StatusOK, docs)
}

func validFilename(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return (ext == ".md" || ext == ".txt" || ext == ".xlsx" || ext == ".pdf") && strings.TrimSpace(strings.TrimSuffix(filename, filepath.Ext(filename))) != "" &&
		utf8.RuneCountInString(filename) <= 120 && utf8.ValidString(filename) &&
		!strings.ContainsAny(filename, "\\/") && !strings.ContainsFunc(filename, unicode.IsControl)
}

const maxWorkbookBytes = 512 << 10
const uploadSizeMessage = "文件不能为空。UTF-8 文本最多 128 KiB，Excel 最多 512 KiB，PDF 最多 2 MiB。"

func (l *Library) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxPDFBytes+8192)
	if err := r.ParseMultipartForm(maxDocumentBytes); err != nil {
		replyError(w, &problem{http.StatusBadRequest, "invalid_upload", uploadSizeMessage})
		return
	}
	defer r.MultipartForm.RemoveAll()
	if len(r.MultipartForm.File["file"]) != 1 || len(r.MultipartForm.File) != 1 {
		replyError(w, &problem{http.StatusBadRequest, "invalid_upload", "每次请选择一个资料文件。"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		replyError(w, &problem{http.StatusBadRequest, "invalid_upload", "请选择一个资料文件。"})
		return
	}
	defer file.Close()
	filename := strings.TrimSpace(header.Filename)
	if !validFilename(filename) {
		replyError(w, &problem{http.StatusBadRequest, "invalid_format", "支持 UTF-8 的 .md、.txt、Excel .xlsx 和文字型 .pdf，文件名最多 120 字。"})
		return
	}
	ext := strings.ToLower(filepath.Ext(filename))
	maximum := maxDocumentBytes
	switch ext {
	case ".xlsx":
		maximum = maxWorkbookBytes
	case ".pdf":
		maximum = maxPDFBytes
	}
	raw, err := io.ReadAll(io.LimitReader(file, int64(maximum)+1))
	if err != nil || len(raw) == 0 || len(raw) > maximum {
		replyError(w, &problem{http.StatusBadRequest, "invalid_size", uploadSizeMessage})
		return
	}
	visibility := r.PostFormValue("visibility")
	if visibility == "" {
		visibility = "internal"
	}
	if visibility != "public" && visibility != "internal" {
		replyError(w, &problem{http.StatusBadRequest, "invalid_visibility", "请选择资料使用范围。"})
		return
	}
	var text string
	var facts []Fact
	var issues []Issue
	var pages []PDFPage
	switch ext {
	case ".xlsx":
		text, facts, issues, err = parseWorkbook(raw)
		if err != nil {
			replyError(w, &problem{http.StatusBadRequest, "invalid_workbook", err.Error()})
			return
		}
	case ".pdf":
		pages, facts, issues, err = parsePDF(r.Context(), raw)
		if err != nil {
			if errors.Is(err, errPDFUnavailable) {
				err = &problem{http.StatusServiceUnavailable, "pdf_unavailable", "本机 PDF 解析服务尚未就绪，请检查运行环境，或先上传 UTF-8 TXT 须知。"}
			} else {
				err = &problem{http.StatusBadRequest, "invalid_pdf", err.Error()}
			}
			replyError(w, err)
			return
		}
	default:
		text, err = documentText(raw)
		if err != nil {
			replyError(w, &problem{http.StatusBadRequest, "invalid_text", err.Error()})
			return
		}
		facts, issues = parse(text)
	}
	doc, err := l.save(r.Context(), filename, text, visibility, pages, facts, issues)
	if err != nil {
		replyError(w, err)
		return
	}
	reply(w, http.StatusCreated, doc)
}

func sameFacts(a, b []Fact) bool {
	return slices.EqualFunc(a, b, func(source, imported Fact) bool {
		source.ID, source.DocumentID, source.Filename, source.Version = "", "", "", 0
		return source == imported
	})
}

func (l *Library) save(ctx context.Context, filename, text, visibility string, pages []PDFPage, facts []Fact, issues []Issue) (Document, error) {
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback(ctx)
	if err := Lock(ctx, tx, l.scope); err != nil {
		return Document{}, err
	}
	slug := strings.ToLower(filename)
	last, err := scanDocument(tx.QueryRow(ctx, `SELECT `+fields+` FROM knowledge_documents
		WHERE workspace=$1 AND service=$2 AND slug=$3 ORDER BY version DESC LIMIT 1`,
		l.scope.Workspace, l.scope.Service, slug))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Document{}, err
	}
	if err == nil && last.Status != "superseded" && last.SourceText == text && last.Visibility == visibility &&
		slices.Equal(last.Pages, pages) && sameFacts(last.Facts, facts) && slices.Equal(last.Issues, issues) {
		return last, tx.Commit(ctx)
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return Document{}, err
	}
	key, version := hex.EncodeToString(id[:]), last.Version+1
	for i := range facts {
		f := &facts[i]
		f.ID, f.DocumentID, f.Filename, f.Version = key+":"+f.Key, key, filename, version
	}
	if pages == nil {
		pages = []PDFPage{}
	}
	doc, err := scanDocument(tx.QueryRow(ctx, `INSERT INTO knowledge_documents
		(id,workspace,service,slug,filename,version,visibility,status,source_text,pages,facts,issues)
		VALUES ($1,$2,$3,$4,$5,$6,$7,'draft',$8,$9,$10,$11) RETURNING `+fields,
		key, l.scope.Workspace, l.scope.Service, slug, filename, version, visibility, text, pages, facts, issues))
	if err != nil {
		return Document{}, err
	}
	return doc, tx.Commit(ctx)
}

func (l *Library) publish(w http.ResponseWriter, r *http.Request) {
	// Publication is a state transition on the selected reviewed version, not an edit.
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	var input map[string]json.RawMessage
	if body.Decode(&input) != nil || input == nil || len(input) != 0 || body.Decode(new(any)) != io.EOF {
		replyError(w, &problem{http.StatusBadRequest, "invalid_request", "提交空对象以确认发布。"})
		return
	}
	doc, err := l.promote(r.Context(), r.PathValue("id"))
	if err != nil {
		replyError(w, err)
		return
	}
	reply(w, http.StatusOK, doc)
}

func (l *Library) promote(ctx context.Context, id string) (Document, error) {
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return Document{}, err
	}
	defer tx.Rollback(ctx)
	if err := Lock(ctx, tx, l.scope); err != nil {
		return Document{}, err
	}
	doc, err := scanDocument(tx.QueryRow(ctx, `SELECT `+fields+` FROM knowledge_documents WHERE id=$1 AND workspace=$2 AND service=$3`,
		id, l.scope.Workspace, l.scope.Service))
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, &problem{http.StatusNotFound, "missing_document", "找不到该资料版本。"}
	}
	if err != nil {
		return Document{}, err
	}
	if doc.Status == "published" {
		return doc, tx.Commit(ctx)
	}
	if len(doc.Facts) == 0 || len(doc.Issues) != 0 {
		return Document{}, &problem{http.StatusConflict, "review_required", "请先核对待确认项并上传修正版。"}
	}
	var newer bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM knowledge_documents
		WHERE workspace=$1 AND service=$2 AND slug=(SELECT slug FROM knowledge_documents WHERE id=$3)
		AND version > $4 AND status='published')`, l.scope.Workspace, l.scope.Service, doc.ID, doc.Version).Scan(&newer); err != nil {
		return Document{}, err
	}
	if doc.Status == "superseded" || newer {
		return Document{}, &problem{http.StatusConflict, "superseded_document", "该版本已过时，请选择新版本。"}
	}
	if len(doc.Pages) != 0 && doc.Visibility == "public" {
		active, err := loadFacts(ctx, tx, l.scope, strings.ToLower(doc.Filename))
		if err != nil {
			return Document{}, err
		}
		if err := checkPDFPolicyConflicts(doc.Facts, active); err != nil {
			return Document{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE knowledge_documents SET status='superseded' WHERE workspace=$1 AND service=$2
		AND slug=(SELECT slug FROM knowledge_documents WHERE id=$3) AND status='published'`,
		l.scope.Workspace, l.scope.Service, doc.ID); err != nil {
		return Document{}, err
	}
	doc, err = scanDocument(tx.QueryRow(ctx, `UPDATE knowledge_documents SET status='published',published_at=clock_timestamp()
		WHERE id=$1 AND workspace=$2 AND service=$3 RETURNING `+fields, doc.ID, l.scope.Workspace, l.scope.Service))
	if err != nil {
		return Document{}, err
	}
	return doc, tx.Commit(ctx)
}

func checkPDFPolicyConflicts(imported, active []Fact) error {
	byKey := make(map[string]Fact, len(imported))
	for _, f := range imported {
		byKey[f.Key] = f
	}
	for _, f := range active {
		next, sameKey := byKey[f.Key]
		if sameKey && f.Kind == "policy" && (next.Title != f.Title || next.Text != f.Text) {
			return &problem{http.StatusConflict, "policy_conflict", fmt.Sprintf("第 %d 页「%s」与已发布的「%s」中相同编号的须知不一致。请先核对；更新原 PDF 请使用同一文件名。", next.Page, next.Title, f.Filename)}
		}
	}
	return nil
}
