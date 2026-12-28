package model

import (
	"errors"
	"github.com/186526/new-api/common"
	"time"
)

var ErrInvitation = errors.New("invitation unavailable")

func (user User) PendingInvitation() bool {
	return user.Status == common.UserStatusPendingActivation || user.Status == common.UserStatusPendingApproval
}

type AccountTemplate struct {
	ID        int    `json:"id"`
	Name      string `json:"name" gorm:"size:100"`
	Enabled   bool   `json:"enabled"`
	VersionID int    `json:"version_id"`
}
type AccountTemplateVersion struct {
	ID          int            `json:"id"`
	TemplateID  int            `json:"template_id" gorm:"index"`
	Policy      TemplatePolicy `json:"policy" gorm:"serializer:json;type:text"`
	PlansDigest string         `json:"-" gorm:"size:64"`
	FinalGroup  string         `json:"final_group" gorm:"size:64"`
	CreatedAt   time.Time      `json:"created_at"`
	ActorID     int            `json:"actor_id"`
}
type TemplatePolicy struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Note        string         `json:"note"`
	Quota       int            `json:"quota"`
	Group       string         `json:"group"`
	PlanIDs     []int          `json:"plan_ids"`
	Language    string         `json:"language"`
	Sidebar     string         `json:"sidebar_modules"`
	Billing     string         `json:"billing_preference"`
	Token       *TemplateToken `json:"token,omitempty"`
}
type TemplateToken struct {
	Name      string `json:"name"`
	Quota     int    `json:"quota"`
	Unlimited bool   `json:"unlimited"`
	Days      int    `json:"days"`
	Models    string `json:"models"`
	Group     string `json:"group"`
}

type PreRegistrationBatch struct {
	ID        int       `json:"id"`
	ImportID  string    `json:"import_id" gorm:"size:80;uniqueIndex"`
	Digest    string    `json:"-" gorm:"size:64"`
	ActorID   int       `json:"actor_id"`
	VersionID int       `json:"version_id"`
	Count     int       `json:"count"`
	CreatedAt time.Time `json:"created_at"`
}
type RegistrationRow struct {
	Name        string `json:"name" gorm:"size:100"`
	ExternalID  string `json:"external_id" gorm:"size:100"`
	Email       string `json:"email" gorm:"size:100"`
	DisplayName string `json:"display_name" gorm:"size:20"`
	Note        string `json:"note" gorm:"size:255"`
	Key         string `json:"key,omitempty" gorm:"-"`
}
type PreRegistration struct {
	ID              int    `json:"id"`
	UserID          int    `json:"user_id" gorm:"uniqueIndex"`
	BatchID         int    `json:"batch_id" gorm:"uniqueIndex:registration_row"`
	RowNumber       int    `json:"row" gorm:"uniqueIndex:registration_row"`
	VersionID       int    `json:"version_id" gorm:"index"`
	KeyHash         string `json:"-" gorm:"size:64"`
	RegistrationRow `gorm:"embedded"`
}

type Invitation struct {
	ID        int       `json:"id"`
	Hash      string    `json:"-" gorm:"size:64;uniqueIndex"`
	VersionID int       `json:"version_id"`
	ActorID   int       `json:"actor_id"`
	Mode      string    `json:"mode" gorm:"size:16"`
	Label     string    `json:"label" gorm:"size:64"`
	Capacity  int       `json:"capacity"`
	Occupied  int       `json:"occupied"`
	Used      int       `json:"used"`
	PerIP     int       `json:"per_ip"`
	CIDRs     string    `json:"cidrs" gorm:"type:text"`
	Approval  bool      `json:"approval"`
	Revoked   bool      `json:"revoked"`
	ExpiresAt int64     `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}
type InvitationTarget struct {
	ID           int
	InvitationID int `gorm:"uniqueIndex:invite_target"`
	UserID       int
	MatchHash    string `gorm:"size:64;uniqueIndex:invite_target"`
}
type InvitationIPUsage struct {
	ID           int
	InvitationID int    `gorm:"uniqueIndex:invite_ip"`
	IP           string `gorm:"size:45;uniqueIndex:invite_ip"`
	Occupied     int
}
type InvitationApplication struct {
	ID           int       `json:"id"`
	InvitationID int       `json:"invitation_id" gorm:"index"`
	UserID       int       `json:"user_id" gorm:"index"`
	VersionID    int       `json:"version_id"`
	IP           string    `json:"ip" gorm:"size:45"`
	Status       string    `json:"status" gorm:"size:16;index"`
	Reason       string    `json:"reason" gorm:"size:255"`
	ActorID      int       `json:"actor_id"`
	Receipt      string    `json:"-" gorm:"size:64;uniqueIndex"`
	ExpiresAt    int64     `json:"expires_at" gorm:"index"`
	CreatedAt    time.Time `json:"created_at"`
}
type AccountEntitlementGrant struct {
	ID            int
	ApplicationID int `gorm:"uniqueIndex"`
	UserID        int `gorm:"uniqueIndex"`
	VersionID     int
	Quota         int
	CreatedAt     time.Time
}
type EntitlementPublication struct {
	ID        int
	UserID    int  `gorm:"uniqueIndex"`
	Published bool `gorm:"index"`
}
type VerificationWindow struct {
	ID        int
	Digest    string `gorm:"size:64;uniqueIndex"`
	Attempts  int
	ExpiresAt int64 `gorm:"index"`
}
