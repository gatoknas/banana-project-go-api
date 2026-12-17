package repository

import (
	"context"
	"database/sql"
	"strings"

	"org.banana.project/api/internal/models"
)

type UserRepository interface {
	GetByID(ctx context.Context, id int64) (*models.User, error)
	GetByUsername(ctx context.Context, username string) (*models.User, error)
	GetByExternalSub(ctx context.Context, externalSub string) (*models.User, error)
	List(ctx context.Context) ([]models.User, error)
	Create(ctx context.Context, u *models.User) (int64, error)
	Update(ctx context.Context, u *models.User) error
}

type SQLUserRepository struct {
	db *sql.DB
}

func NewSQLUserRepository(db *sql.DB) *SQLUserRepository {
	return &SQLUserRepository{db: db}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUser(row rowScanner) (*models.User, error) {
	var (
		u           models.User
		externalSub sql.NullString
		email       sql.NullString
	)
	if err := row.Scan(
		&u.ID,
		&u.FullName,
		&u.Username,
		&externalSub,
		&email,
		&u.Role,
		&u.IsActive,
		&u.CreatedAt,
	); err != nil {
		return nil, err
	}
	if externalSub.Valid {
		s := externalSub.String
		u.ExternalSub = &s
	}
	if email.Valid {
		e := email.String
		u.Email = &e
	}
	return &u, nil
}

func nullableStringPtr(ptr *string) sql.NullString {
	if ptr == nil {
		return sql.NullString{}
	}
	trimmed := strings.TrimSpace(*ptr)
	if trimmed == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: trimmed, Valid: true}
}

const userSelectColumns = `id, full_name, username, external_sub, email, role, is_active, created_at`

func (r *SQLUserRepository) GetByID(ctx context.Context, id int64) (*models.User, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+userSelectColumns+` FROM users WHERE id = $1`,
		id,
	)
	return scanUser(row)
}

func (r *SQLUserRepository) GetByUsername(ctx context.Context, username string) (*models.User, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+userSelectColumns+` FROM users WHERE username = $1`,
		username,
	)
	return scanUser(row)
}

func (r *SQLUserRepository) GetByExternalSub(ctx context.Context, externalSub string) (*models.User, error) {
	row := r.db.QueryRowContext(ctx,
		`SELECT `+userSelectColumns+` FROM users WHERE external_sub = $1`,
		externalSub,
	)
	return scanUser(row)
}

func (r *SQLUserRepository) List(ctx context.Context) ([]models.User, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+userSelectColumns+` FROM users ORDER BY full_name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]models.User, 0, 16)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return users, nil
}

func (r *SQLUserRepository) Create(ctx context.Context, u *models.User) (int64, error) {
	var userID int64
	err := r.db.QueryRowContext(ctx,
		`INSERT INTO users (full_name, username, external_sub, email, role, is_active) 
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		u.FullName,
		u.Username,
		nullableStringPtr(u.ExternalSub),
		nullableStringPtr(u.Email),
		u.Role,
		u.IsActive,
	).Scan(&userID)
	if err != nil {
		return 0, err
	}
	return userID, nil
}

func (r *SQLUserRepository) Update(ctx context.Context, u *models.User) error {
	res, err := r.db.ExecContext(ctx,
		`UPDATE users 
		 SET full_name = $1, username = $2, external_sub = $3, email = $4, role = $5, is_active = $6
		 WHERE id = $7`,
		u.FullName,
		u.Username,
		nullableStringPtr(u.ExternalSub),
		nullableStringPtr(u.Email),
		u.Role,
		u.IsActive,
		u.ID,
	)
	if err != nil {
		return err
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}
