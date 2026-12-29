package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDubiasClockFailureRollsBackClaims(t *testing.T) {
	owner := dubiasTestDB(t, "sqlite")
	ctx := t.Context()
	ticket := dubiasPreview(t, owner)
	var query string
	require.NoError(t, DB.Callback().Row().Before("gorm:row").Register("dubias:test-clock", func(tx *gorm.DB) {
		if query != "" && strings.Contains(tx.Statement.SQL.String(), "strftime") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString(query)
		}
	}))
	for _, query = range []string{"SELECT 0", "SELECT -1", "SELECT NULL", "SELECT unavailable_clock()"} {
		_, err := LoadDubiasQuote(ctx, owner, ticket)
		require.Error(t, err)
		lease, err := ClaimDubiasQuote(ctx, owner, ticket)
		require.Nil(t, lease)
		require.Error(t, err)
		require.NotErrorIs(t, err, ErrDubiasBusy)
		require.NotErrorIs(t, err, ErrDubiasConflict)
		require.Error(t, CleanupDubiasRounds(ctx))
	}
	query = ""
	lease, err := ClaimDubiasQuote(ctx, owner, ticket)
	require.NoError(t, err)
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("dubias:test-renewal", func(tx *gorm.DB) {
		tx.AddError(errors.New("database unavailable"))
	}))
	require.Error(t, lease.Renew(ctx))
}

type lostDubiasCommitPool struct{ *sql.DB }

func (pool lostDubiasCommitPool) BeginTx(ctx context.Context, options *sql.TxOptions) (gorm.ConnPool, error) {
	transaction, err := pool.DB.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	return &lostDubiasCommit{transaction}, nil
}

type lostDubiasCommit struct{ *sql.Tx }

func (transaction lostDubiasCommit) Commit() error {
	if err := transaction.Tx.Commit(); err != nil {
		return err
	}
	return errors.New("commit acknowledgement lost")
}

func TestDubiasUnknownCommitNeverReturnsLease(t *testing.T) {
	owner := dubiasTestDB(t, "sqlite")
	ctx := t.Context()
	ticket := dubiasPreview(t, owner)
	pool, err := DB.DB()
	require.NoError(t, err)
	faulty := DB.WithContext(ctx)
	faulty.Statement.ConnPool = lostDubiasCommitPool{pool}
	lease, err := claimDubiasQuote(faulty, owner, ticket)
	require.ErrorContains(t, err, "commit acknowledgement lost")
	require.Nil(t, lease)
	_, err = ClaimDubiasQuote(ctx, owner, ticket)
	require.ErrorIs(t, err, ErrDubiasConflict)
	_, err = ClaimDubiasQuote(ctx, owner, dubiasPreview(t, owner))
	require.ErrorIs(t, err, ErrDubiasBusy)
}

func TestDubiasConcurrentEvictionNeverDeletesConsumedQuote(t *testing.T) {
	owner := dubiasTestDB(t, "sqlite")
	ctx := t.Context()
	for range 5 {
		ticket := dubiasPreview(t, owner)
		for range dubiasPreviewLimit - 1 {
			dubiasPreview(t, owner)
		}
		var createErr, claimErr error
		var lease *DubiasRunLease
		var group sync.WaitGroup
		group.Go(func() { _, _, createErr = CreateDubiasQuote(ctx, owner, "next") })
		group.Go(func() { lease, claimErr = ClaimDubiasQuote(ctx, owner, ticket) })
		group.Wait()
		require.NoError(t, createErr)
		var count int64
		require.NoError(t, DB.Model(&DubiasQuote{}).Where("consumed_at IS NULL").Count(&count).Error)
		require.LessOrEqual(t, count, int64(dubiasPreviewLimit))
		if claimErr != nil {
			require.ErrorIs(t, claimErr, ErrDubiasConflict)
			continue
		}
		require.NoError(t, lease.Release(ctx))
		dubiasPreview(t, owner)
		var consumed DubiasQuote
		require.NoError(t, DB.First(&consumed, lease.QuoteID).Error)
		require.NotNil(t, consumed.ConsumedAt)
	}
}

func TestDubiasQuoteSessionOwnership(t *testing.T) {
	owner := dubiasTestDB(t, "sqlite")
	ticket := dubiasPreview(t, owner)
	ctx := t.Context()
	for _, mutate := range []func(*AuthSessionIdentity){
		func(other *AuthSessionIdentity) { other.SessionVersion++ },
		func(other *AuthSessionIdentity) { other.UserAuthVersion++ },
		func(other *AuthSessionIdentity) { other.UserID++ },
		func(other *AuthSessionIdentity) { other.SessionID += "-other" },
	} {
		other := owner
		mutate(&other)
		_, err := LoadDubiasQuote(ctx, other, ticket)
		require.ErrorIs(t, err, ErrDubiasConflict)
		_, err = ClaimDubiasQuote(ctx, other, ticket)
		require.ErrorIs(t, err, ErrDubiasConflict)
	}
	require.NoError(t, DB.Model(&UserSession{}).Where("sid = ?", owner.SessionID).Update("status", UserSessionStatusRevoked).Error)
	_, err := ClaimDubiasQuote(ctx, owner, ticket)
	require.ErrorIs(t, err, ErrDubiasConflict)
	var quote DubiasQuote
	require.NoError(t, DB.First(&quote).Error)
	require.Nil(t, quote.ConsumedAt)
	require.NoError(t, DB.Model(&quote).Update("expires_at", 1).Error)
	_, err = LoadDubiasQuote(ctx, owner, ticket)
	require.ErrorIs(t, err, ErrDubiasConflict)
	require.NoError(t, CleanupDubiasRounds(ctx))
	require.ErrorIs(t, DB.First(&quote).Error, gorm.ErrRecordNotFound)
}

func TestDubiasUserDeletionReleasesSessionData(t *testing.T) {
	for name, remove := range map[string]func(int) (int64, error){"soft": DeleteUserById, "hard": HardDeleteUserById} {
		t.Run(name, func(t *testing.T) {
			truncateTables(t)
			user := User{Username: "dubias-clean", AuthVersion: 1}
			require.NoError(t, DB.Create(&user).Error)
			session := UserSession{SID: "dubias-clean", UserID: user.Id, Version: 1, UserAuthVersion: 1, Status: UserSessionStatusActive, ExpiresAt: 4102444800}
			require.NoError(t, DB.Create(&session).Error)
			owner := AuthSessionIdentity{UserID: user.Id, SessionID: session.SID, UserAuthVersion: 1, SessionVersion: 1}
			lease, err := ClaimDubiasQuote(t.Context(), owner, dubiasPreview(t, owner))
			require.NoError(t, err)
			_, err = remove(user.Id)
			require.NoError(t, err)
			require.ErrorIs(t, lease.Check(t.Context()), errDubiasLost)
			require.ErrorIs(t, DB.First(&DubiasQuote{}, lease.QuoteID).Error, gorm.ErrRecordNotFound)
		})
	}
}
