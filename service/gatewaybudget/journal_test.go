package gatewaybudget

import (
	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func TestRollingJournalRecovery(t *testing.T) {
	for _, scenario := range []string{"unsent", "sent", "settled", "unreserved"} {
		t.Run(scenario, func(t *testing.T) {
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			raw, err := db.DB()
			require.NoError(t, err)
			raw.SetMaxOpenConns(1)
			defer raw.Close()
			require.NoError(t, db.AutoMigrate(&BudgetOperation{}))
			server := miniredis.RunT(t)
			client := budgetClient(t, server)
			rule := Window{Subject: "review-user", Seconds: 3600, Quota: 100}
			makeHold := func(id string) *Reservation {
				return New(client, Scope{Round: id, Request: id, Limits: Limits{}.WithWindow(rule)})
			}
			hold := makeHold("first")
			journal, err := hold.Prepare(t.Context(), db, nil, 90)
			require.NoError(t, err)
			defer journal.stop()
			if scenario != "unreserved" {
				_, err = hold.Reserve(t.Context(), 90)
				require.NoError(t, err)
				journal, err = hold.Prepare(t.Context(), db, journal, 90)
				require.NoError(t, err)
			}
			if scenario == "sent" || scenario == "settled" {
				require.NoError(t, journal.MarkSent(t.Context()))
			}
			if scenario == "settled" {
				require.NoError(t, journal.Decide(25))
			}
			require.NoError(t, db.Model(&BudgetOperation{}).Where("owner = ?", hold.owner).Update("lease_until", time.Now().Unix()-1).Error)
			for range 2 {
				require.NoError(t, Recover(t.Context(), db, client))
			}
			var item BudgetOperation
			require.NoError(t, db.First(&item).Error)
			t.Logf("status=%s reserved=%d actual=%d", item.Status, item.Reserved, item.Actual)
			switch scenario {
			case "unreserved":
				require.Equal(t, review, item.Status)
			case "sent":
				require.Equal(t, review, item.Status)
				_, err = makeHold("second").Reserve(t.Context(), 11)
				require.ErrorIs(t, err, ErrLimit)
			case "settled":
				require.Equal(t, completed, item.Status)
				_, err = makeHold("second").Reserve(t.Context(), 76)
				require.ErrorIs(t, err, ErrLimit)
				_, err = makeHold("third").Reserve(t.Context(), 75)
				require.NoError(t, err)
			case "unsent":
				require.Equal(t, completed, item.Status)
				_, err = makeHold("second").Reserve(t.Context(), 100)
				require.NoError(t, err)
			}
		})
	}
}
