package dim

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrRefreshTokenNotActive dikembalikan RotateRefreshToken bila token lama tidak
// ada, sudah dicabut, atau sudah kedaluwarsa saat dicabut.
var ErrRefreshTokenNotActive = errors.New("dim: refresh token tidak aktif")

// ErrPasswordResetTokenNotActive dikembalikan ResetPassword bila token reset
// tidak ada, sudah dipakai, atau sudah kedaluwarsa.
var ErrPasswordResetTokenNotActive = errors.New("dim: token reset password tidak aktif")

// RefreshToken represents a refresh token entity
type RefreshToken struct {
	ID        int64      `json:"id"`
	UserID    string     `json:"user_id"`
	TokenHash string     `json:"-"`
	SessionID string     `json:"-"`
	UserAgent string     `json:"user_agent"`
	IPAddress string     `json:"ip_address"`
	ExpiresAt time.Time  `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// PasswordResetToken represents a password reset token entity
type PasswordResetToken struct {
	ID        int64      `json:"id"`
	UserID    string     `json:"user_id"`
	TokenHash string     `json:"-"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// TokenStore defines the interface for token storage operations
//
// Rotasi dan pencabutan massal harus berurutan per User. Di DatabaseTokenStore
// (PostgreSQL), RotateRefreshToken mengunci baris users pemilik token dengan
// FOR SHARE sebelum mencabut token lama, lalu menyimpan token baru di transaksi
// yang sama. Pencabut milik aplikasi wajib memenuhi syarat berikut agar tidak
// ada token hidup sesudah pencabutannya commit:
//
//   - Kunci baris users pemilik dengan FOR UPDATE atau FOR NO KEY UPDATE
//     (misalnya lewat UPDATE users ... WHERE id = $1) lebih dulu.
//   - Cabut token di transaksi yang sama, dalam pernyataan sesudah kunci didapat.
//
// Pencabut yang mengunci lebih dulu membuat rotasi menunggu, lalu rotasi
// melihat tokennya sudah dicabut. Pencabut yang datang belakangan menunggu
// rotasi commit, lalu melihat token barunya. Pencabutan tanpa kunci users,
// misalnya UPDATE refresh_tokens ... WHERE user_id = $1 saja, bisa berjalan di
// tengah rotasi dan meninggalkan token baru yang hidup. RevokeAllUserTokens dan
// ResetPassword milik DatabaseTokenStore sudah memenuhi syarat ini, begitu pula
// RevokeSession untuk satu sesi.
type TokenStore interface {
	SaveRefreshToken(ctx context.Context, token *RefreshToken) error
	FindRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, error)
	RevokeRefreshToken(ctx context.Context, tokenHash string) error
	RevokeAllUserTokens(ctx context.Context, userID string) error

	// RevokeSession mencabut semua refresh token aktif milik userID yang
	// sessionID-nya sama, ditambah token bertanda tokenHash. Token hasil rotasi
	// mewarisi sessionID, jadi token yang lahir dari rotasi yang berlomba ikut
	// tercabut. Harus memenuhi kontrak pencabut di atas.
	RevokeSession(ctx context.Context, userID, sessionID, tokenHash string) error

	// RotateRefreshToken mencabut token lama dan menyimpan newToken secara
	// atomik. Token lama hanya dicabut bila masih aktif dan milik
	// newToken.UserID; bila tidak, ErrRefreshTokenNotActive dikembalikan dan
	// newToken tidak disimpan.
	RotateRefreshToken(ctx context.Context, oldTokenHash string, newToken *RefreshToken) error

	SavePasswordResetToken(ctx context.Context, token *PasswordResetToken) error
	FindPasswordResetToken(ctx context.Context, tokenHash string) (*PasswordResetToken, error)
	MarkPasswordResetUsed(ctx context.Context, tokenHash string) error

	// ResetPassword menandai token reset terpakai, mengganti hash password
	// User pemiliknya, dan mencabut semua refresh token User itu secara
	// atomik. Token reset yang tidak aktif menghasilkan
	// ErrPasswordResetTokenNotActive tanpa perubahan apa pun.
	ResetPassword(ctx context.Context, resetTokenHash, passwordHash string) error
}

// rowQuerier dipenuhi Database maupun Tx.
type rowQuerier interface {
	QueryRow(ctx context.Context, query string, args ...interface{}) Row
}

// DatabaseTokenStore is the SQL implementation of TokenStore (PostgreSQL & SQLite)
type DatabaseTokenStore struct {
	db Database
}

// NewDatabaseTokenStore creates a new SQL token store.
// Handles CRUD operations for refresh tokens and password reset tokens.
func NewDatabaseTokenStore(db Database) *DatabaseTokenStore {
	return &DatabaseTokenStore{db: db}
}

// Deprecated: Use NewDatabaseTokenStore instead
func NewPostgresTokenStore(db Database) *DatabaseTokenStore {
	return NewDatabaseTokenStore(db)
}

// SaveRefreshToken saves a refresh token to the database.
func (s *DatabaseTokenStore) SaveRefreshToken(ctx context.Context, token *RefreshToken) error {
	return s.saveRefreshToken(ctx, s.db, token)
}

func (s *DatabaseTokenStore) saveRefreshToken(ctx context.Context, q rowQuerier, token *RefreshToken) error {
	now := time.Now().UTC().Truncate(time.Second)
	query := `INSERT INTO refresh_tokens (user_id, token_hash, user_agent, ip_address, expires_at, created_at, session_id)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))
		 RETURNING id, created_at`

	err := q.QueryRow(ctx, s.db.Rebind(query),
		token.UserID,
		token.TokenHash,
		token.UserAgent,
		token.IPAddress,
		token.ExpiresAt.UTC().Truncate(time.Second),
		now,
		token.SessionID,
	).Scan(&token.ID, &token.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to save refresh token: %w", err)
	}

	token.CreatedAt = token.CreatedAt.UTC()
	return nil
}

// FindRefreshToken finds a refresh token by hash.
func (s *DatabaseTokenStore) FindRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	token := &RefreshToken{}
	query := `SELECT id, user_id, token_hash, COALESCE(session_id, ''), user_agent, ip_address, expires_at, created_at, revoked_at
		 FROM refresh_tokens WHERE token_hash = $1`

	err := s.db.QueryRow(ctx, s.db.Rebind(query), tokenHash).Scan(
		&token.ID, &token.UserID, &token.TokenHash, &token.SessionID, &token.UserAgent, &token.IPAddress,
		&token.ExpiresAt, &token.CreatedAt, &token.RevokedAt,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to find refresh token: %w", err)
	}

	token.ExpiresAt = token.ExpiresAt.UTC()
	token.CreatedAt = token.CreatedAt.UTC()
	token.RevokedAt = utcPtr(token.RevokedAt)
	return token, nil
}

// RevokeRefreshToken revokes a refresh token by setting revoked_at timestamp.
func (s *DatabaseTokenStore) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	query := `UPDATE refresh_tokens SET revoked_at = $1 WHERE token_hash = $2`

	err := s.db.Exec(ctx, s.db.Rebind(query), time.Now().UTC().Truncate(time.Second), tokenHash)

	if err != nil {
		return fmt.Errorf("failed to revoke refresh token: %w", err)
	}

	return nil
}

// RevokeAllUserTokens revokes all refresh tokens for a specific user.
// Di PostgreSQL, baris users pemilik dikunci FOR NO KEY UPDATE lebih dulu dalam
// satu transaksi, sehingga rotasi yang sedang berjalan selesai dulu dan token
// barunya ikut dicabut.
func (s *DatabaseTokenStore) RevokeAllUserTokens(ctx context.Context, userID string) error {
	err := s.db.WithTx(ctx, func(ctx context.Context, tx Tx) error {
		if s.db.DriverName() == "postgres" {
			if err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
				return err
			}
		}
		return s.revokeAllUserTokens(ctx, tx, userID)
	})
	if err != nil {
		return fmt.Errorf("failed to revoke all user tokens: %w", err)
	}

	return nil
}

// RevokeSession mencabut satu garis sesi. Di PostgreSQL, baris users pemilik
// dikunci FOR NO KEY UPDATE lebih dulu dalam satu transaksi, sehingga rotasi
// sesi itu yang sedang berjalan selesai dulu dan token barunya ikut dicabut.
// tokenHash menjangkau token yang disimpan sebelum kolom session_id ada.
func (s *DatabaseTokenStore) RevokeSession(ctx context.Context, userID, sessionID, tokenHash string) error {
	err := s.db.WithTx(ctx, func(ctx context.Context, tx Tx) error {
		if s.db.DriverName() == "postgres" {
			if err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID); err != nil {
				return err
			}
		}
		query := `UPDATE refresh_tokens SET revoked_at = $1
			 WHERE user_id = $2 AND revoked_at IS NULL AND (token_hash = $3 OR session_id = $4)`
		return tx.Exec(ctx, s.db.Rebind(query), time.Now().UTC().Truncate(time.Second), userID, tokenHash, sessionID)
	})
	if err != nil {
		return fmt.Errorf("failed to revoke session: %w", err)
	}

	return nil
}

func (s *DatabaseTokenStore) revokeAllUserTokens(ctx context.Context, tx Tx, userID string) error {
	query := `UPDATE refresh_tokens SET revoked_at = $1 WHERE user_id = $2 AND revoked_at IS NULL`
	return tx.Exec(ctx, s.db.Rebind(query), time.Now().UTC().Truncate(time.Second), userID)
}

// RotateRefreshToken mencabut token lama lewat compare-and-set dan menyimpan
// newToken dalam satu transaksi. Di PostgreSQL, baris users pemilik dikunci
// FOR SHARE lebih dulu (lihat kontrak di TokenStore). Di SQLite tidak ada
// penguncian baris; kebenarannya bertumpu pada SQLite yang hanya mengizinkan
// satu penulis sekaligus, dan pernyataan pertama transaksinya adalah UPDATE.
func (s *DatabaseTokenStore) RotateRefreshToken(ctx context.Context, oldTokenHash string, newToken *RefreshToken) error {
	return s.db.WithTx(ctx, func(ctx context.Context, tx Tx) error {
		if s.db.DriverName() == "postgres" {
			if err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, newToken.UserID); err != nil {
				return fmt.Errorf("failed to lock user: %w", err)
			}
		}

		now := time.Now().UTC().Truncate(time.Second)
		query := `UPDATE refresh_tokens SET revoked_at = $1
			 WHERE token_hash = $2 AND user_id = $3 AND revoked_at IS NULL AND expires_at > $4
			 RETURNING id`
		var id int64
		err := tx.QueryRow(ctx, s.db.Rebind(query), now, oldTokenHash, newToken.UserID, now).Scan(&id)
		if isNoRows(err) {
			return ErrRefreshTokenNotActive
		}
		if err != nil {
			return fmt.Errorf("failed to revoke refresh token: %w", err)
		}

		return s.saveRefreshToken(ctx, tx, newToken)
	})
}

// ResetPassword menandai token reset terpakai lewat compare-and-set, lalu
// mengganti users.password dan mencabut semua refresh token pemiliknya dalam
// satu transaksi. UPDATE users mengunci baris pemilik sebelum pencabutan,
// sesuai kontrak di TokenStore. Aplikasi yang menyimpan password di luar
// kolom users.password perlu TokenStore sendiri.
func (s *DatabaseTokenStore) ResetPassword(ctx context.Context, resetTokenHash, passwordHash string) error {
	return s.db.WithTx(ctx, func(ctx context.Context, tx Tx) error {
		now := time.Now().UTC().Truncate(time.Second)
		query := `UPDATE password_reset_tokens SET used_at = $1
			 WHERE token_hash = $2 AND used_at IS NULL AND expires_at > $3
			 RETURNING user_id`
		var userID string
		err := tx.QueryRow(ctx, s.db.Rebind(query), now, resetTokenHash, now).Scan(&userID)
		if isNoRows(err) {
			return ErrPasswordResetTokenNotActive
		}
		if err != nil {
			return fmt.Errorf("failed to mark password reset token as used: %w", err)
		}

		if err := tx.Exec(ctx, s.db.Rebind(`UPDATE users SET password = $1 WHERE id = $2`), passwordHash, userID); err != nil {
			return fmt.Errorf("failed to update password: %w", err)
		}

		if err := s.revokeAllUserTokens(ctx, tx, userID); err != nil {
			return fmt.Errorf("failed to revoke all user tokens: %w", err)
		}
		return nil
	})
}

// SavePasswordResetToken saves a password reset token to the database.
func (s *DatabaseTokenStore) SavePasswordResetToken(ctx context.Context, token *PasswordResetToken) error {
	now := time.Now().UTC().Truncate(time.Second)
	query := `INSERT INTO password_reset_tokens (user_id, token_hash, expires_at, created_at)
		 VALUES ($1, $2, $3, $4)
		 RETURNING id, created_at`

	err := s.db.QueryRow(ctx, s.db.Rebind(query),
		token.UserID,
		token.TokenHash,
		token.ExpiresAt.UTC().Truncate(time.Second),
		now,
	).Scan(&token.ID, &token.CreatedAt)

	if err != nil {
		return fmt.Errorf("failed to save password reset token: %w", err)
	}

	token.CreatedAt = token.CreatedAt.UTC()
	return nil
}

// FindPasswordResetToken finds a password reset token by hash.
func (s *DatabaseTokenStore) FindPasswordResetToken(ctx context.Context, tokenHash string) (*PasswordResetToken, error) {
	token := &PasswordResetToken{}
	query := `SELECT id, user_id, token_hash, expires_at, created_at, used_at
		 FROM password_reset_tokens WHERE token_hash = $1`

	err := s.db.QueryRow(ctx, s.db.Rebind(query), tokenHash).Scan(
		&token.ID, &token.UserID, &token.TokenHash, &token.ExpiresAt, &token.CreatedAt, &token.UsedAt,
	)

	if err != nil {
		return nil, fmt.Errorf("failed to find password reset token: %w", err)
	}

	token.ExpiresAt = token.ExpiresAt.UTC()
	token.CreatedAt = token.CreatedAt.UTC()
	token.UsedAt = utcPtr(token.UsedAt)
	return token, nil
}

// MarkPasswordResetUsed marks a password reset token as used.
func (s *DatabaseTokenStore) MarkPasswordResetUsed(ctx context.Context, tokenHash string) error {
	query := `UPDATE password_reset_tokens SET used_at = $1 WHERE token_hash = $2`

	err := s.db.Exec(ctx, s.db.Rebind(query), time.Now().UTC().Truncate(time.Second), tokenHash)

	if err != nil {
		return fmt.Errorf("failed to mark password reset token as used: %w", err)
	}

	return nil
}

// MockTokenStore is a mock implementation for testing
type MockTokenStore struct {
	refreshTokens map[string]*RefreshToken
	resetTokens   map[string]*PasswordResetToken
}

// NewMockTokenStore creates a new mock token store.
func NewMockTokenStore() *MockTokenStore {
	return &MockTokenStore{
		refreshTokens: make(map[string]*RefreshToken),
		resetTokens:   make(map[string]*PasswordResetToken),
	}
}

// SaveRefreshToken saves a refresh token in mock store.
func (s *MockTokenStore) SaveRefreshToken(ctx context.Context, token *RefreshToken) error {
	token.ID = int64(len(s.refreshTokens) + 1)
	token.CreatedAt = time.Now()
	s.refreshTokens[token.TokenHash] = token
	return nil
}

// FindRefreshToken finds a refresh token in mock store.
func (s *MockTokenStore) FindRefreshToken(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	token, exists := s.refreshTokens[tokenHash]
	if !exists {
		return nil, fmt.Errorf("refresh token not found")
	}
	return token, nil
}

// RevokeRefreshToken revokes a refresh token in mock store.
func (s *MockTokenStore) RevokeRefreshToken(ctx context.Context, tokenHash string) error {
	if token, exists := s.refreshTokens[tokenHash]; exists {
		now := time.Now()
		token.RevokedAt = &now
	}
	return nil
}

// RevokeAllUserTokens revokes all user tokens in mock store.
func (s *MockTokenStore) RevokeAllUserTokens(ctx context.Context, userID string) error {
	now := time.Now()
	for _, token := range s.refreshTokens {
		if token.UserID == userID && token.RevokedAt == nil {
			token.RevokedAt = &now
		}
	}
	return nil
}

// RevokeSession revokes all tokens of one session in mock store.
func (s *MockTokenStore) RevokeSession(ctx context.Context, userID, sessionID, tokenHash string) error {
	now := time.Now()
	for hash, token := range s.refreshTokens {
		if token.UserID != userID || token.RevokedAt != nil {
			continue
		}
		if hash == tokenHash || (sessionID != "" && token.SessionID == sessionID) {
			token.RevokedAt = &now
		}
	}
	return nil
}

// RotateRefreshToken revokes the old token and saves newToken in mock store.
func (s *MockTokenStore) RotateRefreshToken(ctx context.Context, oldTokenHash string, newToken *RefreshToken) error {
	old, exists := s.refreshTokens[oldTokenHash]
	if !exists || old.RevokedAt != nil || old.UserID != newToken.UserID || !time.Now().Before(old.ExpiresAt) {
		return ErrRefreshTokenNotActive
	}
	now := time.Now()
	old.RevokedAt = &now
	return s.SaveRefreshToken(ctx, newToken)
}

// ResetPassword marks the reset token used and revokes all user tokens in mock store.
// Mock store tidak menyimpan User, jadi passwordHash tidak disimpan di mana pun.
func (s *MockTokenStore) ResetPassword(ctx context.Context, resetTokenHash, passwordHash string) error {
	token, exists := s.resetTokens[resetTokenHash]
	if !exists || token.UsedAt != nil || !time.Now().Before(token.ExpiresAt) {
		return ErrPasswordResetTokenNotActive
	}
	now := time.Now()
	token.UsedAt = &now
	return s.RevokeAllUserTokens(ctx, token.UserID)
}

// SavePasswordResetToken saves a password reset token in mock store.
func (s *MockTokenStore) SavePasswordResetToken(ctx context.Context, token *PasswordResetToken) error {
	token.ID = int64(len(s.resetTokens) + 1)
	token.CreatedAt = time.Now()
	s.resetTokens[token.TokenHash] = token
	return nil
}

// FindPasswordResetToken finds a password reset token in mock store.
func (s *MockTokenStore) FindPasswordResetToken(ctx context.Context, tokenHash string) (*PasswordResetToken, error) {
	token, exists := s.resetTokens[tokenHash]
	if !exists {
		return nil, fmt.Errorf("password reset token not found")
	}
	return token, nil
}

// MarkPasswordResetUsed marks a password reset token as used in mock store.
func (s *MockTokenStore) MarkPasswordResetUsed(ctx context.Context, tokenHash string) error {
	if token, exists := s.resetTokens[tokenHash]; exists {
		now := time.Now()
		token.UsedAt = &now
	}
	return nil
}

// utcPtr mengembalikan t dalam UTC. pgx memindai TIMESTAMPTZ ke time.Local;
// store mengembalikan UTC, sama seperti saat kolomnya masih TIMESTAMP, supaya
// JSON-nya tidak bersufiks offset mesin.
func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
