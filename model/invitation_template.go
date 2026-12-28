package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

func TemplateFromUser(id int) (TemplatePolicy, error) {
	var user User
	if err := DB.Where("role = ? AND status = ?", common.RoleCommonUser, common.UserStatusEnabled).First(&user, id).Error; err != nil {
		return TemplatePolicy{}, err
	}
	prefs := user.GetSetting()
	policy := TemplatePolicy{Group: user.Group, Quota: user.Quota, Language: prefs.Language, Sidebar: prefs.SidebarModules, Billing: prefs.BillingPreference}
	err := DB.Model(&UserSubscription{}).Where("user_id = ? AND status = ? AND end_time > ?", id, "active", common.GetTimestamp()).Order("id").Pluck("plan_id", &policy.PlanIDs).Error
	return policy, err
}

func (policy TemplatePolicy) validate() error {
	if strings.TrimSpace(policy.Name) == "" || utf8.RuneCountInString(policy.Name) > 100 || !ratio_setting.ContainsGroupRatio(policy.Group) ||
		policy.Quota < 0 || policy.Quota > common.MaxWalletQuota || len(policy.PlanIDs) > 64 || len(policy.Sidebar) > 16384 {
		return ErrInvitation
	}
	if policy.Billing != "" && common.NormalizeBillingPreference(policy.Billing) != policy.Billing {
		return ErrInvitation
	}
	if policy.Sidebar != "" && !json.Valid([]byte(policy.Sidebar)) {
		return ErrInvitation
	}
	switch policy.Language {
	case "", "zh", "zh-TW", "en", "fr", "ja", "ru", "vi":
	default:
		return ErrInvitation
	}
	if key := policy.Token; key != nil {
		if strings.TrimSpace(key.Name) == "" || utf8.RuneCountInString(key.Name) > 30 || key.Quota < 0 || key.Quota > common.MaxQuota ||
			key.Days < 0 || key.Days > 36500 || (key.Group != "" && !ratio_setting.ContainsGroupRatio(key.Group)) {
			return ErrInvitation
		}
	}
	return nil
}

func (version *AccountTemplateVersion) checkPlans(tx *gorm.DB) ([]SubscriptionPlan, error) {
	if err := version.Policy.validate(); err != nil {
		return nil, err
	}
	plans := make([]SubscriptionPlan, 0, len(version.Policy.PlanIDs))
	counts := make(map[int]int)
	upgrade := ""
	for _, id := range version.Policy.PlanIDs {
		var plan SubscriptionPlan
		if id <= 0 {
			return nil, ErrInvitation
		}
		if err := lockForUpdate(tx).Where("enabled = ?", true).First(&plan, id).Error; err != nil {
			return nil, err
		}
		counts[id]++
		if plan.MaxPurchasePerUser > 0 && counts[id] > plan.MaxPurchasePerUser {
			return nil, ErrInvitation
		}
		if _, err := calcPlanEndTime(time.Now(), &plan); err != nil {
			return nil, err
		}
		if plan.UpgradeGroup != "" {
			if upgrade != "" || !ratio_setting.ContainsGroupRatio(plan.UpgradeGroup) {
				return nil, ErrInvitation
			}
			upgrade = plan.UpgradeGroup
		}
		plans = append(plans, plan)
	}
	raw, err := json.Marshal(plans)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if version.ID != 0 && version.PlansDigest != digest {
		return nil, ErrInvitation
	}
	version.PlansDigest = digest
	version.FinalGroup = version.Policy.Group
	if upgrade != "" {
		version.FinalGroup = upgrade
	}
	return plans, nil
}

func SaveTemplate(actor, id int, policy TemplatePolicy, enabled bool) (*AccountTemplateVersion, error) {
	version := AccountTemplateVersion{ActorID: actor, Policy: policy}
	err := DB.Transaction(func(tx *gorm.DB) error {
		template := AccountTemplate{Name: policy.Name, Enabled: enabled}
		if id != 0 {
			if err := lockForUpdate(tx).First(&template, id).Error; err != nil {
				return err
			}
			template.Name, template.Enabled = policy.Name, enabled
		} else if err := tx.Create(&template).Error; err != nil {
			return err
		}
		version.TemplateID = template.ID
		if _, err := version.checkPlans(tx); err != nil {
			return err
		}
		if err := tx.Create(&version).Error; err != nil {
			return err
		}
		template.VersionID = version.ID
		return tx.Save(&template).Error
	})
	return &version, err
}

func activeTemplate(tx *gorm.DB, id int) (*AccountTemplateVersion, error) {
	var version AccountTemplateVersion
	if id <= 0 {
		return nil, ErrInvitation
	}
	if err := tx.First(&version, id).Error; err != nil {
		return nil, err
	}
	var template AccountTemplate
	if err := tx.Where("enabled = ?", true).First(&template, version.TemplateID).Error; err != nil {
		return nil, err
	}
	if _, err := version.checkPlans(tx); err != nil {
		return nil, err
	}
	return &version, nil
}

func (policy TemplatePolicy) createToken(tx *gorm.DB, userID int) error {
	key := policy.Token
	if key == nil {
		return nil
	}
	value, err := common.GenerateKey()
	if err != nil {
		return err
	}
	now := common.GetTimestamp()
	expires := int64(-1)
	if key.Days > 0 {
		expires = now + int64(key.Days)*86400
	}
	return tx.Create(&Token{UserId: userID, Name: key.Name, Key: value, CreatedTime: now, AccessedTime: now,
		ExpiredTime: expires, RemainQuota: key.Quota, UnlimitedQuota: key.Unlimited, Group: key.Group, ModelLimits: key.Models, ModelLimitsEnabled: key.Models != ""}).Error
}

func (application *InvitationApplication) grant(tx *gorm.DB) error {
	var version AccountTemplateVersion
	if err := tx.First(&version, application.VersionID).Error; err != nil {
		return err
	}
	plans, err := version.checkPlans(tx)
	if err != nil {
		return err
	}
	id := application.UserID
	var user User
	if err := lockForUpdate(tx).Where("status = ? AND quota = ? AND role = ?", common.UserStatusPendingApproval, 0, common.RoleCommonUser).First(&user, id).Error; err != nil {
		return err
	}
	policy := version.Policy
	grant := AccountEntitlementGrant{UserID: id, VersionID: version.ID, ApplicationID: application.ID, Quota: policy.Quota}
	if err := tx.Create(&grant).Error; err != nil {
		return err
	}
	user.SetSetting(dto.UserSetting{Language: policy.Language, SidebarModules: policy.Sidebar, BillingPreference: policy.Billing})
	// Pending identities have no sessions or spendable ledger. Publish only after commit.
	if err := tx.Model(&user).Updates(map[string]any{"quota": policy.Quota, "group": policy.Group, "setting": user.Setting,
		"auth_version": gorm.Expr("auth_version + 1"), "status": common.UserStatusEnabled}).Error; err != nil {
		return err
	}
	for index := range plans {
		if _, err := CreateUserSubscriptionFromPlanTx(tx, id, &plans[index], "invitation"); err != nil {
			return err
		}
	}
	if err := policy.createToken(tx, id); err != nil {
		return err
	}
	if err := tx.Create(&EntitlementPublication{UserID: id}).Error; err != nil {
		return err
	}
	application.Status = "approved"
	return tx.Model(&Invitation{}).Where("id = ?", application.InvitationID).UpdateColumn("used", gorm.Expr("used + 1")).Error
}

func publishEntitlement(id int) error {
	user, err := GetUserById(id, false)
	if err != nil {
		return err
	}
	// populateUserCache seeds only absent signed ledgers, preserving subsequent debits on redelivery.
	if err := populateUserCache(*user); err != nil {
		return err
	}
	return DB.Model(&EntitlementPublication{}).Where("user_id = ? AND published = ?", id, false).Update("published", true).Error
}
