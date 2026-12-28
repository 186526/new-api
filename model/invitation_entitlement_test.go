package model

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestInvitationRedisEntitlement(t *testing.T) {
	for _, mode := range []string{"redis", "batch", "region", "interrupted"} {
		t.Run(mode, func(t *testing.T) {
			version := inviteFixture(t)
			resetBatchUpdateTestState(t)
			server := useUserCacheMiniRedis(t)
			common.BatchUpdateEnabled = mode == "batch"
			if mode == "region" {
				useRegionLeaseMode(t)
			}
			batch, err := (RegistrationImport{VersionID: version.ID, Count: 1, ImportID: "entitlement-check"}).Import(1)
			require.NoError(t, err)
			id := batch.Accounts[0].UserID
			status, err := GetUserCache(id)
			require.NoError(t, err)
			require.Equal(t, common.UserStatusPendingActivation, status.Status)
			require.Zero(t, status.Quota)
			issue, err := (InvitationIssue{Users: []int{id}, Approval: true}).Issue(1)
			require.NoError(t, err)
			claim := inviteTicket(t, issue, "127.0.0.1", "")
			app, _, err := claim.Claim("127.0.0.1")
			require.NoError(t, err)
			status, err = GetUserCache(id)
			require.NoError(t, err)
			require.Equal(t, common.UserStatusPendingApproval, status.Status)
			require.Zero(t, status.Quota)
			if mode == "interrupted" {
				server.SetError("OOM synthetic")
			}
			require.NoError(t, ReviewInvitation(app.ID, 1, true, ""))
			if mode == "interrupted" {
				server.SetError("")
				var publication EntitlementPublication
				require.NoError(t, DB.Where("user_id = ?", id).First(&publication).Error)
				require.False(t, publication.Published)
				require.NoError(t, SweepInvitations(t.Context()))
			}
			status, err = GetUserCache(id)
			require.NoError(t, err)
			require.Equal(t, common.UserStatusEnabled, status.Status)
			require.Equal(t, 123, status.Quota)
			if mode == "region" {
				available, err := GetUserSpendableQuota(id)
				require.NoError(t, err)
				require.Zero(t, available)
				return
			}
			reserved, err := TryReserveUserQuota(id, 23)
			require.NoError(t, err)
			require.True(t, reserved)
			require.NoError(t, publishEntitlement(id))
			require.NoError(t, publishEntitlement(id))
			quota, err := GetUserQuota(id, false)
			require.NoError(t, err)
			require.Equal(t, 100, quota)
			if mode == "batch" {
				batchUpdate()
			}
			require.Equal(t, 100, getUserQuotaFromDB(t, id))
		})
	}
}

func TestInvitationConcurrentPersonalAndSharedClaim(t *testing.T) {
	version := inviteFixture(t)
	batch, err := (RegistrationImport{VersionID: version.ID, Count: 2, ImportID: "entitlement-check"}).Import(1)
	require.NoError(t, err)
	first := batch.Accounts[0].UserID
	personal, err := (InvitationIssue{Users: []int{first}}).Issue(1)
	require.NoError(t, err)
	shared, err := (InvitationIssue{Users: []int{first, batch.Accounts[1].UserID}, Mode: "code"}).Issue(1)
	require.NoError(t, err)
	ip := "192.0.2.12"
	bound := inviteTicket(t, personal, ip, "")
	coded := inviteTicket(t, shared, ip, shared.Codes[first])
	coded.Username = "other"
	var wins atomic.Int32
	var group sync.WaitGroup
	for _, claim := range []InvitationClaim{bound, coded} {
		group.Go(func() {
			if _, _, err := claim.Claim(ip); err == nil {
				wins.Add(1)
			}
		})
	}
	group.Wait()
	require.EqualValues(t, 1, wins.Load())
	var count int64
	require.NoError(t, DB.Model(&AccountEntitlementGrant{}).Where("user_id = ?", first).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Equal(t, 123, getUserQuotaFromDB(t, first))
}
func TestInvitationSubscriptionApproval(t *testing.T) {
	for _, mode := range []string{"upgrade", "drift"} {
		t.Run(mode, func(t *testing.T) {
			version := inviteFixture(t)
			plan := SubscriptionPlan{Title: "one-day upgrade", DurationUnit: "day", DurationValue: 1, UpgradeGroup: "vip", Enabled: true, MaxPurchasePerUser: 1}
			require.NoError(t, DB.Create(&plan).Error)
			policy := version.Policy
			policy.PlanIDs = []int{plan.Id}
			frozen, err := SaveTemplate(1, version.TemplateID, policy, true)
			require.NoError(t, err)
			require.Equal(t, "vip", frozen.FinalGroup)
			issue, err := (InvitationIssue{VersionID: frozen.ID, Capacity: 1, Approval: true}).Issue(1)
			require.NoError(t, err)
			ip := "127.0.0.1"
			claim := inviteTicket(t, issue, ip, "")
			app, _, err := claim.Claim(ip)
			require.NoError(t, err)
			count, err := CountUserSubscriptionsByPlan(app.UserID, plan.Id)
			require.NoError(t, err)
			require.Zero(t, count)
			if mode == "drift" {
				require.NoError(t, DB.Model(&plan).UpdateColumn("duration_value", 2).Error)
				require.Error(t, ReviewInvitation(app.ID, 1, true, ""))
				require.Zero(t, getUserQuotaFromDB(t, app.UserID))
				for _, entry := range []any{&AccountEntitlementGrant{}, &Token{}, &UserSubscription{}} {
					var rows int64
					require.NoError(t, DB.Model(entry).Where("user_id = ?", app.UserID).Count(&rows).Error)
					require.Zero(t, rows)
				}
				return
			}
			now := GetDBTimestamp()
			require.NoError(t, ReviewInvitation(app.ID, 1, true, ""))
			var subscription UserSubscription
			require.NoError(t, DB.Where("user_id = ?", app.UserID).First(&subscription).Error)
			require.GreaterOrEqual(t, subscription.StartTime, now)
			require.Equal(t, int64(86400), subscription.EndTime-subscription.StartTime)
			active, err := GetUserById(app.UserID, false)
			require.NoError(t, err)
			require.Equal(t, "vip", active.Group)
			require.NoError(t, DB.Model(&subscription).UpdateColumn("end_time", now-1).Error)
			expired, err := ExpireDueSubscriptions(50)
			require.NoError(t, err)
			require.Equal(t, 1, expired)
			reverted, err := GetUserById(app.UserID, false)
			require.NoError(t, err)
			require.Equal(t, "default", reverted.Group)
		})
	}
}
