package repository_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/repository"
)

var userCols = []string{
	"id", "full_name", "username", "password_hash", "external_sub", "email", "role", "is_active", "created_at",
}

func TestSQLUserRepository_Getters(t *testing.T) {
	now := time.Now()

	tests := []struct {
		name       string
		call       func(r *repository.SQLUserRepository) (*models.User, error)
		setupMock  func(m sqlmock.Sqlmock)
		wantErr    bool
		wantSubNil bool
	}{
		{
			name: "GetByID with OIDC user (null password_hash)",
			call: func(r *repository.SQLUserRepository) (*models.User, error) {
				return r.GetByID(context.Background(), 1)
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users WHERE id = \\$1").
					WithArgs(int64(1)).
					WillReturnRows(sqlmock.NewRows(userCols).AddRow(
						int64(1), "Ana", "ana", nil, "ak-sub-1", "ana@ayurami.com", "ayurami-admin", true, now,
					))
			},
			wantErr:    false,
			wantSubNil: false,
		},
		{
			name: "GetByUsername with legacy user (null external_sub and email)",
			call: func(r *repository.SQLUserRepository) (*models.User, error) {
				return r.GetByUsername(context.Background(), "admin")
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users WHERE username = \\$1").
					WithArgs("admin").
					WillReturnRows(sqlmock.NewRows(userCols).AddRow(
						int64(2), "Admin", "admin", "hash", nil, nil, "ayurami-admin", true, now,
					))
			},
			wantErr:    false,
			wantSubNil: true,
		},
		{
			name: "GetByExternalSub success",
			call: func(r *repository.SQLUserRepository) (*models.User, error) {
				return r.GetByExternalSub(context.Background(), "ak-sub-1")
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users WHERE external_sub = \\$1").
					WithArgs("ak-sub-1").
					WillReturnRows(sqlmock.NewRows(userCols).AddRow(
						int64(1), "Ana", "ana", nil, "ak-sub-1", "ana@ayurami.com", "ayurami-admin", true, now,
					))
			},
			wantErr: false,
		},
		{
			name: "GetByExternalSub not found",
			call: func(r *repository.SQLUserRepository) (*models.User, error) {
				return r.GetByExternalSub(context.Background(), "missing")
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users WHERE external_sub = \\$1").
					WithArgs("missing").
					WillReturnError(sql.ErrNoRows)
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()

			tt.setupMock(mock)
			repo := repository.NewSQLUserRepository(db)
			got, err := tt.call(repo)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr {
				if (got.ExternalSub == nil) != tt.wantSubNil {
					t.Errorf("ExternalSub nil = %v, want %v", got.ExternalSub == nil, tt.wantSubNil)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unmet sqlmock expectations: %v", err)
			}
		})
	}
}

func TestSQLUserRepository_List(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name      string
		setupMock func(m sqlmock.Sqlmock)
		wantCount int
		wantErr   bool
	}{
		{
			name: "returns users",
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users ORDER BY full_name ASC").
					WillReturnRows(sqlmock.NewRows(userCols).
						AddRow(int64(1), "Ana", "ana", nil, "sub-1", "ana@ayurami.com", "ayurami-admin", true, now).
						AddRow(int64(2), "Carlos", "carlos", "hash", nil, nil, "ayurami-salesperson", true, now))
			},
			wantCount: 2,
		},
		{
			name: "query error",
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("SELECT .* FROM users ORDER BY full_name ASC").
					WillReturnError(errors.New("db down"))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()
			tt.setupMock(mock)

			repo := repository.NewSQLUserRepository(db)
			users, err := repo.List(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("List() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && len(users) != tt.wantCount {
				t.Errorf("len(users) = %d, want %d", len(users), tt.wantCount)
			}
		})
	}
}

func TestSQLUserRepository_Mutations(t *testing.T) {
	sub := "ak-sub-1"
	email := "ana@ayurami.com"
	blank := "   "

	tests := []struct {
		name      string
		run       func(r *repository.SQLUserRepository) error
		setupMock func(m sqlmock.Sqlmock)
		wantErr   bool
	}{
		{
			name: "Create OIDC user with nil password_hash",
			run: func(r *repository.SQLUserRepository) error {
				id, err := r.Create(context.Background(), &models.User{
					FullName:    "Ana",
					Username:    "ana",
					ExternalSub: &sub,
					Email:       &email,
					Role:        "ayurami-admin",
					IsActive:    true,
				})
				if err == nil && id != 9 {
					return errors.New("unexpected id")
				}
				return err
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("INSERT INTO users").
					WithArgs("Ana", "ana", sql.NullString{}, sql.NullString{String: sub, Valid: true}, sql.NullString{String: email, Valid: true}, "ayurami-admin", true).
					WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(9)))
			},
		},
		{
			name: "Create error",
			run: func(r *repository.SQLUserRepository) error {
				_, err := r.Create(context.Background(), &models.User{Username: "dup", Email: &blank})
				return err
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectQuery("INSERT INTO users").WillReturnError(errors.New("duplicate"))
			},
			wantErr: true,
		},
		{
			name: "Update success",
			run: func(r *repository.SQLUserRepository) error {
				return r.Update(context.Background(), &models.User{
					ID:           1,
					FullName:     "Ana",
					Username:     "ana",
					PasswordHash: "hashed",
					ExternalSub:  &sub,
					Email:        &email,
					Role:         "ayurami-admin",
					IsActive:     true,
				})
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectExec("UPDATE users").WillReturnResult(sqlmock.NewResult(0, 1))
			},
		},
		{
			name: "Update not found",
			run: func(r *repository.SQLUserRepository) error {
				return r.Update(context.Background(), &models.User{ID: 99})
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectExec("UPDATE users").WillReturnResult(sqlmock.NewResult(0, 0))
			},
			wantErr: true,
		},
		{
			name: "Delete success",
			run: func(r *repository.SQLUserRepository) error {
				return r.Delete(context.Background(), 1)
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectExec("DELETE FROM users WHERE id = \\$1").WithArgs(int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))
			},
		},
		{
			name: "Delete not found",
			run: func(r *repository.SQLUserRepository) error {
				return r.Delete(context.Background(), 99)
			},
			setupMock: func(m sqlmock.Sqlmock) {
				m.ExpectExec("DELETE FROM users WHERE id = \\$1").WithArgs(int64(99)).WillReturnResult(sqlmock.NewResult(0, 0))
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatalf("sqlmock.New: %v", err)
			}
			defer db.Close()
			tt.setupMock(mock)

			repo := repository.NewSQLUserRepository(db)
			err = tt.run(repo)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Errorf("unmet expectations: %v", err)
			}
		})
	}
}
