package controller

import (
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/i18n"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
)

func invitationEnabled() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap["InvitationRegisterEnabled"] == "true" && common.PasswordLoginEnabled
}
func RequireInvitation(ctx *gin.Context) {
	address, err := netip.ParseAddr(ctx.ClientIP())
	if !invitationEnabled() || err != nil || address.Zone() != "" {
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": i18n.T(ctx, i18n.MsgInvitationUnavailable)})
		return
	}
	ctx.Set("invitation_source", address.Unmap().String())
}
func invitationResult(ctx *gin.Context, data any, err error) {
	if err != nil {
		common.ApiErrorI18n(ctx, i18n.MsgInvitationUnavailable)
		return
	}
	common.ApiSuccess(ctx, data)
}
func inviteBody(ctx *gin.Context, body any) bool {
	if ctx.ShouldBindJSON(body) != nil {
		common.ApiErrorT(ctx, "Invalid parameters")
		return false
	}
	return true
}
func ResolveInvitation(ctx *gin.Context) {
	var request struct {
		Secret string `json:"secret"`
	}
	if !inviteBody(ctx, &request) {
		return
	}
	invite, ticket, err := model.ResolveInvitation(request.Secret, ctx.GetString("invitation_source"))
	if err != nil {
		invitationResult(ctx, nil, err)
		return
	}
	common.ApiSuccess(ctx, gin.H{"ticket": ticket, "mode": invite.Mode, "label": invite.Label, "approval": invite.Approval, "email_required": common.EmailVerificationEnabled || invite.Mode == "email"})
}
func SendInvitationCode(ctx *gin.Context) {
	var proof model.InvitationProof
	if !inviteBody(ctx, &proof) {
		return
	}
	email, err := service.ValidateAccountEmail(proof.Email)
	if err != nil {
		writeSecurityOperationError(ctx, err)
		return
	}
	code, err := model.InvitationEmailCode(proof.Ticket, email, ctx.GetString("invitation_source"))
	if err != nil {
		invitationResult(ctx, nil, err)
		return
	}
	subject := i18n.T(ctx, i18n.MsgEmailVerificationSubject, map[string]any{"SystemName": common.SystemName})
	content := fmt.Sprintf("<p>%s</p><p>%s</p>", i18n.T(ctx, i18n.MsgEmailVerificationCode, map[string]any{"Code": code}),
		i18n.T(ctx, i18n.MsgEmailVerificationValidity, map[string]any{"Minutes": common.VerificationValidMinutes}))
	invitationResult(ctx, nil, common.SendEmail(subject, email, content))
}
func VerifyInvitation(ctx *gin.Context) {
	var proof model.InvitationProof
	if !inviteBody(ctx, &proof) {
		return
	}
	ticket, err := proof.Verify(ctx.GetString("invitation_source"))
	invitationResult(ctx, gin.H{"ticket": ticket}, err)
}
func ClaimInvitation(ctx *gin.Context) {
	var claim model.InvitationClaim
	if !inviteBody(ctx, &claim) {
		return
	}
	app, receipt, err := claim.Claim(ctx.GetString("invitation_source"))
	if err != nil {
		invitationResult(ctx, nil, err)
		return
	}
	common.ApiSuccess(ctx, gin.H{"status": app.Status, "receipt": receipt})
}
func InvitationStatus(ctx *gin.Context) {
	var request struct {
		Receipt string `json:"receipt"`
	}
	if !inviteBody(ctx, &request) {
		return
	}
	app, err := model.InvitationStatus(request.Receipt)
	invitationResult(ctx, gin.H{"status": app.Status, "reason": app.Reason}, err)
}

func inviteAudit(ctx *gin.Context, action string, id int, err error) {
	model.RecordAuditLog(ctx, model.AuditLog{UserId: ctx.GetInt("id"), ActorRole: ctx.GetInt("role"), Username: ctx.GetString("username"), Category: model.AuditCategoryOperation,
		Action: "invitation." + action, Content: strconv.Itoa(id), Success: err == nil})
}
func ListAccountTemplates(ctx *gin.Context) {
	if id, err := strconv.Atoi(ctx.Query("user_id")); err == nil && id > 0 {
		policy, err := model.TemplateFromUser(id)
		invitationResult(ctx, policy, err)
		return
	}
	var templates []model.AccountTemplate
	var versions []model.AccountTemplateVersion
	if err := model.DB.Order("id DESC").Limit(1000).Find(&templates).Error; err != nil {
		invitationResult(ctx, nil, err)
		return
	}
	err := model.DB.Order("id DESC").Limit(2000).Find(&versions).Error
	invitationResult(ctx, gin.H{"templates": templates, "versions": versions, "enabled": invitationEnabled()}, err)
}
func SaveAccountTemplate(ctx *gin.Context) {
	var request struct {
		ID      int                  `json:"id"`
		Policy  model.TemplatePolicy `json:"policy"`
		Enabled bool                 `json:"enabled"`
	}
	if !inviteBody(ctx, &request) {
		return
	}
	version, err := model.SaveTemplate(ctx.GetInt("id"), request.ID, request.Policy, request.Enabled)
	inviteAudit(ctx, "template", version.TemplateID, err)
	invitationResult(ctx, version, err)
}
func ImportRegistrations(ctx *gin.Context) {
	var input model.RegistrationImport
	if !inviteBody(ctx, &input) {
		return
	}
	preview, err := input.Import(ctx.GetInt("id"))
	if !input.Preview && preview != nil {
		inviteAudit(ctx, "import", preview.BatchID, err)
	}
	invitationResult(ctx, preview, err)
}
func ListRegistrations(ctx *gin.Context) {
	var rows []model.PreRegistration
	query := model.DB.Model(&model.PreRegistration{})
	if id, err := strconv.Atoi(ctx.Query("batch_id")); err == nil {
		query = query.Where("batch_id = ?", id)
	}
	if id, err := strconv.Atoi(ctx.Query("template_id")); err == nil {
		query = query.Where("version_id IN (?)", model.DB.Model(&model.AccountTemplateVersion{}).Select("id").Where("template_id = ?", id))
	}
	if status, err := strconv.Atoi(ctx.Query("status")); err == nil {
		query = query.Where("user_id IN (?)", model.DB.Model(&model.User{}).Select("id").Where("status = ?", status))
	}
	err := query.Order("id DESC").Limit(1000).Find(&rows).Error
	invitationResult(ctx, rows, err)
}
func ListInvitations(ctx *gin.Context) {
	var invitations []model.Invitation
	err := model.DB.Order("id DESC").Limit(1000).Find(&invitations).Error
	invitationResult(ctx, invitations, err)
}
func IssueInvitation(ctx *gin.Context) {
	var input model.InvitationIssue
	if !inviteBody(ctx, &input) {
		return
	}
	issue, err := input.Issue(ctx.GetInt("id"))
	if issue != nil {
		inviteAudit(ctx, "issue", issue.ID, err)
	}
	invitationResult(ctx, issue, err)
}
func UpdateInvitation(ctx *gin.Context) {
	var input struct {
		ID        int   `json:"id"`
		ExpiresAt int64 `json:"expires_at"`
		Revoke    bool  `json:"revoke"`
	}
	if !inviteBody(ctx, &input) {
		return
	}
	err := model.UpdateInvitation(input.ID, input.ExpiresAt, input.Revoke)
	inviteAudit(ctx, "update", input.ID, err)
	invitationResult(ctx, nil, err)
}
func ListInvitationApplications(ctx *gin.Context) {
	var rows []model.InvitationApplication
	err := model.DB.Order("id DESC").Limit(1000).Find(&rows).Error
	invitationResult(ctx, rows, err)
}
func ReviewInvitations(ctx *gin.Context) {
	var request struct {
		IDs     []int  `json:"ids"`
		Approve *bool  `json:"approve" binding:"required"`
		Reason  string `json:"reason"`
	}
	if !inviteBody(ctx, &request) {
		return
	}
	if len(request.IDs) == 0 || len(request.IDs) > 1000 {
		common.ApiErrorT(ctx, "Invalid parameters")
		return
	}
	var failed []int
	for _, id := range request.IDs {
		err := model.ReviewInvitation(id, ctx.GetInt("id"), *request.Approve, request.Reason)
		inviteAudit(ctx, "review", id, err)
		if err != nil {
			failed = append(failed, id)
		}
	}
	if len(failed) > 0 {
		ctx.JSON(http.StatusOK, gin.H{"success": false, "message": i18n.T(ctx, i18n.MsgInvitationUnavailable), "data": gin.H{"failed": failed}})
		return
	}
	common.ApiSuccess(ctx, nil)
}
