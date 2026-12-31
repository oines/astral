package modelbridge

import (
	"reflect"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestProviderQuotaMiniMaxStatus(t *testing.T) {
	for _, body := range []string{`{"base_resp":{"status_code":1016}}`, `{"base_resp":{"status_code":1003}}`} {
		if q := miniMaxQuota([]byte(body)); q.Status != "forbidden" {
			t.Errorf("credential error should stop polling, got %+v", q)
		}
	}
	q := miniMaxQuota([]byte(`{"base_resp":{"status_code":0},"model_remains":[{
		"model_name":"general","current_interval_used_percent":"8%","current_interval_status":1,
		"end_time":1796731215319,"current_weekly_used_percent":"19%","current_weekly_status":1,
		"weekly_end_time":1797274352477
	}]}`))
	if len(q.Windows) != 2 || q.Windows[0].RemainingPercent != 92 || q.Windows[1].RemainingPercent != 81 ||
		q.Windows[0].ResetsAt == nil || q.Windows[0].ResetsAt.UnixMilli() != 1796731215319 ||
		q.Windows[1].ResetsAt == nil || q.Windows[1].ResetsAt.UnixMilli() != 1797274352477 {
		t.Fatalf("unexpected MiniMax window percentages or reset times %+v", q)
	}
}

func TestProviderQuotaGLMWindowDurations(t *testing.T) {
	q := glmQuota([]byte(`{"success":true,"data":{"limits":[
		{"type":"TOKENS_LIMIT","unit":6,"number":2,"percentage":90},
		{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":25},
		{"type":"CREDIT_LIMIT","unit":3,"number":5,"usage":1000,"remaining":1000}
	]}}`))
	if len(q.Windows) != 2 || q.Windows[0].RemainingPercent != 100 || q.Windows[0].ResetsAt != nil ||
		q.Windows[1].Label != "1w" || q.Windows[1].RemainingPercent != 75 {
		t.Fatalf("unexpected GLM weekly window or inferred reset %s", raw(q))
	}
}

func TestProviderQuotaKimiWindows(t *testing.T) {
	// A legacy counter alone does not establish that this subscription
	// has a weekly limit. The monthly code item is part of the total.
	q := kimiQuota([]byte(`{
		"usage":{"limit":100,"remaining":5},
		"usages":{
			"limit_5h":{"used_ratio":"0.25","reset_time":"2027-01-01T00:00:00Z"},
			"limit_7d":null,
			"limit_month_total":{"used_ratio":0.3},
			"limit_month_code":{"used_ratio":"0.15"}
		}
	}`))
	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	want := []domain.QuotaWindow{
		{Label: "5h", RemainingPercent: 75, ResetKind: "reset", ResetsAt: &at},
		{Label: "1mo", RemainingPercent: 70, ResetKind: "reset"},
	}
	if !reflect.DeepEqual(q.Windows, want) {
		t.Errorf("unexpected Kimi windows %s", raw(q))
	}
	q = kimiQuota([]byte(`{"usage":{"limit":100,"remaining":5}}`))
	if len(q.Windows) != 0 {
		t.Errorf("inferred a weekly limit without a period %s", raw(q))
	}
	q = kimiQuota([]byte(`{
		"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":100,"remaining":75}}],
		"usages":{"limit_5h":{"used_ratio":0,"reset_time":"2027-01-01T00:00:00Z"},"limit_month_total":{"used_ratio":"unknown"}}
	}`))
	if !reflect.DeepEqual(q.Windows, want[:1]) {
		t.Errorf("lost counter or reset time for a valid window %s", raw(q))
	}
}

func TestProviderQuotaKimiBooster(t *testing.T) {
	for _, tt := range []struct {
		body string
		want []domain.QuotaBalance
	}{
		{`{"balance":{"type":"BOOSTER","amount":"20000000000","amountLeft":"10000000000"},"monthlyChargeLimit":{"currency":"CNY","priceInCents":"20000"}}`,
			[]domain.QuotaBalance{{Label: "booster", Currency: "CNY", Amount: 100}}},
		{`{"balance":{"type":"BOOSTER","amount":1000000,"amountLeft":0},"monthlyUsed":{"currency":"USD"}}`,
			[]domain.QuotaBalance{{Label: "booster", Currency: "USD", Amount: 0}}},
		{`{"balance":{"type":"PLAN","amount":1000000,"amountLeft":1000},"monthlyUsed":{"currency":"USD"}}`, nil},
		{`{"balance":{"type":"BOOSTER","amount":1000000},"monthlyUsed":{"currency":"CNY"}}`, nil},
		{`{"balance":{"type":"BOOSTER","amount":1000000,"amountLeft":1000}}`, nil},
	} {
		q := kimiQuota([]byte(`{"usages":{"limit_5h":{"used_ratio":"0"}},"boosterWallet":` + tt.body + `}`))
		if !reflect.DeepEqual(q.Balances, tt.want) || len(q.Windows) != 1 || q.Windows[0].RemainingPercent != 100 {
			t.Errorf("unexpected account balance %s for %s", raw(q), tt.body)
		}
	}
}
