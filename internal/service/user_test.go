package service_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"org.banana.project/api/internal/models"
	"org.banana.project/api/internal/service"
)

type mockUserRepository struct {
	getByIDFunc          func(ctx context.Context, id int64) (*models.User, error)
	getByUsernameFunc    func(ctx context.Context, username string) (*models.User, error)
	getByExternalSubFunc func(ctx context.Context, externalSub string) (*models.User, error)
	listFunc             func(ctx context.Context) ([]models.User, error)
	createFunc           func(ctx context.Context, u *models.User) (int64, error)
	updateFunc           func(ctx context.Context, u *models.User) error
	deleteFunc           func(ctx context.Context, id int64) error
}

func (m *mockUserRepository) GetByID(ctx context.Context, id int64) (*models.User, error) {
	return m.getByIDFunc(ctx, id)
}
func (m *mockUserRepository) GetByUsername(ctx context.Context, username string) (*models.User, error) {
	return m.getByUsernameFunc(ctx, username)
}
func (m *mockUserRepository) GetByExternalSub(ctx context.Context, externalSub string) (*models.User, error) {
	return m.getByExternalSubFunc(ctx, externalSub)
}
func (m *mockUserRepository) List(ctx context.Context) ([]models.User, error) {
	return m.listFunc(ctx)
}
func (m *mockUserRepository) Create(ctx context.Context, u *models.User) (int64, error) {
	return m.createFunc(ctx, u)
}
func (m *mockUserRepository) Update(ctx context.Context, u *models.User) error {
	return m.updateFunc(ctx, u)
}
func (m *mockUserRepository) Delete(ctx context.Context, id int64) error {
	return m.deleteFunc(ctx, id)
}

func TestUserService_ResolveOIDCUser(t *testing.T) {
	otherSub := "different-sub"
	existingSub := "ak-sub-1"

	tests := []struct {
		name      string
		info      service.OIDCUserInfo
		repo      *mockUserRepository
		wantID    int64
		wantErr   bool
		wantErrIs error
	}{
		{
			name: "missing subject fails",
			info: service.OIDCUserInfo{Role: "ayurami-admin"},
			repo: &mockUserRepository{},
			wantErr: true,
		},
		{
			name: "invalid role fails",
			info: service.OIDCUserInfo{Subject: "sub-1", Role: "invalid"},
			repo: &mockUserRepository{},
			wantErr: true,
		},
		{
			name: "fast path by external_sub syncs changed profile",
			info: service.OIDCUserInfo{
				Subject:  existingSub,
				Username: "ana",
				Email:    "ANA@ayurami.com",
				FullName: "Ana Updated",
				Role:     "ayurami-admin",
			},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return &models.User{ID: 5, FullName: "Ana Old", Username: "ana", ExternalSub: &existingSub, Role: "ayurami-salesperson", IsActive: true}, nil
				},
				updateFunc: func(ctx context.Context, u *models.User) error {
					if u.FullName != "Ana Updated" || u.Role != "ayurami-admin" || u.Email == nil || *u.Email != "ana@ayurami.com" {
						return errors.New("profile was not synced")
					}
					return nil
				},
			},
			wantID: 5,
		},
		{
			name: "fast path inactive user returns ErrUserInactive",
			info: service.OIDCUserInfo{Subject: existingSub, Role: "ayurami-admin"},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return &models.User{ID: 5, IsActive: false}, nil
				},
			},
			wantErr:   true,
			wantErrIs: service.ErrUserInactive,
		},
		{
			name: "one-time link existing legacy user by username",
			info: service.OIDCUserInfo{
				Subject:  "ak-sub-new",
				Username: "Admin",
				Email:    "admin@ayurami.com",
				FullName: "Admin Ayurami",
				Role:     "ayurami-admin",
			},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return nil, sql.ErrNoRows
				},
				getByUsernameFunc: func(ctx context.Context, username string) (*models.User, error) {
					return &models.User{ID: 1, Username: "admin", FullName: "Admin", Role: "ayurami-admin", IsActive: true}, nil
				},
				updateFunc: func(ctx context.Context, u *models.User) error {
					if u.ExternalSub == nil || *u.ExternalSub != "ak-sub-new" {
						return errors.New("external_sub not linked")
					}
					return nil
				},
			},
			wantID: 1,
		},
		{
			name: "legacy link conflict returns ErrExternalSubConflict",
			info: service.OIDCUserInfo{Subject: "ak-sub-new", Username: "admin", Role: "ayurami-admin"},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return nil, sql.ErrNoRows
				},
				getByUsernameFunc: func(ctx context.Context, username string) (*models.User, error) {
					return &models.User{ID: 1, Username: "admin", ExternalSub: &otherSub, IsActive: true}, nil
				},
			},
			wantErr:   true,
			wantErrIs: service.ErrExternalSubConflict,
		},
		{
			name: "JIT provision new slim user deriving username from email",
			info: service.OIDCUserInfo{
				Subject: "ak-sub-jit",
				Email:   "cajero@ayurami.com",
				Role:    "ayurami-salesperson",
			},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return nil, sql.ErrNoRows
				},
				getByUsernameFunc: func(ctx context.Context, username string) (*models.User, error) {
					return nil, sql.ErrNoRows
				},
				createFunc: func(ctx context.Context, u *models.User) (int64, error) {
					if u.Username != "cajero" || u.PasswordHash != "" || u.ExternalSub == nil {
						return 0, errors.New("unexpected JIT user fields")
					}
					return 77, nil
				},
			},
			wantID: 77,
		},
		{
			name: "JIT provision derives username from long sub when username and email empty",
			info: service.OIDCUserInfo{
				Subject: "1234567890abcdef999999",
				Role:    "ayurami-salesperson",
			},
			repo: &mockUserRepository{
				getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
					return nil, sql.ErrNoRows
				},
				createFunc: func(ctx context.Context, u *models.User) (int64, error) {
					return 88, nil
				},
			},
			wantID: 88,
		},
		{
			name: "concurrent first-login race recovers by re-querying external_sub",
			info: service.OIDCUserInfo{
				Subject:  "ak-sub-race",
				Username: "raceuser",
				Role:     "ayurami-salesperson",
			},
			repo: func() *mockUserRepository {
				calls := 0
				return &mockUserRepository{
					getByExternalSubFunc: func(ctx context.Context, sub string) (*models.User, error) {
						calls++
						if calls == 1 {
							return nil, sql.ErrNoRows
						}
						return &models.User{ID: 91, Username: "raceuser", Role: "ayurami-salesperson", IsActive: true}, nil
					},
					getByUsernameFunc: func(ctx context.Context, username string) (*models.User, error) {
						return nil, sql.ErrNoRows
					},
					createFunc: func(ctx context.Context, u *models.User) (int64, error) {
						return 0, errors.New("duplicate key value violates unique constraint")
					},
				}
			}(),
			wantID: 91,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := service.NewUserService(tt.repo, nil)
			u, err := svc.ResolveOIDCUser(context.Background(), tt.info)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolveOIDCUser() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
					t.Errorf("error = %v, want errors.Is(%v)", err, tt.wantErrIs)
				}
				return
			}
			if u.ID != tt.wantID {
				t.Errorf("ID = %d, want %d", u.ID, tt.wantID)
			}
		})
	}
}

func TestUserService_CRUD(t *testing.T) {
	email := "USER@ayurami.com"
	tests := []struct {
		name    string
		run     func(svc *service.UserService) error
		repo    *mockUserRepository
		wantErr bool
	}{
		{
			name: "CreateUser success",
			run: func(svc *service.UserService) error {
				_, err := svc.CreateUser(context.Background(), service.UserRequest{
					FullName: "Jane",
					Username: "jane_1",
					Password: "strongpassword",
					Email:    &email,
					Role:     "ayurami-admin",
					IsActive: true,
				})
				return err
			},
			repo: &mockUserRepository{
				createFunc: func(ctx context.Context, u *models.User) (int64, error) { return 1, nil },
			},
		},
		{
			name: "CreateUser validation errors",
			run: func(svc *service.UserService) error {
				if _, err := svc.CreateUser(context.Background(), service.UserRequest{}); err == nil {
					return errors.New("expected error for empty fullname")
				}
				if _, err := svc.CreateUser(context.Background(), service.UserRequest{FullName: "A", Username: "x"}); err == nil {
					return errors.New("expected error for short username")
				}
				if _, err := svc.CreateUser(context.Background(), service.UserRequest{FullName: "A", Username: "valid_user"}); err == nil {
					return errors.New("expected error for empty password")
				}
				if _, err := svc.CreateUser(context.Background(), service.UserRequest{FullName: "A", Username: "valid_user", Password: "pw", Role: "bad"}); err == nil {
					return errors.New("expected error for invalid role")
				}
				return nil
			},
			repo: &mockUserRepository{},
		},
		{
			name: "UpdateUser success",
			run: func(svc *service.UserService) error {
				return svc.UpdateUser(context.Background(), 1, service.UserRequest{
					FullName: "Jane New",
					Username: "jane_2",
					Password: "newpassword",
					Email:    &email,
					Role:     "ayurami-salesperson",
					IsActive: false,
				})
			},
			repo: &mockUserRepository{
				getByIDFunc: func(ctx context.Context, id int64) (*models.User, error) {
					return &models.User{ID: id, Username: "jane_1"}, nil
				},
				updateFunc: func(ctx context.Context, u *models.User) error { return nil },
			},
		},
		{
			name: "UpdateUser invalid username",
			run: func(svc *service.UserService) error {
				return svc.UpdateUser(context.Background(), 1, service.UserRequest{Username: "!"})
			},
			repo: &mockUserRepository{
				getByIDFunc: func(ctx context.Context, id int64) (*models.User, error) {
					return &models.User{ID: id}, nil
				},
			},
			wantErr: true,
		},
		{
			name: "UpdateUser invalid role",
			run: func(svc *service.UserService) error {
				return svc.UpdateUser(context.Background(), 1, service.UserRequest{Role: "nope"})
			},
			repo: &mockUserRepository{
				getByIDFunc: func(ctx context.Context, id int64) (*models.User, error) {
					return &models.User{ID: id}, nil
				},
			},
			wantErr: true,
		},
		{
			name: "GetUserByID, GetUserByUsername, ListUsers, DeleteUser",
			run: func(svc *service.UserService) error {
				if _, err := svc.GetUserByID(context.Background(), 1); err != nil {
					return err
				}
				if _, err := svc.GetUserByUsername(context.Background(), " ADMIN "); err != nil {
					return err
				}
				if _, err := svc.ListUsers(context.Background()); err != nil {
					return err
				}
				return svc.DeleteUser(context.Background(), 1)
			},
			repo: &mockUserRepository{
				getByIDFunc:       func(ctx context.Context, id int64) (*models.User, error) { return &models.User{ID: id}, nil },
				getByUsernameFunc: func(ctx context.Context, u string) (*models.User, error) { return &models.User{Username: u}, nil },
				listFunc:          func(ctx context.Context) ([]models.User, error) { return []models.User{}, nil },
				deleteFunc:        func(ctx context.Context, id int64) error { return nil },
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := service.NewUserService(tt.repo, nil)
			err := tt.run(svc)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}
