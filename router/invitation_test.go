package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const invitationClient = "2001:db8:1::10"

func invitationNode(t *testing.T, path string) *gin.Engine {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	priorDB, options, redis := model.DB, common.OptionMap, common.RedisEnabled
	login, register, email := common.PasswordLoginEnabled, common.RegisterEnabled, common.EmailVerificationEnabled
	model.DB, common.RedisEnabled = db, false
	common.OptionMap = map[string]string{"InvitationRegisterEnabled": "true"}
	common.PasswordLoginEnabled, common.RegisterEnabled, common.EmailVerificationEnabled = true, false, true
	t.Cleanup(func() {
		model.DB, common.OptionMap, common.RedisEnabled = priorDB, options, redis
		common.PasswordLoginEnabled, common.RegisterEnabled, common.EmailVerificationEnabled = login, register, email
		require.NoError(t, sqlDB.Close())
	})
	engine := gin.New()
	require.NoError(t, engine.SetTrustedProxies([]string{"192.0.2.1"}))
	registerInvitations(engine.Group("/api"))
	return engine
}

func invitationPost(t *testing.T, node *gin.Engine, path string, payload any) gjson.Result {
	t.Helper()
	data, err := json.Marshal(payload)
	require.NoError(t, err)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/invite/"+path, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Forwarded-For", invitationClient)
	request.RemoteAddr = "192.0.2.1:3000"
	response := httptest.NewRecorder()
	node.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	return gjson.ParseBytes(response.Body.Bytes())
}

type invitationExchange struct {
	Database   string
	SigningKey string
	Proof      model.InvitationProof
}

// Send the synthetic verification code through stdin, never in command-line arguments.
func TestInvitationAcrossProcesses(t *testing.T) {
	if os.Getenv("NEW_API_TEST_INVITE_NODE") == "verify" {
		verifyInvitationInChild(t)
		return
	}
	path := filepath.Join(t.TempDir(), "invitation.db")
	node := invitationNode(t, path)
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.AuthFlow{}, &model.VerificationWindow{},
		&model.AccountTemplate{}, &model.AccountTemplateVersion{}, &model.PreRegistrationBatch{}, &model.PreRegistration{},
		&model.Invitation{}, &model.InvitationTarget{}, &model.InvitationApplication{}, &model.InvitationIPUsage{},
		&model.AccountEntitlementGrant{}, &model.EntitlementPublication{}))
	version, err := model.SaveTemplate(1, 0, model.TemplatePolicy{Name: "class", Group: "default", Quota: 76}, true)
	require.NoError(t, err)
	const email = "member@example.com"
	batch, err := (model.RegistrationImport{VersionID: version.ID, ImportID: "email", Rows: []model.RegistrationRow{{Email: email}, {Email: "second@example.com"}}}).Import(1)
	require.NoError(t, err)
	id := batch.Accounts[0].UserID
	issued, err := (model.InvitationIssue{Users: []int{id, batch.Accounts[1].UserID}, Mode: "email", CIDRs: "2001:db8:1::/64", PerIP: 1, Approval: true}).Issue(1)
	require.NoError(t, err)
	body := map[string]string{"secret": issued.Secret}
	result := invitationPost(t, node, "resolve", body)
	require.True(t, result.Get("success").Bool())
	ticket := result.Get("data.ticket").String()
	code, err := model.InvitationEmailCode(ticket, email, invitationClient)
	require.NoError(t, err)
	proof := model.InvitationProof{Ticket: ticket, Email: email, Code: code}
	runInvitationVerifier(t, invitationExchange{Database: path, SigningKey: common.SessionSecret, Proof: proof})
	require.False(t, invitationPost(t, node, "verify", proof).Get("success").Bool())
	require.False(t, invitationPost(t, node, "resolve", body).Get("success").Bool())
	var app model.InvitationApplication
	require.NoError(t, model.DB.Where("user_id = ?", id).First(&app).Error)
	require.Equal(t, invitationClient, app.IP)
	require.NoError(t, model.ReviewInvitation(app.ID, 1, true, ""))
	user, err := model.GetUserById(id, false)
	require.NoError(t, err)
	require.Equal(t, 76, user.Quota)
	require.Equal(t, common.UserStatusEnabled, user.Status)
}

func runInvitationVerifier(t *testing.T, exchange invitationExchange) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	data, err := json.Marshal(exchange)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestInvitationAcrossProcesses$")
	command.Env = append(os.Environ(), "NEW_API_TEST_INVITE_NODE=verify")
	command.Stdin = bytes.NewReader(data)
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
}

func verifyInvitationInChild(t *testing.T) {
	t.Helper()
	var exchange invitationExchange
	require.NoError(t, json.NewDecoder(os.Stdin).Decode(&exchange))
	common.SessionSecret = exchange.SigningKey
	node := invitationNode(t, exchange.Database)
	result := invitationPost(t, node, "verify", exchange.Proof)
	require.True(t, result.Get("success").Bool())
	claim := model.InvitationClaim{Ticket: result.Get("data.ticket").String(), Username: "member", Password: common.GetUUID(), Agreed: true}
	result = invitationPost(t, node, "claim", claim)
	require.Equal(t, "pending", result.Get("data.status").String())
	require.NotEmpty(t, result.Get("data.receipt").String())
	require.False(t, invitationPost(t, node, "claim", claim).Get("success").Bool())
}
