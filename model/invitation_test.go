package model

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestInvitationRejectsMergedCSVColumns(t *testing.T) {
	input := RegistrationImport{CSV: "\"name,external_id\",email,key,display_name,note\nAda,,001,Ada,"}
	require.ErrorIs(t, input.parse(), ErrInvitation)
}

func inviteFixture(t *testing.T) *AccountTemplateVersion {
	t.Helper()
	truncateTables(t)
	tables := []any{&AccountTemplate{}, &AccountTemplateVersion{}, &Invitation{}, &InvitationTarget{}, &InvitationApplication{}, &InvitationIPUsage{}, &AccountEntitlementGrant{}, &EntitlementPublication{}, &VerificationWindow{}, &PreRegistrationBatch{}, &PreRegistration{}}
	require.NoError(t, DB.AutoMigrate(tables...))
	t.Cleanup(func() {
		for _, table := range tables {
			require.NoError(t, DB.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(table).Error)
		}
	})
	version, err := SaveTemplate(1, 0, TemplatePolicy{Name: "standard", Group: "default", Quota: 123, Token: &TemplateToken{Name: "default", Quota: 50}}, true)
	require.NoError(t, err)
	return version
}
func inviteTicket(t *testing.T, issue *IssuedInvitation, ip, key string) InvitationClaim {
	t.Helper()
	_, ticket, err := ResolveInvitation(issue.Secret, ip)
	require.NoError(t, err)
	proof := InvitationProof{Ticket: ticket, Key: key}
	claim, err := proof.Verify(ip)
	require.NoError(t, err)
	return InvitationClaim{Ticket: claim, Username: "claimant", Password: "new-password", Agreed: true}
}
func TestInvitationPendingExcludedFromTwoFAStats(t *testing.T) {
	version := inviteFixture(t)
	require.NoError(t, DB.AutoMigrate(&TwoFA{}))
	before, err := GetTwoFAStats()
	require.NoError(t, err)
	_, err = (RegistrationImport{VersionID: version.ID, ImportID: "stats", Count: 2}).Import(1)
	require.NoError(t, err)
	after, err := GetTwoFAStats()
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestInvitationUserFilters(t *testing.T) {
	version := inviteFixture(t)
	batch, err := (RegistrationImport{VersionID: version.ID, ImportID: "filter", Count: 2}).Import(1)
	require.NoError(t, err)
	filter := UserSearch{TemplateID: version.TemplateID, BatchID: batch.BatchID, ClaimStatus: "unclaimed"}
	check := func(count int64) {
		t.Helper()
		rows, total, err := filter.Search(0, 10, NewUserSortOptions("", ""))
		require.NoError(t, err)
		require.Equal(t, count, total)
		require.Len(t, rows, int(count))
		for _, row := range rows {
			require.Empty(t, row.Password)
		}
	}
	check(2)
	issue, err := (InvitationIssue{Users: []int{batch.Accounts[0].UserID}, Approval: true}).Issue(1)
	require.NoError(t, err)
	claim := inviteTicket(t, issue, "127.0.0.1", "")
	app, _, err := claim.Claim("127.0.0.1")
	require.NoError(t, err)
	check(1)
	filter.ClaimStatus = "pending"
	check(1)
	require.NoError(t, ReviewInvitation(app.ID, 1, true, ""))
	check(0)
	filter.ClaimStatus = "claimed"
	check(1)
	filter.BatchID = 0
	check(1)
	filter.TemplateID++
	check(0)
}
func TestInvitationBoundAndApproval(t *testing.T) {
	version := inviteFixture(t)
	request := RegistrationImport{VersionID: version.ID, ImportID: "stable", CSV: "name,external_id,email,key,display_name,note\nAda,1,, 001 ,Ada,\nLee,2,,002,Lee,"}
	batch, err := request.Import(1)
	require.NoError(t, err)
	retry, err := request.Import(1)
	require.NoError(t, err)
	require.Equal(t, batch, retry)
	id := batch.Accounts[0].UserID
	user, err := GetUserById(id, true)
	require.NoError(t, err)
	require.Empty(t, user.Password)
	require.Zero(t, user.Quota)
	require.Equal(t, common.UserStatusPendingActivation, user.Status)
	_, err = AdjustUserQuota(id, common.RoleRootUser, "add", 1)
	require.Error(t, err)
	issue, err := (InvitationIssue{Users: []int{id, batch.Accounts[1].UserID}, Mode: "key", CIDRs: "2001:db8::/32", Approval: true}).Issue(1)
	require.NoError(t, err)
	_, _, err = ResolveInvitation(issue.Secret, "127.0.0.1")
	require.Error(t, err)
	ip := "2001:db8::12"
	claim := inviteTicket(t, issue, ip, "001")
	app, receipt, err := claim.Claim(ip)
	require.NoError(t, err)
	require.Equal(t, id, app.UserID)
	require.NoError(t, ReviewInvitation(app.ID, 1, false, "retry"))
	status, err := InvitationStatus(receipt)
	require.NoError(t, err)
	require.Equal(t, "rejected", status.Status)
	issue, err = (InvitationIssue{Users: []int{id}, Approval: true}).Issue(1)
	require.NoError(t, err)
	claim = inviteTicket(t, issue, ip, "")
	app, _, err = claim.Claim(ip)
	require.NoError(t, err)
	var wins atomic.Int32
	var group sync.WaitGroup
	for range 2 {
		group.Go(func() {
			if ReviewInvitation(app.ID, 1, true, "") == nil {
				wins.Add(1)
			}
		})
	}
	group.Wait()
	require.EqualValues(t, 1, wins.Load())
	user, err = GetUserById(id, true)
	require.NoError(t, err)
	require.Equal(t, 123, user.Quota)
	require.Equal(t, common.UserStatusEnabled, user.Status)
	var count int64
	require.NoError(t, DB.Model(&Token{}).Where("user_id = ?", id).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
func TestInvitationRaceAndFrozenVersion(t *testing.T) {
	version := inviteFixture(t)
	invite, err := (InvitationIssue{VersionID: version.ID, Capacity: 1}).Issue(1)
	require.NoError(t, err)
	policy := version.Policy
	policy.Quota = 999
	_, err = SaveTemplate(1, version.TemplateID, policy, true)
	require.NoError(t, err)
	ip := "127.0.0.1"
	first := inviteTicket(t, invite, ip, "")
	second := inviteTicket(t, invite, ip, "")
	second.Username = "other"
	var wins atomic.Int32
	var group sync.WaitGroup
	for _, claim := range []InvitationClaim{first, second} {
		group.Go(func() {
			if app, _, err := claim.Claim(ip); err == nil {
				user, err := GetUserById(app.UserID, true)
				if err == nil && user.Quota == 123 {
					wins.Add(1)
				}
			}
		})
	}
	group.Wait()
	require.EqualValues(t, 1, wins.Load())
}
func TestInvitationEmailAndExpiry(t *testing.T) {
	version := inviteFixture(t)
	invite, err := (InvitationIssue{VersionID: version.ID, Capacity: 2, PerIP: 1, Approval: true}).Issue(1)
	require.NoError(t, err)
	ip, email := "127.0.0.1", "verified@example.com"
	_, ticket, err := ResolveInvitation(invite.Secret, ip)
	require.NoError(t, err)
	code, err := InvitationEmailCode(ticket, email, ip)
	require.NoError(t, err)
	proof := InvitationProof{Ticket: ticket, Email: email, Code: code}
	verified, err := proof.Verify(ip)
	require.NoError(t, err)
	_, err = proof.Verify(ip)
	require.Error(t, err)
	claim := InvitationClaim{Ticket: verified, Username: "claimant", Password: "new-password", Agreed: true}
	app, _, err := claim.Claim(ip)
	require.NoError(t, err)
	_, _, err = ResolveInvitation(invite.Secret, ip)
	require.Error(t, err)
	require.Error(t, ResetUserPasswordByEmail(email, "long-enough"))
	require.NoError(t, DB.Model(app).Update("expires_at", time.Now().Unix()-1).Error)
	require.NoError(t, SweepInvitations(t.Context()))
	require.NoError(t, EnsureEmailAvailable(email, 0))
	_, _, err = ResolveInvitation(invite.Secret, ip)
	require.NoError(t, err)
}
