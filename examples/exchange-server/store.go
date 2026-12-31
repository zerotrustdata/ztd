// Copyright (c) 2026 Lateralus Labs, LLC.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrListingNotFound is returned when a listing ID does not exist.
var ErrListingNotFound = errors.New("listing not found")

// ListingRecord is the persisted Exchange listing stored in SQLite.
// Listing.ID is used directly as external_binding_id when minting one-time
// Device Link Keys so Gateway enrollments correlate deterministically.
type ListingRecord struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Model        string    `json:"model"`
	Capabilities []string  `json:"capabilities"`
	Engine       string    `json:"engine"`
	ModelsDir    string    `json:"models_dir"`
	OperatorID   string    `json:"operator_id,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Store persists Exchange listings in a local SQLite database.
type Store struct {
	db *sql.DB
}

// OpenStore opens or creates the Exchange SQLite database at dbPath.
func OpenStore(dbPath string) (*Store, error) {
	trimmed := strings.TrimSpace(dbPath)
	if trimmed == "" {
		return nil, errors.New("db path is required")
	}
	if trimmed != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(trimmed), 0o700); err != nil {
			return nil, fmt.Errorf("create exchange db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", trimmed)
	if err != nil {
		return nil, fmt.Errorf("open exchange sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure exchange sqlite pragmas: %w", err)
	}
	const schema = `
CREATE TABLE IF NOT EXISTS listings (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	model TEXT NOT NULL,
	capabilities_json TEXT NOT NULL,
	engine TEXT NOT NULL,
	models_dir TEXT NOT NULL,
	operator_id TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_listings_operator_id ON listings(operator_id);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate exchange sqlite schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Create inserts a new listing record.
func (s *Store) Create(ctx context.Context, rec ListingRecord) error {
	capsJSON, err := json.Marshal(rec.Capabilities)
	if err != nil {
		return fmt.Errorf("marshal listing capabilities: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO listings (id, name, model, capabilities_json, engine, models_dir, operator_id, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID,
		rec.Name,
		rec.Model,
		string(capsJSON),
		rec.Engine,
		rec.ModelsDir,
		rec.OperatorID,
		rec.CreatedAt.UTC().Format(time.RFC3339Nano),
		rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("insert listing: %w", err)
	}
	return nil
}

// Get fetches one listing by ID.
func (s *Store) Get(ctx context.Context, id string) (ListingRecord, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, name, model, capabilities_json, engine, models_dir, operator_id, created_at, updated_at
FROM listings WHERE id = ?`, id)
	rec, err := scanListingRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ListingRecord{}, ErrListingNotFound
	}
	if err != nil {
		return ListingRecord{}, fmt.Errorf("get listing %s: %w", id, err)
	}
	return rec, nil
}

// List returns all listings ordered newest first.
func (s *Store) List(ctx context.Context) ([]ListingRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, model, capabilities_json, engine, models_dir, operator_id, created_at, updated_at
FROM listings ORDER BY created_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list listings: %w", err)
	}
	defer rows.Close()

	out := make([]ListingRecord, 0)
	for rows.Next() {
		rec, scanErr := scanListingRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan listing: %w", scanErr)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate listings: %w", err)
	}
	return out, nil
}

// BindOperator binds operatorID onto listingID if not already bound to the same ID.
func (s *Store) BindOperator(ctx context.Context, listingID, operatorID string, now time.Time) error {
	if strings.TrimSpace(listingID) == "" || strings.TrimSpace(operatorID) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE listings SET operator_id = ?, updated_at = ?
WHERE id = ? AND operator_id != ?`,
		operatorID,
		now.UTC().Format(time.RFC3339Nano),
		listingID,
		operatorID,
	)
	if err != nil {
		return fmt.Errorf("bind operator %s to listing %s: %w", operatorID, listingID, err)
	}
	return nil
}

// UpsertSeededOperator ensures a pre-existing Gateway operator_id is listed
// idempotently on startup (e.g. for featured demo Operators).
func (s *Store) UpsertSeededOperator(ctx context.Context, rec ListingRecord) error {
	var existingID string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM listings WHERE operator_id = ? LIMIT 1`, rec.OperatorID).Scan(&existingID)
	if err == nil && existingID != "" {
		_, updErr := s.db.ExecContext(ctx, `
UPDATE listings SET name = ?, model = ?, updated_at = ? WHERE id = ?`,
			rec.Name,
			rec.Model,
			rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
			existingID,
		)
		return updErr
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("lookup seeded operator %s: %w", rec.OperatorID, err)
	}
	return s.Create(ctx, rec)
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanListingRow(r rowScanner) (ListingRecord, error) {
	var (
		rec       ListingRecord
		capsJSON  string
		createdAt string
		updatedAt string
	)
	if err := r.Scan(
		&rec.ID,
		&rec.Name,
		&rec.Model,
		&capsJSON,
		&rec.Engine,
		&rec.ModelsDir,
		&rec.OperatorID,
		&createdAt,
		&updatedAt,
	); err != nil {
		return ListingRecord{}, err
	}
	if err := json.Unmarshal([]byte(capsJSON), &rec.Capabilities); err != nil {
		return ListingRecord{}, fmt.Errorf("decode capabilities_json: %w", err)
	}
	rec.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	rec.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return rec, nil
}
