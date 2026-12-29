package service

import (
	"testing"

	"github.com/186526/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDubiasCleanupKeepsActiveLeaseAndBoundsEachPass(t *testing.T) {
	tx, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := tx.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = tx
	t.Cleanup(func() { model.DB = previous; require.NoError(t, pool.Close()) })
	require.NoError(t, tx.AutoMigrate(&model.DubiasQuote{}, &model.DubiasRunLease{}))
	for id := int64(1); id <= 102; id++ {
		require.NoError(t, tx.Create(&model.DubiasRunLease{UserID: int(id), QuoteID: id, ExpiresAt: 1}).Error)
	}
	active := &model.DubiasRunLease{UserID: 103, QuoteID: 103, ExpiresAt: 4102444800}
	require.NoError(t, tx.Create(active).Error)
	var remaining int64
	for _, expected := range []int64{3, 1} {
		require.NoError(t, cleanupDubiasRounds())
		require.NoError(t, tx.Model(&model.DubiasRunLease{}).Count(&remaining).Error)
		require.Equal(t, expected, remaining)
		require.NoError(t, active.Check(t.Context()))
	}
}
