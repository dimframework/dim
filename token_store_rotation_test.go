package dim

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

const rotationTestUserID = "00000000-0000-0000-0000-0000000000aa"

// newRotationTestDB membuat schema terisolasi bertabel bawaan dim dan satu User.
// Pool-nya lebih besar dari test Postgres lain karena test urutan memegang
// sampai empat koneksi sekaligus: pengunci, rotasi, pencabut, dan pengamat.
func newRotationTestDB(t *testing.T) *PostgresDatabase {
	t.Helper()
	admin := newTestPostgresDB(t)
	schema := fmt.Sprintf("dim_rot_%d", time.Now().UnixNano())
	ctx := context.Background()
	if err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })

	cfg := testPostgresConfig(t)
	cfg.RuntimeParams = map[string]string{"search_path": schema}
	cfg.MaxConns = 8
	db, err := NewPostgresDatabase(cfg)
	if err != nil {
		t.Fatalf("NewPostgresDatabase: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := RunMigrations(db, GetFrameworkMigrations()); err != nil {
		t.Fatalf("RunMigrations: %v", err)
	}
	if err := db.Exec(ctx, "INSERT INTO users (id, email, password) VALUES ($1, 'rot@example.com', 'old')", rotationTestUserID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return db
}

func saveTestRefreshToken(t *testing.T, store *DatabaseTokenStore, hash string) {
	t.Helper()
	err := store.SaveRefreshToken(context.Background(), &RefreshToken{
		UserID: rotationTestUserID, TokenHash: hash, UserAgent: "ua", IPAddress: "127.0.0.1",
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("SaveRefreshToken: %v", err)
	}
}

func newTestRefreshToken(hash string) *RefreshToken {
	return &RefreshToken{
		UserID: rotationTestUserID, TokenHash: hash, UserAgent: "ua", IPAddress: "127.0.0.1",
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func liveRefreshTokens(t *testing.T, db Database) int {
	t.Helper()
	var n int
	err := db.QueryRow(context.Background(),
		db.Rebind("SELECT count(*) FROM refresh_tokens WHERE user_id = $1 AND revoked_at IS NULL"), rotationTestUserID).Scan(&n)
	if err != nil {
		t.Fatalf("hitung token hidup: %v", err)
	}
	return n
}

func resetRotationRound(t *testing.T, db Database) {
	t.Helper()
	if err := db.Exec(context.Background(), "DELETE FROM refresh_tokens"); err != nil {
		t.Fatalf("kosongkan refresh_tokens: %v", err)
	}
}

// waitForLockWait menunggu sampai ada pernyataan yang memuat fragment sedang
// menunggu kunci, sehingga urutan antar-transaksi di test pasti, bukan kebetulan.
func waitForLockWait(t *testing.T, db Database, fragment string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		err := db.QueryRow(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%' || $1 || '%'`,
			fragment).Scan(&n)
		if err != nil {
			t.Fatalf("baca pg_stat_activity: %v", err)
		}
		if n > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("tidak ada pernyataan %q yang menunggu kunci dalam 5 detik", fragment)
}

func TestDatabaseTokenStore_Postgres_ConcurrentRotationLeavesExactlyOneLiveToken(t *testing.T) {
	db := newRotationTestDB(t)
	store := NewDatabaseTokenStore(db)
	ctx := context.Background()

	for i := 0; i < 300; i++ {
		resetRotationRound(t, db)
		old := fmt.Sprintf("old-%d", i)
		saveTestRefreshToken(t, store, old)

		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for j := range errs {
			wg.Add(1)
			go func(j int) {
				defer wg.Done()
				<-start
				errs[j] = store.RotateRefreshToken(ctx, old, newTestRefreshToken(fmt.Sprintf("new-%d-%d", i, j)))
			}(j)
		}
		close(start)
		wg.Wait()

		succeeded := 0
		for _, err := range errs {
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrRefreshTokenNotActive):
			default:
				t.Fatalf("putaran %d: galat tak terduga: %v", i, err)
			}
		}
		if succeeded != 1 {
			t.Fatalf("putaran %d: %d rotasi berhasil, harus tepat 1", i, succeeded)
		}
		if n := liveRefreshTokens(t, db); n != 1 {
			t.Fatalf("putaran %d: %d token hidup, harus tepat 1", i, n)
		}
	}
}

// Pencabut mengunci users lebih dulu dengan pola aplikasi (UPDATE users lalu
// pencabutan di transaksi yang sama). Rotasi harus menunggu, lalu melihat
// tokennya sudah dicabut.
func TestDatabaseTokenStore_Postgres_RevokerFirstMakesRotationFail(t *testing.T) {
	db := newRotationTestDB(t)
	store := NewDatabaseTokenStore(db)
	ctx := context.Background()

	for i := 0; i < 200; i++ {
		resetRotationRound(t, db)
		old := fmt.Sprintf("old-%d", i)
		saveTestRefreshToken(t, store, old)

		revoker, err := db.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer revoker.Rollback(ctx) //nolint:errcheck
		if err := revoker.Exec(ctx, "UPDATE users SET password = 'new' WHERE id = $1", rotationTestUserID); err != nil {
			t.Fatalf("update users: %v", err)
		}

		done := make(chan error, 1)
		go func() {
			done <- store.RotateRefreshToken(ctx, old, newTestRefreshToken(fmt.Sprintf("new-%d", i)))
		}()
		waitForLockWait(t, db, "FOR SHARE")

		if err := revoker.Exec(ctx, "UPDATE refresh_tokens SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL", rotationTestUserID); err != nil {
			t.Fatalf("cabut massal: %v", err)
		}
		if err := revoker.Commit(ctx); err != nil {
			t.Fatalf("commit pencabut: %v", err)
		}

		if err := <-done; !errors.Is(err, ErrRefreshTokenNotActive) {
			t.Fatalf("putaran %d: rotasi sesudah pencabutan = %v, harus ErrRefreshTokenNotActive", i, err)
		}
		if n := liveRefreshTokens(t, db); n != 0 {
			t.Fatalf("putaran %d: %d token hidup sesudah pencabutan commit", i, n)
		}
	}
}

// Rotasi sudah memegang kunci users saat pencabutan massal datang. Pencabut
// harus menunggu rotasi commit, lalu ikut mencabut token barunya. Rotasi
// ditahan di tengah jalan oleh transaksi lain yang mengunci baris token lama.
func TestDatabaseTokenStore_Postgres_RotationFirstNewTokenIsRevoked(t *testing.T) {
	db := newRotationTestDB(t)
	store := NewDatabaseTokenStore(db)
	ctx := context.Background()

	for i := 0; i < 200; i++ {
		resetRotationRound(t, db)
		old := fmt.Sprintf("old-%d", i)
		saveTestRefreshToken(t, store, old)

		holder, err := db.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer holder.Rollback(ctx) //nolint:errcheck
		if err := holder.Exec(ctx, "SELECT 1 FROM refresh_tokens WHERE token_hash = $1 FOR UPDATE", old); err != nil {
			t.Fatalf("tahan token lama: %v", err)
		}

		rotated := make(chan error, 1)
		go func() {
			rotated <- store.RotateRefreshToken(ctx, old, newTestRefreshToken(fmt.Sprintf("new-%d", i)))
		}()
		waitForLockWait(t, db, "UPDATE refresh_tokens SET revoked_at")

		revoked := make(chan error, 1)
		go func() {
			revoked <- store.RevokeAllUserTokens(ctx, rotationTestUserID)
		}()
		waitForLockWait(t, db, "FOR NO KEY UPDATE")

		if err := holder.Rollback(ctx); err != nil {
			t.Fatalf("lepas token lama: %v", err)
		}
		if err := <-rotated; err != nil {
			t.Fatalf("putaran %d: rotasi = %v, harus berhasil", i, err)
		}
		if err := <-revoked; err != nil {
			t.Fatalf("putaran %d: RevokeAllUserTokens = %v", i, err)
		}
		if n := liveRefreshTokens(t, db); n != 0 {
			t.Fatalf("putaran %d: %d token hidup sesudah pencabutan commit", i, n)
		}
	}
}

// Balapan bebas antara rotasi dan pencabutan massal (RevokeAllUserTokens dan
// ResetPassword bergantian): siapa pun yang menang, tidak ada token hidup
// sesudah keduanya selesai.
func TestDatabaseTokenStore_Postgres_RotationRacingRevocationLeavesNoLiveToken(t *testing.T) {
	db := newRotationTestDB(t)
	store := NewDatabaseTokenStore(db)
	ctx := context.Background()

	rotationWon := 0
	for i := 0; i < 300; i++ {
		resetRotationRound(t, db)
		old := fmt.Sprintf("old-%d", i)
		saveTestRefreshToken(t, store, old)
		reset := fmt.Sprintf("reset-%d", i)
		if err := store.SavePasswordResetToken(ctx, &PasswordResetToken{UserID: rotationTestUserID, TokenHash: reset, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatalf("SavePasswordResetToken: %v", err)
		}

		start := make(chan struct{})
		var rotateErr, revokeErr error
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			rotateErr = store.RotateRefreshToken(ctx, old, newTestRefreshToken(fmt.Sprintf("new-%d", i)))
		}()
		go func() {
			defer wg.Done()
			<-start
			if i%2 == 0 {
				revokeErr = store.RevokeAllUserTokens(ctx, rotationTestUserID)
			} else {
				revokeErr = store.ResetPassword(ctx, reset, fmt.Sprintf("hash-%d", i))
			}
		}()
		close(start)
		wg.Wait()

		if revokeErr != nil {
			t.Fatalf("putaran %d: pencabutan = %v", i, revokeErr)
		}
		switch {
		case rotateErr == nil:
			rotationWon++
		case errors.Is(rotateErr, ErrRefreshTokenNotActive):
		default:
			t.Fatalf("putaran %d: rotasi = %v", i, rotateErr)
		}
		if n := liveRefreshTokens(t, db); n != 0 {
			t.Fatalf("putaran %d: %d token hidup sesudah pencabutan commit", i, n)
		}
	}
	t.Logf("rotasi menang %d dari 300 putaran", rotationWon)
}

func TestDatabaseTokenStore_Postgres_ResetPasswordIsSingleUse(t *testing.T) {
	db := newRotationTestDB(t)
	store := NewDatabaseTokenStore(db)
	ctx := context.Background()

	saveTestRefreshToken(t, store, "live")
	if err := store.SavePasswordResetToken(ctx, &PasswordResetToken{UserID: rotationTestUserID, TokenHash: "reset", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("SavePasswordResetToken: %v", err)
	}

	if err := store.ResetPassword(ctx, "reset", "hash-1"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if err := store.ResetPassword(ctx, "reset", "hash-2"); !errors.Is(err, ErrPasswordResetTokenNotActive) {
		t.Fatalf("ResetPassword kedua = %v, harus ErrPasswordResetTokenNotActive", err)
	}

	var password string
	if err := db.QueryRow(ctx, "SELECT password FROM users WHERE id = $1", rotationTestUserID).Scan(&password); err != nil {
		t.Fatalf("baca password: %v", err)
	}
	if password != "hash-1" {
		t.Errorf("password = %q, harus hash-1", password)
	}
	if n := liveRefreshTokens(t, db); n != 0 {
		t.Errorf("%d token hidup sesudah ResetPassword", n)
	}
}

func TestDatabaseTokenStore_SQLite_RotateAndResetPassword(t *testing.T) {
	db, _ := NewSQLiteDatabase(DatabaseConfig{Database: ":memory:"})
	defer db.Close()
	if err := RunMigrations(db, append(GetUserMigrations(), GetTokenMigrations()...)); err != nil {
		t.Fatalf("Migration failed: %v", err)
	}
	ctx := context.Background()
	if err := db.Exec(ctx, db.Rebind("INSERT INTO users (id, email, password) VALUES ($1, 'rot@example.com', 'old')"), rotationTestUserID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	store := NewDatabaseTokenStore(db)
	saveTestRefreshToken(t, store, "old")

	if err := store.RotateRefreshToken(ctx, "old", newTestRefreshToken("new")); err != nil {
		t.Fatalf("RotateRefreshToken: %v", err)
	}
	if err := store.RotateRefreshToken(ctx, "old", newTestRefreshToken("again")); !errors.Is(err, ErrRefreshTokenNotActive) {
		t.Fatalf("rotasi token yang sudah dicabut = %v, harus ErrRefreshTokenNotActive", err)
	}
	other := newTestRefreshToken("other")
	other.UserID = "00000000-0000-0000-0000-0000000000bb"
	if err := store.RotateRefreshToken(ctx, "new", other); !errors.Is(err, ErrRefreshTokenNotActive) {
		t.Fatalf("rotasi token milik User lain = %v, harus ErrRefreshTokenNotActive", err)
	}

	expired := newTestRefreshToken("expired")
	expired.ExpiresAt = time.Now().Add(-time.Minute)
	if err := store.SaveRefreshToken(ctx, expired); err != nil {
		t.Fatalf("SaveRefreshToken: %v", err)
	}
	if err := store.RotateRefreshToken(ctx, "expired", newTestRefreshToken("from-expired")); !errors.Is(err, ErrRefreshTokenNotActive) {
		t.Fatalf("rotasi token kedaluwarsa = %v, harus ErrRefreshTokenNotActive", err)
	}

	if err := store.SavePasswordResetToken(ctx, &PasswordResetToken{UserID: rotationTestUserID, TokenHash: "reset", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("SavePasswordResetToken: %v", err)
	}
	if err := store.ResetPassword(ctx, "reset", "hash-1"); err != nil {
		t.Fatalf("ResetPassword: %v", err)
	}
	if err := store.ResetPassword(ctx, "reset", "hash-2"); !errors.Is(err, ErrPasswordResetTokenNotActive) {
		t.Fatalf("ResetPassword kedua = %v, harus ErrPasswordResetTokenNotActive", err)
	}
	var password string
	if err := db.QueryRow(ctx, db.Rebind("SELECT password FROM users WHERE id = $1"), rotationTestUserID).Scan(&password); err != nil {
		t.Fatalf("baca password: %v", err)
	}
	if password != "hash-1" {
		t.Errorf("password = %q, harus hash-1", password)
	}
	if n := liveRefreshTokens(t, db); n != 0 {
		t.Errorf("%d token hidup sesudah ResetPassword", n)
	}
}
