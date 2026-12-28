package model

import (
	"encoding/json"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type InvitationIssue struct {
	VersionID int    `json:"version_id"`
	Users     []int  `json:"user_ids"`
	Mode      string `json:"mode"`
	Label     string `json:"label"`
	Capacity  int    `json:"capacity"`
	PerIP     int    `json:"per_ip"`
	CIDRs     string `json:"cidrs"`
	Approval  bool   `json:"approval"`
	ExpiresAt int64  `json:"expires_at"`
}
type IssuedInvitation struct {
	Invitation
	Secret string         `json:"secret"`
	Codes  map[int]string `json:"codes,omitempty"`
}

func matchesSource(rules string, ip string) bool {
	address, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	if rules == "" {
		return true
	}
	matched := false
	for _, rule := range strings.Fields(strings.ReplaceAll(rules, ",", " ")) {
		prefix, err := netip.ParsePrefix(rule)
		if err != nil {
			single, err := netip.ParseAddr(rule)
			if err != nil {
				return false
			}
			matched = matched || single.Unmap() == address.Unmap()
		} else {
			matched = matched || prefix.Contains(address.Unmap())
		}
	}
	return matched
}

func (input InvitationIssue) Issue(actor int) (*IssuedInvitation, error) {
	if input.ExpiresAt == 0 {
		input.ExpiresAt = time.Now().Add(7 * 24 * time.Hour).Unix()
	}
	if input.ExpiresAt <= common.GetTimestamp() || input.PerIP < 0 || len(input.Label) > 64 || len(input.Users) > registrationLimit {
		return nil, ErrInvitation
	}
	for _, rule := range strings.Fields(strings.ReplaceAll(input.CIDRs, ",", " ")) {
		if _, err := netip.ParsePrefix(rule); err != nil {
			if _, err := netip.ParseAddr(rule); err != nil {
				return nil, ErrInvitation
			}
		}
	}
	switch len(input.Users) {
	case 0:
		if input.Capacity <= 0 || input.Capacity > 1000000 {
			return nil, ErrInvitation
		}
		input.Mode = "open"
	case 1:
		input.Mode = "single"
	default:
		if input.Mode != "code" && input.Mode != "key" && input.Mode != "email" {
			return nil, ErrInvitation
		}
	}
	if len(input.Users) > 0 {
		input.Capacity = len(input.Users)
		input.VersionID = 0
	}
	result := IssuedInvitation{Secret: common.GetUUID(), Codes: map[int]string{}}
	result.Invitation = Invitation{ActorID: actor, Hash: invitationDigest(result.Secret), Mode: input.Mode, VersionID: input.VersionID,
		Capacity: input.Capacity, ExpiresAt: input.ExpiresAt, CIDRs: input.CIDRs, PerIP: input.PerIP, Approval: input.Approval, Label: input.Label}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if input.Mode == "open" {
			if _, err := activeTemplate(tx, input.VersionID); err != nil {
				return err
			}
		}
		if err := tx.Create(&result.Invitation).Error; err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, id := range input.Users {
			if id <= 0 || seen[id] {
				return ErrInvitation
			}
			seen[id] = true
			if err := result.bind(tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	return &result, err
}

func (issued *IssuedInvitation) bind(tx *gorm.DB, id int) error {
	var row PreRegistration
	if err := tx.Where("user_id = ?", id).First(&row).Error; err != nil {
		return err
	}
	var user User
	if err := lockForUpdate(tx).Where("status = ?", common.UserStatusPendingActivation).First(&user, id).Error; err != nil {
		return err
	}
	if _, err := activeTemplate(tx, row.VersionID); err != nil {
		return err
	}
	target := InvitationTarget{UserID: id, InvitationID: issued.ID}
	switch issued.Mode {
	case "key":
		target.MatchHash = row.KeyHash
	case "code":
		issued.Codes[id] = common.GetUUID()
		target.MatchHash = invitationDigest("code:" + issued.Codes[id])
	case "email":
		if row.Email == "" {
			return ErrInvitation
		}
		target.MatchHash = invitationDigest("email:" + row.Email)
	case "single":
		target.MatchHash = invitationDigest("single:")
	}
	if target.MatchHash == "" {
		return ErrInvitation
	}
	return tx.Create(&target).Error
}

func availableInvitation(tx *gorm.DB, hash, ip string) (*Invitation, error) {
	var invite Invitation
	err := tx.Session(&gorm.Session{}).Where("hash = ? AND revoked = ? AND expires_at > ? AND occupied < capacity", hash, false, common.GetTimestamp()).First(&invite).Error
	if err != nil {
		return nil, err
	}
	if !matchesSource(invite.CIDRs, ip) {
		return nil, ErrInvitation
	}
	if invite.PerIP > 0 {
		var usage InvitationIPUsage
		if err := tx.Session(&gorm.Session{}).Where("invitation_id = ? AND ip = ?", invite.ID, ip).Limit(1).Find(&usage).Error; err != nil {
			return nil, err
		}
		if usage.Occupied >= invite.PerIP {
			return nil, ErrInvitation
		}
	}
	return &invite, nil
}

func ResolveInvitation(secret, ip string) (*Invitation, string, error) {
	invite, err := availableInvitation(DB, invitationDigest(secret), ip)
	if err != nil {
		return nil, "", err
	}
	ticket, _, err := CreateAuthFlow(AuthFlowCreate{Purpose: "invite", Provider: invite.Hash, SessionId: ip, ExpiresAt: time.Now().Add(15 * time.Minute)})
	return invite, ticket, err
}
func invitationFlow(ticket, ip string) (*AuthFlow, *Invitation, error) {
	flow, err := GetAuthFlow(ticket, AuthFlowMatch{Purpose: "invite", SessionId: ip})
	if err != nil {
		return nil, nil, err
	}
	invite, err := availableInvitation(DB, flow.Provider, ip)
	return flow, invite, err
}
func InvitationEmailCode(ticket, email, ip string) (string, error) {
	flow, invite, err := invitationFlow(ticket, ip)
	if err != nil {
		return "", err
	}
	if err := limitVerification("invite-send", email, ip, invite.Hash); err != nil {
		return "", err
	}
	code, _, err := CreateAuthFlow(AuthFlowCreate{Purpose: "invite_email", Provider: invite.Hash, SessionId: flow.TokenHash, Payload: email,
		ExpiresAt: time.Now().Add(time.Duration(common.VerificationValidMinutes) * time.Minute)})
	return code, err
}

type InvitationProof struct {
	Ticket string `json:"ticket"`
	Key    string `json:"key"`
	Email  string `json:"email"`
	Code   string `json:"code"`
}
type verifiedIdentity struct {
	UserID int
	Email  string
}

func (proof InvitationProof) Verify(ip string) (string, error) {
	flow, invite, err := invitationFlow(proof.Ticket, ip)
	if err != nil {
		return "", err
	}
	proof.Email = NormalizeEmail(proof.Email)
	if err := limitVerification("invite-verify", proof.Email, ip, invite.Hash); err != nil {
		return "", err
	}
	if common.EmailVerificationEnabled || invite.Mode == "email" || proof.Email != "" {
		if proof.Email == "" {
			return "", ErrInvitation
		}
		verified, err := ConsumeAuthFlow(proof.Code, AuthFlowMatch{Purpose: "invite_email", Provider: invite.Hash, SessionId: flow.TokenHash})
		if err != nil || verified.Payload != proof.Email {
			return "", ErrInvitation
		}
	}
	identity := verifiedIdentity{Email: proof.Email}
	if invite.Mode != "open" {
		key := strings.TrimSpace(proof.Key)
		switch invite.Mode {
		case "single":
			key = ""
		case "email":
			key = proof.Email
		}
		var target InvitationTarget
		digest := invitationDigest(invite.Mode + ":" + key)
		if err := DB.Where("invitation_id = ? AND match_hash = ?", invite.ID, digest).First(&target).Error; err != nil {
			return "", err
		}
		identity.UserID = target.UserID
	}
	payload, err := json.Marshal(identity)
	if err != nil {
		return "", err
	}
	var token string
	_, err = ConsumeAuthFlowWithAction(proof.Ticket, AuthFlowMatch{Purpose: "invite", SessionId: ip}, func(tx *gorm.DB, _ *AuthFlow) error {
		var issueErr error
		token, _, issueErr = createAuthFlowWithTx(tx, AuthFlowCreate{Purpose: "invite_claim", Provider: invite.Hash, SessionId: ip, Payload: string(payload), ExpiresAt: flow.ExpiresAt})
		return issueErr
	})
	return token, err
}

type InvitationClaim struct {
	Ticket   string `json:"ticket"`
	Username string `json:"username"`
	Password string `json:"password"`
	Agreed   bool   `json:"agreed"`
}

func (claim InvitationClaim) Claim(ip string) (*InvitationApplication, string, error) {
	claim.Username = strings.TrimSpace(claim.Username)
	if !claim.Agreed || claim.Username == "" || utf8.RuneCountInString(claim.Username) > UserNameMaxLength || strings.ContainsAny(claim.Username, "@\r\n\x00") {
		return nil, "", ErrInvitation
	}
	match := AuthFlowMatch{Purpose: "invite_claim", SessionId: ip}
	if _, err := GetAuthFlow(claim.Ticket, match); err != nil {
		return nil, "", err
	}
	hash, err := common.HashAccountPassword(claim.Password)
	if err != nil {
		return nil, "", err
	}
	receipt := common.GetUUID()
	app := InvitationApplication{IP: ip, Receipt: invitationDigest("receipt:" + receipt), Status: "pending", ExpiresAt: time.Now().Add(7 * 24 * time.Hour).Unix()}
	_, err = ConsumeAuthFlowWithAction(claim.Ticket, match, func(tx *gorm.DB, flow *AuthFlow) error {
		invite, err := availableInvitation(lockForUpdate(tx), flow.Provider, ip)
		if err != nil {
			return err
		}
		var identity verifiedIdentity
		if err := json.Unmarshal([]byte(flow.Payload), &identity); err != nil {
			return err
		}
		if common.EmailVerificationEnabled && identity.Email == "" {
			return ErrInvitation
		}
		if err := invite.occupy(tx, ip); err != nil {
			return err
		}
		app.InvitationID, app.VersionID, app.UserID = invite.ID, invite.VersionID, identity.UserID
		if err := app.initialize(tx, identity.Email, claim.Username, hash); err != nil {
			return err
		}
		if err := tx.Create(&app).Error; err != nil {
			return err
		}
		if invite.Approval {
			return nil
		}
		if err := app.grant(tx); err != nil {
			return err
		}
		return tx.Save(&app).Error
	})
	if err != nil {
		return nil, "", err
	}
	if app.Status == "approved" {
		app.publish()
	}
	return &app, receipt, nil
}
func (invite Invitation) occupy(tx *gorm.DB, ip string) error {
	result := tx.Model(&Invitation{}).Where("id = ? AND occupied < capacity", invite.ID).UpdateColumn("occupied", gorm.Expr("occupied + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInvitation
	}
	usage := InvitationIPUsage{InvitationID: invite.ID, IP: ip}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&usage).Error; err != nil {
		return err
	}
	query := tx.Model(&InvitationIPUsage{}).Where("invitation_id = ? AND ip = ?", invite.ID, ip)
	if invite.PerIP > 0 {
		query = query.Where("occupied < ?", invite.PerIP)
	}
	result = query.UpdateColumn("occupied", gorm.Expr("occupied + 1"))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInvitation
	}
	return nil
}
func (app *InvitationApplication) initialize(tx *gorm.DB, email, username, hash string) error {
	if err := lockNormalizedEmail(tx, email); err != nil {
		return err
	}
	if err := ensureEmailAvailableWithTx(tx, email, 0); err != nil {
		return err
	}
	if app.UserID == 0 {
		user := User{Username: username, Password: hash, Email: email, DisplayName: username, Status: common.UserStatusPendingApproval, AffCode: common.GetUUID()}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		app.UserID = user.Id
		return nil
	}
	var registration PreRegistration
	if err := tx.Where("user_id = ?", app.UserID).First(&registration).Error; err != nil {
		return err
	}
	app.VersionID = registration.VersionID
	changes := map[string]any{"username": username, "password": hash, "email": email, "status": common.UserStatusPendingApproval}
	result := tx.Model(&User{}).Where("id = ? AND status = ?", app.UserID, common.UserStatusPendingActivation).Updates(changes)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrInvitation
	}
	return nil
}
