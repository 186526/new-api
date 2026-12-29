package model

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
)

const (
	dubiasQuoteLifetime = 300
	dubiasPreviewLimit  = 8
	dubiasLeaseLifetime = 60
	// A crashed worker may still have an upstream request outstanding.
	dubiasLeaseGrace = 120
)

var (
	ErrDubiasConflict = errors.New("dubias preview is unavailable")
	ErrDubiasBusy     = errors.New("dubias round already active")
	errDubiasClock    = errors.New("invalid database time for dubias")
	errDubiasLost     = errors.New("dubias lease has expired or changed owner")
)

type DubiasQuote struct {
	ID              int64  `gorm:"primaryKey"`
	TicketHash      string `gorm:"type:char(64);uniqueIndex;not null"`
	UserID          int    `gorm:"index;not null"`
	SessionHash     string `gorm:"type:char(64);not null"`
	UserAuthVersion int64  `gorm:"not null"`
	SessionVersion  int64  `gorm:"not null"`
	Payload         string `gorm:"type:text;not null"`
	ExpiresAt       int64  `gorm:"index;not null"`
	ConsumedAt      *int64
}

type DubiasRunLease struct {
	UserID int    `gorm:"primaryKey;autoIncrement:false"`
	RunID  string `gorm:"type:char(43);not null"`
	// A quote can be consumed only once, so its ID fences former owners and pins the quote.
	QuoteID   int64 `gorm:"uniqueIndex;not null"`
	ExpiresAt int64 `gorm:"index;not null"`
	Renewals  int64 `gorm:"not null"`
}

func dubiasNonce() string {
	var data [32]byte
	rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

func dubiasTimeSQL(tx *gorm.DB) string {
	switch tx.Dialector.Name() {
	case "sqlite":
		return "CAST(strftime('%s','now') AS INTEGER)"
	case "postgres":
		return "floor(extract(epoch from clock_timestamp()))::bigint"
	case "mysql":
		return "UNIX_TIMESTAMP()"
	default:
		return "NULL"
	}
}

func dubiasNow(tx *gorm.DB) (int64, error) {
	var now int64
	if err := tx.Raw("SELECT " + dubiasTimeSQL(tx)).Scan(&now).Error; err != nil {
		return 0, err
	}
	if now <= 0 {
		return 0, errDubiasClock
	}
	return now, nil
}

func dubiasOwner(owner AuthSessionIdentity, ticket string) DubiasQuote {
	return DubiasQuote{
		TicketHash:      common.GenerateHMAC("dubias:ticket:v1:" + ticket),
		UserID:          owner.UserID,
		SessionHash:     common.GenerateHMAC("dubias:session:v1:" + owner.SessionID),
		UserAuthVersion: owner.UserAuthVersion,
		SessionVersion:  owner.SessionVersion,
	}
}

func dubiasMatch(tx *gorm.DB, owner AuthSessionIdentity, ticket string) *gorm.DB {
	quote := dubiasOwner(owner, ticket)
	return tx.Model(&DubiasQuote{}).
		Where("ticket_hash = ? AND user_id = ? AND session_hash = ?", quote.TicketHash, quote.UserID, quote.SessionHash).
		Where("user_auth_version = ? AND session_version = ?", quote.UserAuthVersion, quote.SessionVersion)
}

func LoadDubiasQuote(ctx context.Context, owner AuthSessionIdentity, ticket string) (string, error) {
	tx := DB.WithContext(ctx)
	now, err := dubiasNow(tx)
	if err != nil {
		return "", err
	}
	var quote DubiasQuote
	result := dubiasMatch(tx, owner, ticket).Where("consumed_at IS NULL AND expires_at > ?", now).Limit(1).Find(&quote)
	if result.Error != nil {
		return "", result.Error
	}
	if result.RowsAffected != 1 {
		return "", ErrDubiasConflict
	}
	return quote.Payload, nil
}

// SQLite must write before reading. Other dialects use the user row as a
// mutex, in the same order as account deletion and session revocation.
func dubiasWrite(tx *gorm.DB, owner AuthSessionIdentity, write func() error) error {
	if _, pat := ParseAccessTokenSessionID(owner.SessionID); pat {
		return ErrDubiasConflict
	}
	validate := func() error {
		err := ValidateAuthSessionWithTx(tx, owner)
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrUserSessionInactive) {
			return ErrDubiasConflict
		}
		return err
	}
	if tx.Dialector.Name() == "sqlite" {
		if err := write(); err != nil {
			return err
		}
		return validate()
	}
	if err := validate(); err != nil {
		return err
	}
	return write()
}

func CreateDubiasQuote(ctx context.Context, owner AuthSessionIdentity, payload string) (string, int64, error) {
	ticket := dubiasNonce()
	quote := dubiasOwner(owner, ticket)
	quote.Payload = payload
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := dubiasWrite(tx, owner, func() error {
			return tx.Create(&quote).Error
		})
		if err != nil {
			return err
		}
		now, err := dubiasNow(tx)
		if err != nil {
			return err
		}
		quote.ExpiresAt = now + dubiasQuoteLifetime
		updated := tx.Model(&quote).Update("expires_at", quote.ExpiresAt)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrDubiasConflict
		}
		return trimDubiasQuotes(tx, owner.UserID)
	})
	if err != nil {
		return "", 0, err
	}
	return ticket, quote.ExpiresAt, nil
}

func trimDubiasQuotes(tx *gorm.DB, userID int) error {
	var ids []int64
	query := tx.Model(&DubiasQuote{}).Where("user_id = ? AND consumed_at IS NULL", userID)
	if err := query.Order("id DESC").Offset(dubiasPreviewLimit).Limit(1).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	result := tx.Where("id = ? AND user_id = ? AND consumed_at IS NULL", ids[0], userID).Delete(&DubiasQuote{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrDubiasConflict
	}
	return nil
}

func ClaimDubiasQuote(ctx context.Context, owner AuthSessionIdentity, ticket string) (*DubiasRunLease, error) {
	return claimDubiasQuote(DB.WithContext(ctx), owner, ticket)
}

func claimDubiasQuote(db *gorm.DB, owner AuthSessionIdentity, ticket string) (*DubiasRunLease, error) {
	lease := &DubiasRunLease{UserID: owner.UserID, RunID: dubiasNonce()}
	err := db.Transaction(func(tx *gorm.DB) error {
		clock := dubiasTimeSQL(tx)
		err := dubiasWrite(tx, owner, func() error {
			update := dubiasMatch(tx, owner, ticket).Where("consumed_at IS NULL AND expires_at > "+clock).
				UpdateColumn("consumed_at", gorm.Expr(clock))
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				if _, err := dubiasNow(tx); err != nil {
					return err
				}
				return ErrDubiasConflict
			}
			return nil
		})
		if err != nil {
			return err
		}
		var quote DubiasQuote
		if err := dubiasMatch(tx, owner, ticket).Select("id", "expires_at").Take(&quote).Error; err != nil {
			return err
		}
		lease.QuoteID = quote.ID
		return lease.acquire(tx, quote.ExpiresAt)
	})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

func (lease *DubiasRunLease) acquire(tx *gorm.DB, quoteExpiry int64) error {
	var previous DubiasRunLease
	row := lockForUpdate(tx).Where("user_id = ?", lease.UserID).Limit(1).Find(&previous)
	if row.Error != nil {
		return row.Error
	}
	// Re-read the wall clock after waiting on any existing lease row.
	now, err := dubiasNow(tx)
	if err != nil {
		return err
	}
	if now >= quoteExpiry {
		return ErrDubiasConflict
	}
	if row.RowsAffected != 0 {
		if previous.ExpiresAt >= now-dubiasLeaseGrace {
			return ErrDubiasBusy
		}
		if err := previous.release(tx); err != nil {
			return err
		}
	}
	lease.ExpiresAt = now + dubiasLeaseLifetime
	inserted := tx.Create(lease)
	if inserted.Error != nil {
		return inserted.Error
	}
	if inserted.RowsAffected != 1 {
		return errDubiasLost
	}
	return nil
}

func (lease *DubiasRunLease) owned(tx *gorm.DB) *gorm.DB {
	return tx.Model(&DubiasRunLease{}).Where("user_id = ? AND run_id = ? AND quote_id = ?", lease.UserID, lease.RunID, lease.QuoteID)
}

func (lease *DubiasRunLease) Check(ctx context.Context) error {
	tx := DB.WithContext(ctx)
	var count int64
	clock := dubiasTimeSQL(tx)
	if err := lease.owned(tx).Where(clock + " > 0 AND expires_at > " + clock).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return errDubiasLost
	}
	return nil
}

func (lease *DubiasRunLease) Renew(ctx context.Context) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// MySQL evaluates UNIX_TIMESTAMP() at statement start. Acquire a lock
		// first, so time spent waiting for it cannot resurrect an expired owner.
		if tx.Dialector.Name() == "mysql" {
			var current DubiasRunLease
			if err := lease.owned(lockForUpdate(tx)).Take(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return errDubiasLost
				}
				return err
			}
		}
		clock := dubiasTimeSQL(tx)
		// Incrementing the renewal count makes even a same-second heartbeat
		// affect exactly one row on MySQL.
		update := lease.owned(tx).Where(clock + " > 0 AND expires_at > " + clock).
			UpdateColumns(map[string]any{
				"expires_at": gorm.Expr(clock+" + ?", dubiasLeaseLifetime),
				"renewals":   gorm.Expr("renewals + 1"),
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errDubiasLost
		}
		return nil
	})
}

func (lease *DubiasRunLease) release(tx *gorm.DB) error {
	removed := lease.owned(tx).Delete(&DubiasRunLease{})
	if removed.Error != nil {
		return removed.Error
	}
	if removed.RowsAffected != 1 {
		return errDubiasLost
	}
	return nil
}

func (lease *DubiasRunLease) Release(ctx context.Context) error {
	return lease.release(DB.WithContext(ctx))
}
