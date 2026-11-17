package store

import (
	"context"
	"encoding/json"
	"errors"
)

// Model is one model the gateway lets through, with what it costs.
type Model struct {
	ID                string  `json:"id"`
	Label             string  `json:"label"`
	Provider          string  `json:"provider"`
	Enabled           bool    `json:"enabled"`
	IsDefault         bool    `json:"is_default"`
	InputPerMTok      float64 `json:"input_per_mtok"`
	OutputPerMTok     float64 `json:"output_per_mtok"`
	CacheReadPerMTok  float64 `json:"cache_read_per_mtok"`
	CacheWritePerMTok float64 `json:"cache_write_per_mtok"`
	// Groups, when not empty, are the only groups whose members may use it.
	Groups []string `json:"groups"`
}

// Cost prices one call's tokens.
func (m Model) Cost(in, out, cacheRead, cacheWrite int64) float64 {
	return (float64(in)*m.InputPerMTok + float64(out)*m.OutputPerMTok +
		float64(cacheRead)*m.CacheReadPerMTok + float64(cacheWrite)*m.CacheWritePerMTok) / 1e6
}

const modelCols = `id, label, provider, enabled, is_default, input_per_mtok, output_per_mtok, cache_read_per_mtok, cache_write_per_mtok, groups`

func scanModel(sc scanner) (Model, error) {
	var m Model
	var groups string
	err := sc.Scan(&m.ID, &m.Label, &m.Provider, &m.Enabled, &m.IsDefault, &m.InputPerMTok, &m.OutputPerMTok, &m.CacheReadPerMTok, &m.CacheWritePerMTok, &groups)
	_ = json.Unmarshal([]byte(groups), &m.Groups)
	if m.Groups == nil {
		m.Groups = []string{}
	}
	return m, err
}

// SetModelGroups limits a model to these groups; none is everyone.
func (s *Store) SetModelGroups(ctx context.Context, id string, groups []string) error {
	if groups == nil {
		groups = []string{}
	}
	b, _ := json.Marshal(groups)
	return s.exec(ctx, `UPDATE models SET groups = ? WHERE id = ?`, string(b), id)
}

// Models lists every model, the default first.
func (s *Store) Models(ctx context.Context) ([]Model, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+modelCols+` FROM models ORDER BY is_default DESC, added_at, id`)
	return collect(rows, err, scanModel)
}

func (s *Store) Model(ctx context.Context, id string) (Model, error) {
	m, err := scanModel(s.db.QueryRowContext(ctx, `SELECT `+modelCols+` FROM models WHERE id = ?`, id))
	return m, notFound(err)
}

// PutModel adds a model or replaces its label, provider, prices and
// enabled flag. Being the default is SetDefaultModel's.
func (s *Store) PutModel(ctx context.Context, m Model) error {
	return s.exec(ctx, `INSERT INTO models (`+modelCols+`, added_at) VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?, '[]', ?)
		ON CONFLICT(id) DO UPDATE SET label = excluded.label, provider = excluded.provider, enabled = excluded.enabled,
		input_per_mtok = excluded.input_per_mtok, output_per_mtok = excluded.output_per_mtok,
		cache_read_per_mtok = excluded.cache_read_per_mtok, cache_write_per_mtok = excluded.cache_write_per_mtok`,
		m.ID, m.Label, m.Provider, m.Enabled, m.InputPerMTok, m.OutputPerMTok, m.CacheReadPerMTok, m.CacheWritePerMTok, s.now().UnixNano())
}

// SetDefaultModel makes id the default, and enables it.
func (s *Store) SetDefaultModel(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE models SET is_default = (id = ?), enabled = CASE WHEN id = ? THEN 1 ELSE enabled END`, id, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

var ErrDefaultModel = errors.New("the default model can't be removed or turned off; make another the default first")

func (s *Store) DeleteModel(ctx context.Context, id string) error {
	m, err := s.Model(ctx, id)
	if err != nil {
		return err
	}
	if m.IsDefault {
		return ErrDefaultModel
	}
	return s.exec(ctx, `DELETE FROM models WHERE id = ?`, id)
}

// DefaultModel is the organization's default, or ErrNotFound if none is set.
func (s *Store) DefaultModel(ctx context.Context) (Model, error) {
	m, err := scanModel(s.db.QueryRowContext(ctx, `SELECT `+modelCols+` FROM models WHERE is_default = 1 LIMIT 1`))
	return m, notFound(err)
}
