package db

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/vavallee/bindery/internal/models"
)

type MetadataProfileRepo struct {
	db *sql.DB
}

func NewMetadataProfileRepo(db *sql.DB) *MetadataProfileRepo {
	return &MetadataProfileRepo{db: db}
}

func (r *MetadataProfileRepo) List(ctx context.Context) ([]models.MetadataProfile, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, min_popularity, min_pages, min_edition_count, skip_missing_date,
		       skip_missing_isbn, skip_part_books, skip_fractional_series_positions,
		       allowed_languages, unknown_language_behavior, created_at, COALESCE(owner_user_id, 0)
		FROM metadata_profiles ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list metadata profiles: %w", err)
	}
	defer rows.Close()

	var profiles []models.MetadataProfile
	for rows.Next() {
		p, err := scanMetadataProfile(rows)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	return profiles, rows.Err()
}

func (r *MetadataProfileRepo) GetByID(ctx context.Context, id int64) (*models.MetadataProfile, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT id, name, min_popularity, min_pages, min_edition_count, skip_missing_date,
		       skip_missing_isbn, skip_part_books, skip_fractional_series_positions,
		       allowed_languages, unknown_language_behavior, created_at, COALESCE(owner_user_id, 0)
		FROM metadata_profiles WHERE id=?`, id)
	if err != nil {
		return nil, fmt.Errorf("get metadata profile %d: %w", id, err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	p, err := scanMetadataProfile(rows)
	if err != nil {
		return nil, err
	}
	return &p, rows.Err()
}

// Create inserts a system-owned metadata profile (owner_user_id NULL). Use it
// for non-user-driven writers (seeding, migrations). User-driven creates from
// the API MUST use CreateForUser so the row is scoped to its creator —
// otherwise it lands owner-less and CheckOwnership treats it as shared, letting
// any authenticated user read/modify/delete it.
func (r *MetadataProfileRepo) Create(ctx context.Context, p *models.MetadataProfile) error {
	return r.create(ctx, p, 0)
}

// CreateForUser inserts a metadata profile owned by ownerUserID. A zero id
// (API-key / local-only / disabled-auth requests that carry no user identity)
// is written as NULL, matching AuthorRepo.CreateForUser and the "0 ⇒ shared /
// admin-equivalent" convention CheckOwnership relies on.
func (r *MetadataProfileRepo) CreateForUser(ctx context.Context, p *models.MetadataProfile, ownerUserID int64) error {
	return r.create(ctx, p, ownerUserID)
}

func (r *MetadataProfileRepo) create(ctx context.Context, p *models.MetadataProfile, ownerUserID int64) error {
	if p.UnknownLanguageBehavior == "" {
		p.UnknownLanguageBehavior = models.UnknownLanguagePass
	}
	var ownerArg any
	if ownerUserID != 0 {
		ownerArg = ownerUserID
	}
	result, err := r.db.ExecContext(ctx, `
		INSERT INTO metadata_profiles (name, min_popularity, min_pages, min_edition_count,
		                               skip_missing_date, skip_missing_isbn, skip_part_books,
		                               skip_fractional_series_positions, allowed_languages,
		                               unknown_language_behavior, owner_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Name, p.MinPopularity, p.MinPages, p.MinEditionCount,
		p.SkipMissingDate, p.SkipMissingISBN, p.SkipPartBooks, p.SkipFractionalSeriesPositions,
		p.AllowedLanguages, p.UnknownLanguageBehavior, ownerArg)
	if err != nil {
		return fmt.Errorf("create metadata profile: %w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("get metadata profile id: %w", err)
	}
	p.ID = id
	p.OwnerUserID = ownerUserID
	return nil
}

func (r *MetadataProfileRepo) Update(ctx context.Context, p *models.MetadataProfile) error {
	if p.UnknownLanguageBehavior == "" {
		p.UnknownLanguageBehavior = models.UnknownLanguagePass
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE metadata_profiles SET name=?, min_popularity=?, min_pages=?, min_edition_count=?,
		                             skip_missing_date=?, skip_missing_isbn=?, skip_part_books=?,
		                             skip_fractional_series_positions=?, allowed_languages=?,
		                             unknown_language_behavior=?
		WHERE id=?`,
		p.Name, p.MinPopularity, p.MinPages, p.MinEditionCount,
		p.SkipMissingDate, p.SkipMissingISBN, p.SkipPartBooks, p.SkipFractionalSeriesPositions,
		p.AllowedLanguages, p.UnknownLanguageBehavior, p.ID)
	if err != nil {
		return fmt.Errorf("update metadata profile %d: %w", p.ID, err)
	}
	return nil
}

// Delete removes a profile, refusing with *ErrMetadataProfileInUse while
// authors still reference it (#4132). The column has no foreign key, so
// without this guard the authors kept an id that names nothing.
func (r *MetadataProfileRepo) Delete(ctx context.Context, id int64) error {
	// Count and delete in one transaction so an author created in between
	// cannot be left pointing at the deleted profile.
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete metadata profile %d: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM authors WHERE metadata_profile_id = ?", id).Scan(&count); err != nil {
		return fmt.Errorf("count authors using metadata profile %d: %w", id, err)
	}
	if count > 0 {
		return &ErrMetadataProfileInUse{ProfileID: id, AuthorCount: count}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM metadata_profiles WHERE id=?", id); err != nil {
		return fmt.Errorf("delete metadata profile %d: %w", id, err)
	}
	return tx.Commit()
}

func scanMetadataProfile(rows *sql.Rows) (models.MetadataProfile, error) {
	var p models.MetadataProfile
	var skipDate, skipISBN, skipPart, skipFractional int
	err := rows.Scan(
		&p.ID, &p.Name, &p.MinPopularity, &p.MinPages, &p.MinEditionCount,
		&skipDate, &skipISBN, &skipPart, &skipFractional, &p.AllowedLanguages,
		&p.UnknownLanguageBehavior, &p.CreatedAt, &p.OwnerUserID,
	)
	if err != nil {
		return p, fmt.Errorf("scan metadata profile: %w", err)
	}
	p.SkipMissingDate = skipDate == 1
	p.SkipMissingISBN = skipISBN == 1
	p.SkipPartBooks = skipPart == 1
	p.SkipFractionalSeriesPositions = skipFractional == 1
	return p, nil
}
