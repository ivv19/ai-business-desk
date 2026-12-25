package graphicdraft

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
)

type versionSummary struct {
	Revision         int64  `json:"revision"`
	ApprovedRevision int64  `json:"approved_revision"`
	Title            string `json:"title"`
	Format           string `json:"format"`
}

func prepareVersionHistory(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_graphic_versions (
		revision bigint PRIMARY KEY CHECK (revision > 0),
		data jsonb NOT NULL,
		approved_revision bigint NOT NULL DEFAULT 0,
		approved_hash text,
		CHECK (approved_revision = 0 OR approved_revision = revision)
	)`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS desk_graphic_exports (
		revision bigint PRIMARY KEY REFERENCES desk_graphic_versions(revision),
		content_type text NOT NULL CHECK (content_type IN ('image/png','application/zip')),
		data bytea NOT NULL
	)`); err != nil {
		return err
	}
	return snapshotCurrentDraft(ctx, tx)
}

// A version's plan is immutable. Re-snapshotting updates only its approval.
func snapshotCurrentDraft(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `INSERT INTO desk_graphic_versions (revision, data, approved_revision, approved_hash)
		SELECT revision, data, approved_revision, approved_hash FROM desk_graphic_draft WHERE singleton AND revision > 0
		ON CONFLICT (revision) DO UPDATE SET approved_revision=EXCLUDED.approved_revision, approved_hash=EXCLUDED.approved_hash
		WHERE desk_graphic_versions.approved_revision IS DISTINCT FROM EXCLUDED.approved_revision
		   OR desk_graphic_versions.approved_hash IS DISTINCT FROM EXCLUDED.approved_hash`)
	return err
}

func (s *Service) listVersions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(r.Context(), `SELECT revision, approved_revision, COALESCE(data->>'title', ''), COALESCE(data->>'format', '')
		FROM desk_graphic_versions ORDER BY revision DESC LIMIT 24`)
	if err != nil {
		unavailable(w, err)
		return
	}
	defer rows.Close()
	items := []versionSummary{}
	for rows.Next() {
		var item versionSummary
		if err := rows.Scan(&item.Revision, &item.ApprovedRevision, &item.Title, &item.Format); err != nil {
			unavailable(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		unavailable(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, struct {
		Items []versionSummary `json:"items"`
	}{Items: items})
}

func (s *Service) getVersion(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 {
		fail(w, http.StatusNotFound, "没有找到这个版本。")
		return
	}
	ctx := r.Context()
	d, err := readDraftRow(ctx, s.db, s.db.QueryRow(ctx,
		`SELECT data, revision, approved_revision FROM desk_graphic_versions WHERE revision=$1`, revision))
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, http.StatusNotFound, "没有找到这个版本。")
		return
	}
	if err != nil {
		unavailable(w, err)
		return
	}
	jsonResponse(w, http.StatusOK, response{Draft: &d})
}
