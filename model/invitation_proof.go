package model

import (
	"fmt"
	"time"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Commit throttles separately so a rejected code still consumes an attempt.
func limitVerification(action, email, ip, invite string) error {
	window := time.Now().Unix() / 600
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, dimension := range []struct {
			name, value string
			limit       int
		}{{"ip", ip, 30}, {"email", email, 5}, {"invitation", invite, 200}} {
			if dimension.value == "" {
				continue
			}
			digest := invitationDigest(fmt.Sprintf("%s:%d:%s:%s", action, window, dimension.name, dimension.value))
			row := VerificationWindow{Digest: digest, ExpiresAt: (window + 1) * 600}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
			result := tx.Model(&VerificationWindow{}).Where("digest = ? AND attempts < ?", digest, dimension.limit).UpdateColumn("attempts", gorm.Expr("attempts + 1"))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrAuthFlowInvalid
			}
		}
		return nil
	})
}
func passwordResetMatch(user *User) AuthFlowMatch {
	return AuthFlowMatch{Purpose: "password_reset", UserId: user.Id, Provider: invitationDigest(fmt.Sprintf("reset:%d:%s", user.AuthVersion, NormalizeEmail(user.Email)))}
}
func NewPasswordReset(user *User, ip string) (string, error) {
	if user.Status != common.UserStatusEnabled {
		return "", ErrAuthFlowInvalid
	}
	if err := limitVerification("reset-send", user.Email, ip, ""); err != nil {
		return "", err
	}
	match := passwordResetMatch(user)
	code, _, err := CreateAuthFlow(AuthFlowCreate{Purpose: match.Purpose, UserId: user.Id, Provider: match.Provider,
		ExpiresAt: time.Now().Add(time.Duration(common.VerificationValidMinutes) * time.Minute)})
	return code, err
}
func RedeemPasswordReset(email, code, password, ip string) error {
	if err := limitVerification("reset-verify", email, ip, ""); err != nil {
		return err
	}
	user, err := GetUniqueUserByEmail(email)
	if err != nil || user.Status != common.UserStatusEnabled {
		return ErrAuthFlowInvalid
	}
	match := passwordResetMatch(user)
	_, err = ConsumeAuthFlowWithAction(code, match, func(tx *gorm.DB, flow *AuthFlow) error {
		hash, err := common.HashAccountPassword(password)
		if err != nil {
			return err
		}
		return replacePassword(tx, user, hash)
	})
	if err != nil {
		return err
	}
	return finishPasswordReset(user.Id)
}
func replacePassword(tx *gorm.DB, user *User, hash string) error {
	var current User
	if err := lockForUpdate(tx).First(&current, user.Id).Error; err != nil {
		return err
	}
	if current.Status != common.UserStatusEnabled || current.AuthVersion != user.AuthVersion || current.Email != user.Email {
		return ErrAuthFlowInvalid
	}
	if _, err := IncrementUserAuthVersionWithTx(tx, user.Id); err != nil {
		return err
	}
	return tx.Model(&current).Update("password", hash).Error
}
func finishPasswordReset(id int) error {
	if err := PublishUserAuthCache(id); err != nil {
		return err
	}
	_, err := RevokeAllUserSessions(id, "password_reset")
	return err
}
