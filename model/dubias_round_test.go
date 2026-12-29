package model

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func dubiasDatabase(t *testing.T, dialect string) *gorm.DB {
	t.Helper()
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		driver = sqlite.Open(filepath.Join(t.TempDir(), "round.db") + "?_pragma=busy_timeout(500)&_pragma=journal_mode(WAL)")
	case "mysql":
		if os.Getenv("TEST_DUBIAS_MYSQL_DSN") == "" {
			t.Skip("TEST_DUBIAS_MYSQL_DSN is not configured")
		}
		driver = mysql.Open(os.Getenv("TEST_DUBIAS_MYSQL_DSN"))
	case "postgres":
		if os.Getenv("TEST_DUBIAS_POSTGRES_DSN") == "" {
			t.Skip("TEST_DUBIAS_POSTGRES_DSN is not configured")
		}
		driver = postgres.Open(os.Getenv("TEST_DUBIAS_POSTGRES_DSN"))
	}
	database, err := gorm.Open(driver, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	return database
}

func dubiasTestDB(t *testing.T, dialect string) AuthSessionIdentity {
	t.Helper()
	database := dubiasDatabase(t, dialect)
	oldDB, oldType := DB, common.MainDatabaseType()
	DB = database
	common.SetMainDatabaseType(common.DatabaseType(dialect))
	t.Cleanup(func() {
		DB = oldDB
		common.SetMainDatabaseType(oldType)
	})
	tables := []any{&User{}, &UserSession{}, &DubiasQuote{}, &DubiasRunLease{}}
	for _, table := range tables {
		if database.Migrator().HasTable(table) {
			t.Fatal("requires a dedicated empty test database")
		}
	}
	for _, table := range tables[:2] {
		require.NoError(t, database.Migrator().CreateTable(table))
		t.Cleanup(func() { require.NoError(t, database.Migrator().DropTable(table)) })
	}
	user := User{Username: "dubias-test", AuthVersion: 5, Status: common.UserStatusEnabled}
	require.NoError(t, database.Create(&user).Error)
	session := UserSession{SID: "test-session", UserID: user.Id, Version: 9, UserAuthVersion: 5, Status: UserSessionStatusActive, ExpiresAt: time.Now().Unix() + 3600}
	require.NoError(t, database.Create(&session).Error)
	owner := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, SessionVersion: session.Version, UserAuthVersion: session.UserAuthVersion}
	for _, table := range tables[2:] {
		require.NoError(t, database.AutoMigrate(table))
		t.Cleanup(func() { require.NoError(t, database.Migrator().DropTable(table)) })
	}
	return owner
}

func dubiasPreview(t *testing.T, owner AuthSessionIdentity) string {
	t.Helper()
	ticket, expires, err := CreateDubiasQuote(t.Context(), owner, "payload")
	require.NoError(t, err)
	now, err := dubiasNow(DB)
	require.NoError(t, err)
	require.InDelta(t, now+300, expires, 3)
	return ticket
}

func TestDubiasRoundDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			owner := dubiasTestDB(t, dialect)
			ctx := t.Context()
			ticket := dubiasPreview(t, owner)
			other := owner
			other.SessionVersion++
			_, err := LoadDubiasQuote(ctx, other, ticket)
			require.ErrorIs(t, err, ErrDubiasConflict)
			payload, err := LoadDubiasQuote(ctx, owner, ticket)
			require.NoError(t, err)
			require.Equal(t, "payload", payload)
			var stored DubiasQuote
			require.NoError(t, DB.First(&stored).Error)
			require.NotContains(t, fmt.Sprint(stored), ticket)
			require.NotContains(t, fmt.Sprint(stored), owner.SessionID)
			for _, role := range []string{common.ServerRoleAll, common.ServerRoleProxy} {
				for _, redis := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/redis=%t", role, redis), func(t *testing.T) {
						savedRole := common.ServerRole
						common.ServerRole = role
						t.Cleanup(func() { common.ServerRole = savedRole })
						if redis {
							useUserCacheMiniRedis(t)
						}
						for _, same := range []bool{true, false} {
							t.Run(fmt.Sprintf("same=%t", same), func(t *testing.T) { checkDubiasCompetitors(t, owner, same) })
						}
					})
				}
			}
			checkDubiasTakeover(t, owner)
			t.Run("rollback", func(t *testing.T) { checkDubiasRollback(t, owner) })
		})
	}
}

func checkDubiasRollback(t *testing.T, owner AuthSessionIdentity) {
	t.Helper()
	ctx := t.Context()
	ticket := dubiasPreview(t, owner)
	lease, err := ClaimDubiasQuote(ctx, owner, ticket)
	require.NoError(t, err)
	require.NoError(t, lease.Release(ctx))

	// The previous image still migrates and reads the original user/session tables.
	require.NoError(t, DB.AutoMigrate(&User{}, &UserSession{}))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return ValidateAuthSessionWithTx(tx, owner) }))
	require.NoError(t, DB.AutoMigrate(&DubiasQuote{}, &DubiasRunLease{}))
	var stored DubiasQuote
	require.NoError(t, DB.First(&stored, lease.QuoteID).Error)
	require.NotNil(t, stored.ConsumedAt)
	_, err = ClaimDubiasQuote(ctx, owner, ticket)
	require.ErrorIs(t, err, ErrDubiasConflict)
}

func dubiasReplicas(t *testing.T) []*gorm.DB {
	t.Helper()
	ctx := t.Context()
	peer, err := gorm.Open(DB.Dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), NowFunc: func() time.Time { return time.Now().Add(24 * time.Hour) }})
	require.NoError(t, err)
	pool, err := peer.DB()
	require.NoError(t, err)
	original, err := DB.DB()
	require.NoError(t, err)
	require.NotSame(t, original, pool)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	return []*gorm.DB{DB.WithContext(ctx), peer.WithContext(ctx)}
}

func checkDubiasCompetitors(t *testing.T, owner AuthSessionIdentity, same bool) {
	t.Helper()
	first := dubiasPreview(t, owner)
	second := first
	losingError := ErrDubiasConflict
	if !same {
		second = dubiasPreview(t, owner)
		losingError = ErrDubiasBusy
	}
	var group sync.WaitGroup
	tickets := []string{first, second}
	var leases [2]*DubiasRunLease
	var failures [2]error
	start := make(chan struct{})
	ctx := t.Context()
	replicas := dubiasReplicas(t)
	for index, ticket := range tickets {
		group.Go(func() {
			<-start
			leases[index], failures[index] = claimDubiasQuote(replicas[index], owner, ticket)
		})
	}
	close(start)
	group.Wait()
	winner := 0
	if failures[0] != nil {
		winner = 1
	}
	require.NoError(t, failures[winner])
	require.ErrorIs(t, failures[1-winner], losingError)
	lease := leases[winner]
	require.NoError(t, lease.Check(ctx))
	require.NoError(t, lease.Renew(ctx))
	require.NoError(t, lease.Release(ctx))
	_, err := ClaimDubiasQuote(ctx, owner, tickets[winner])
	require.ErrorIs(t, err, ErrDubiasConflict)
	if !same {
		lease, err = ClaimDubiasQuote(ctx, owner, tickets[1-winner])
		require.NoError(t, err)
		require.NoError(t, lease.Release(ctx))
	}
}

func checkDubiasTakeover(t *testing.T, owner AuthSessionIdentity) {
	t.Helper()
	ctx := t.Context()
	old, err := ClaimDubiasQuote(ctx, owner, dubiasPreview(t, owner))
	require.NoError(t, err)
	ticket := dubiasPreview(t, owner)
	now, err := dubiasNow(DB)
	require.NoError(t, err)
	require.NoError(t, DB.Model(old).Update("expires_at", now-1).Error)
	require.NoError(t, DB.Model(&DubiasQuote{}).Where("id = ?", old.QuoteID).Update("expires_at", now-1).Error)
	require.ErrorIs(t, old.Renew(ctx), errDubiasLost)
	require.ErrorIs(t, old.Check(ctx), errDubiasLost)
	require.NoError(t, CleanupDubiasRounds(ctx))
	require.NoError(t, DB.First(&DubiasQuote{}, old.QuoteID).Error)
	_, err = ClaimDubiasQuote(ctx, owner, ticket)
	require.ErrorIs(t, err, ErrDubiasBusy)
	require.NoError(t, DB.Model(old).Update("expires_at", now-121).Error)
	active, err := ClaimDubiasQuote(ctx, owner, ticket)
	require.NoError(t, err)
	require.ErrorIs(t, old.Release(ctx), errDubiasLost)
	require.NoError(t, active.Check(ctx))
	require.NoError(t, CleanupDubiasRounds(ctx))
	require.ErrorIs(t, DB.First(&DubiasQuote{}, old.QuoteID).Error, gorm.ErrRecordNotFound)
	require.NoError(t, active.Release(ctx))
}

func TestDubiasLockedSQLite(t *testing.T) {
	owner := dubiasTestDB(t, "sqlite")
	ticket := dubiasPreview(t, owner)
	lock := DB.Begin()
	require.NoError(t, lock.Exec("UPDATE dubias_quotes SET expires_at = expires_at").Error)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err := ClaimDubiasQuote(ctx, owner, ticket)
	require.Error(t, err)
	require.False(t, errors.Is(err, ErrDubiasConflict) || errors.Is(err, ErrDubiasBusy))
	require.NoError(t, lock.Rollback().Error)
	_, err = ClaimDubiasQuote(t.Context(), owner, ticket)
	require.NoError(t, err)
}
