package model

import (
	"context"

	"gorm.io/gorm"
)

const dubiasCleanupLimit = 100

// CleanupDubiasRounds bounds both statements per table and rechecks expiry
// on delete, including when several management nodes selected the same rows.
func CleanupDubiasRounds(ctx context.Context) error {
	tx := DB.WithContext(ctx)
	now, err := dubiasNow(tx)
	if err != nil {
		return err
	}
	var leases []int64
	cutoff := now - dubiasLeaseGrace
	if err := tx.Model(&DubiasRunLease{}).Where("expires_at < ?", cutoff).Order("expires_at").Limit(dubiasCleanupLimit).Pluck("quote_id", &leases).Error; err != nil {
		return err
	}
	if len(leases) > 0 {
		if err := tx.Where("quote_id IN ? AND expires_at < ?", leases, cutoff).Delete(&DubiasRunLease{}).Error; err != nil {
			return err
		}
	}
	unreferenced := func() *gorm.DB {
		pins := tx.Model(&DubiasRunLease{}).Select("quote_id")
		return tx.Model(&DubiasQuote{}).Where("expires_at <= ? AND id NOT IN (?)", now, pins)
	}
	var ids []int64
	if err := unreferenced().Order("expires_at").Limit(dubiasCleanupLimit).Pluck("id", &ids).Error; err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	return unreferenced().Where("id IN ?", ids).Delete(&DubiasQuote{}).Error
}

func deleteDubiasRounds(tx *gorm.DB, userID int) error {
	if err := tx.Where("user_id = ?", userID).Delete(&DubiasRunLease{}).Error; err != nil {
		return err
	}
	return tx.Where("user_id = ?", userID).Delete(&DubiasQuote{}).Error
}
