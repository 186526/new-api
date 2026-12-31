package model

import (
	"errors"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only the discriminator and its derived index change. Never save a copy of
// the channel, since key rotation and accounting may continue concurrently.
func ConvertTypeSafeChannel(id int, restore bool) error {
	from, to := constant.ChannelTypeOpenAI, constant.ChannelTypeTypeSafe
	if restore {
		from, to = to, from
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND type = ?", id, from).First(&channel).Error; err != nil {
			return err
		}
		if len(channel.GetModels()) == 0 {
			return errors.New("empty channel")
		}
		for _, name := range channel.GetModels() {
			if !common.IsSystemOneModel(strings.TrimSpace(name)) {
				return errors.New("channel must contain only Jev models")
			}
		}
		result := tx.Model(&Channel{}).Where("id = ? AND type = ?", id, from).Update("type", to)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("channel changed during conversion")
		}
		channel.Type = to
		return channel.UpdateAbilities(tx)
	})
}
