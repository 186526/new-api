package model

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

type PluginRelease struct {
	ID        int64    `json:"id"`
	PluginKey string   `json:"key" gorm:"size:64;uniqueIndex:idx_release_identity,priority:1"`
	Version   string   `json:"version" gorm:"size:64;uniqueIndex:idx_release_identity,priority:2"`
	Kind      string   `json:"kind" gorm:"size:16;uniqueIndex:idx_release_identity,priority:3"`
	Digest    string   `json:"sha256" gorm:"size:64"`
	Source    LongText `json:"-"`
	CreatedAt int64    `json:"created_at"`
}

type PluginBinding struct {
	ID        int64    `json:"id"`
	ReleaseID int64    `json:"release_id" gorm:"index"`
	Name      string   `json:"name" gorm:"size:128;uniqueIndex"`
	ChannelID int      `json:"channel_id"`
	ModelName string   `json:"model" gorm:"size:255"`
	Config    LongText `json:"-"`
	Enabled   bool     `json:"enabled" gorm:"index"`
	UpdatedAt int64    `json:"updated_at"`
}

// An install never changes the running version, including on a repeated download.
func InstallInactiveTaskPlugin(ctx context.Context, item TaskPlugin) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var previous TaskPlugin
		err := tx.Where(&TaskPlugin{Key: item.Key, Version: item.Version}).Take(&previous).Error
		if err == nil {
			if previous.SourceHash != item.SourceHash || previous.Source != item.Source {
				return gorm.ErrDuplicatedKey
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var count int64
		if err := tx.Model(&TaskPlugin{}).Where(&TaskPlugin{Key: item.Key, Active: true}).Count(&count).Error; err != nil {
			return err
		}
		item.Active = count == 0
		item.Enabled = false
		item.CreatedAt = time.Now().Unix()
		return tx.Create(&item).Error
	})
}

func SavePluginRelease(ctx context.Context, item *PluginRelease) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(item).Error; err != nil {
			return err
		}
		var stored PluginRelease
		if err := tx.Where("plugin_key = ? AND version = ? AND kind = ?", item.PluginKey, item.Version, item.Kind).Take(&stored).Error; err != nil {
			return err
		}
		if stored.Digest != item.Digest || stored.Source != item.Source {
			return gorm.ErrDuplicatedKey
		}
		*item = stored
		return nil
	})
}
