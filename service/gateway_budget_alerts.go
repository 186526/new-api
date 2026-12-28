package service

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/service/gatewaybudget"
	"github.com/186526/new-api/setting/gatewaypolicy"
)

type WindowStatus struct {
	Rule      gatewaypolicy.RollingLimit `json:"rule"`
	Spent     int64                      `json:"spent"`
	Pending   int64                      `json:"pending"`
	Remaining int64                      `json:"remaining"`
}

type BudgetReport struct {
	Windows       []WindowStatus       `json:"windows"`
	ReviewCount   int64                `json:"review_count"`
	ReviewQuota   int64                `json:"review_quota"`
	Notifications []model.BudgetNotice `json:"notifications"`
}

func ReadBudgetReport(ctx context.Context) (BudgetReport, error) {
	report := BudgetReport{Windows: []WindowStatus{}}
	policy := gatewaypolicy.Get()
	if policy.Enabled {
		for _, rule := range policy.Rolling {
			spent, pending, err := budgetWindow(rule).Usage(ctx, common.RDB)
			if err != nil {
				return report, err
			}
			report.Windows = append(report.Windows, WindowStatus{Rule: rule, Spent: spent, Pending: pending, Remaining: max(0, int64(rule.Quota)-spent-pending)})
		}
	}
	var totals struct{ Count, Quota int64 }
	if err := model.DB.WithContext(ctx).Model(&gatewaybudget.BudgetOperation{}).Where("status = ?", "review").
		Select("COUNT(*) AS count, COALESCE(SUM(reserved),0) AS quota").Scan(&totals).Error; err != nil {
		return report, err
	}
	report.ReviewCount, report.ReviewQuota = totals.Count, totals.Quota
	err := model.DB.WithContext(ctx).Order("created_at DESC").Limit(50).Find(&report.Notifications).Error
	return report, err
}

func sendBudgetNotice(parent context.Context, notice model.BudgetNotice) error {
	payload, err := common.Marshal(map[string]any{"event_id": notice.EventID, "scope": notice.ScopeKey, "threshold": notice.Threshold, "created_at": notice.CreatedAt})
	if err != nil {
		return err
	}
	return postGatewayNotice(parent, "GATEWAY_BUDGET", notice.EventID, payload)
}

func postGatewayNotice(parent context.Context, prefix, eventID string, payload []byte) error {
	target := os.Getenv(prefix + "_WEBHOOK_URL")
	if err := ValidateSSRFProtectedFetchURL(target); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", eventID)
	if secret := os.Getenv(prefix + "_WEBHOOK_SECRET"); secret != "" {
		request.Header.Set("X-Webhook-Signature", generateSignature(secret, payload))
	}
	client := *GetSSRFProtectedHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return errors.New("gateway notification rejected")
	}
	return nil
}

func CheckBudgetNotices(ctx context.Context) error {
	report, err := ReadBudgetReport(ctx)
	if err != nil {
		return err
	}
	appmetrics.ObserveRollingReview(report.ReviewCount, report.ReviewQuota)
	if os.Getenv("GATEWAY_BUDGET_WEBHOOK_URL") == "" {
		return nil
	}
	for _, row := range report.Windows {
		window := budgetWindow(row.Rule)
		key := window.Subject + ":" + strconv.Itoa(window.Seconds) + ":" + strconv.Itoa(window.Quota)
		if err := model.RecordBudgetLevel(ctx, key, row.Spent*100/int64(window.Quota)); err != nil {
			return err
		}
	}
	return model.DeliverBudgetNotices(ctx, sendBudgetNotice)
}
