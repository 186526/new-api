package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func useSafeguardClassifierTokenDB(t *testing.T) *gorm.DB {
	t.Helper()
	originalDB, originalKeyCol := DB, commonKeyCol
	t.Cleanup(func() { DB, commonKeyCol = originalDB, originalKeyCol })
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	connection, err := database.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, connection.Close()) })
	DB, commonKeyCol = database, "`key`"
	require.NoError(t, DB.AutoMigrate(&Token{}))
	require.True(t, DB.Migrator().HasColumn(&Token{}, "safeguard_classifier"))
	return DB
}

func TestTokenSafeguardClassifierRoundTrips(t *testing.T) {
	useSafeguardClassifierTokenDB(t)
	for _, tc := range []struct {
		enabled bool
		key     string
	}{{false, "safeguard-round-trip-off"}, {true, "safeguard-round-trip-on"}} {
		token := Token{Key: tc.key, Name: "safeguard", SafeguardClassifier: tc.enabled}
		require.NoError(t, token.Insert())

		var stored Token
		require.NoError(t, DB.First(&stored, token.Id).Error)
		assert.Equal(t, tc.enabled, stored.SafeguardClassifier)
	}
}

func TestLegacyTokenWithoutSafeguardClassifierReadsFalse(t *testing.T) {
	database := useSafeguardClassifierTokenDB(t)
	require.NoError(t, database.Exec(
		"INSERT INTO tokens (`key`, name) VALUES (?, ?)",
		"legacy-safeguard-token", "legacy",
	).Error)

	var stored Token
	require.NoError(t, DB.Where("`key` = ?", "legacy-safeguard-token").First(&stored).Error)
	assert.False(t, stored.SafeguardClassifier)
}
