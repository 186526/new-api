package model

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
)

func InvitationStatus(receipt string) (*InvitationApplication, error) {
	var application InvitationApplication
	err := DB.Select("status", "reason").Where("receipt = ?", invitationDigest("receipt:"+receipt)).First(&application).Error
	return &application, err
}

func (app *InvitationApplication) publish() {
	if err := publishEntitlement(app.UserID); err != nil {
		common.SysError(common.LogText("failed to publish invitation grant %d: %s", app.ID, err))
	}
}
func (app *InvitationApplication) release(tx *gorm.DB, invite *Invitation) error {
	var user User
	if err := lockForUpdate(tx).Where("status = ?", common.UserStatusPendingApproval).First(&user, app.UserID).Error; err != nil {
		return err
	}
	changes := map[string]any{"username": placeholder(), "password": "", "email": "", "status": common.UserStatusPendingActivation}
	if invite.Mode == "open" {
		changes["display_name"] = ""
	}
	if err := tx.Model(&user).Updates(changes).Error; err != nil {
		return err
	}
	if invite.Mode == "open" {
		if err := tx.Delete(&user).Error; err != nil {
			return err
		}
	}
	if err := tx.Model(invite).UpdateColumn("occupied", gorm.Expr("occupied - 1")).Error; err != nil {
		return err
	}
	return tx.Model(&InvitationIPUsage{}).Where("invitation_id = ? AND ip = ?", invite.ID, app.IP).UpdateColumn("occupied", gorm.Expr("occupied - 1")).Error
}

func ReviewInvitation(id, actor int, approve bool, reason string) error {
	if utf8.RuneCountInString(reason) > 255 || id <= 0 {
		return ErrInvitation
	}
	var app InvitationApplication
	if err := DB.First(&app, id).Error; err != nil {
		return err
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var invite Invitation
		if err := lockForUpdate(tx).First(&invite, app.InvitationID).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where("status = ?", "pending").First(&app, id).Error; err != nil {
			return err
		}
		expired := app.ExpiresAt <= common.GetTimestamp()
		app.ActorID = actor
		if approve {
			if invite.Revoked || expired {
				return ErrInvitation
			}
			if err := app.grant(tx); err != nil {
				return err
			}
		} else {
			if actor == 0 && !expired && !invite.Revoked {
				return ErrInvitation
			}
			app.Status, app.Reason = "rejected", reason
			if expired {
				app.Status = "expired"
			}
			if invite.Revoked {
				app.Status = "revoked"
			}
			if err := app.release(tx, &invite); err != nil {
				return err
			}
		}
		return tx.Save(&app).Error
	})
	if err == nil && approve {
		app.publish()
	}
	return err
}
func UpdateInvitation(id int, expires int64, revoke bool) error {
	if id <= 0 || (!revoke && expires <= common.GetTimestamp()) {
		return ErrInvitation
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var invite Invitation
		if err := lockForUpdate(tx).Where("revoked = ?", false).First(&invite, id).Error; err != nil {
			return err
		}
		if !revoke {
			return tx.Model(&invite).Update("expires_at", expires).Error
		}
		if err := tx.Model(&invite).Update("revoked", true).Error; err != nil {
			return err
		}
		var pending []InvitationApplication
		if err := tx.Where("invitation_id = ? AND status = ?", id, "pending").Find(&pending).Error; err != nil {
			return err
		}
		for index := range pending {
			app := &pending[index]
			if err := app.release(tx, &invite); err != nil {
				return err
			}
			if err := tx.Model(app).Update("status", "revoked").Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func SweepInvitations(ctx context.Context) error {
	now := common.GetTimestamp()
	var pending []int
	if err := DB.WithContext(ctx).Model(&InvitationApplication{}).Where("status = ? AND expires_at <= ?", "pending", now).Limit(100).Pluck("id", &pending).Error; err != nil {
		return err
	}
	for _, id := range pending {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := ReviewInvitation(id, 0, false, ""); err != nil && err != gorm.ErrRecordNotFound {
			return err
		}
	}
	var users []int
	if err := DB.WithContext(ctx).Model(&EntitlementPublication{}).Where("published = ?", false).Limit(100).Pluck("user_id", &users).Error; err != nil {
		return err
	}
	for _, id := range users {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := publishEntitlement(id); err != nil {
			return err
		}
	}
	return DB.WithContext(ctx).Where("expires_at <= ?", now).Delete(&VerificationWindow{}).Error
}

func StartInvitationMaintenance(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := SweepInvitations(ctx); err != nil && ctx.Err() == nil {
					common.SysError(common.LogText("invitation maintenance failed: %s", err))
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
