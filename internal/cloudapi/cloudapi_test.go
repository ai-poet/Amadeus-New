package cloudapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestEnvelopeHTTP200BusinessErrorAnd401(t *testing.T) {
	var unauthCount atomic.Int32
	var lastErr string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/xiaozhi/user/info":
			if r.Header.Get("Authorization") != "Bearer tok-ok" {
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 401, "msg": "token expired", "data": nil})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"id": 42, "username": "okabe"}})
		case "/xiaozhi/redeem-code/redeem":
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "msg": "兑换码已失效", "data": nil})
		case "/xiaozhi/subscription/info":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"msg":  "ok",
				"data": map[string]any{
					"status":           "active",
					"plan":             "personal",
					"currentPeriodEnd": "2099-01-01 00:00:00",
				},
			})
		case "/xiaozhi/api/vision":
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("桌上有一杯咖啡"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/xiaozhi", srv.Client())
	tok := "bad"
	c.SetTokenProvider(func() string { return tok })
	c.SetHandlers(func() { unauthCount.Add(1) }, func(m string) { lastErr = m })

	// 401 inside HTTP 200 envelope triggers onUnauthorized
	if _, err := c.UserInfo(context.Background()); err == nil {
		t.Fatal("expected error for 401 envelope")
	}
	if unauthCount.Load() != 1 {
		t.Fatalf("expected 1 unauthorized callback, got %d", unauthCount.Load())
	}

	// Valid token succeeds & coerces numeric id -> FlexString
	tok = "Bearer tok-ok"
	u, err := c.UserInfo(context.Background())
	if err != nil || u.ID.String() != "42" || u.Username != "okabe" {
		t.Fatalf("UserInfo = (%+v, %v)", u, err)
	}

	// Redeem business error (HTTP 200, code 500)
	if _, err := c.RedeemCode(context.Background(), "EXPIRED"); err == nil {
		t.Fatal("expected error for code 500 redeem")
	}
	_ = lastErr

	// Subscription normalization: active + planName derived from plan + status + expiry
	sub, err := c.SubscriptionInfo(context.Background())
	if err != nil || sub == nil || !sub.Active || sub.PlanName != "personal" {
		t.Fatalf("SubscriptionInfo = (%+v, %v)", sub, err)
	}

	// Expired subscription normalizes to active=false
	exp, err := NormalizeSubscription([]byte(`{"status":"active","plan":"pro","currentPeriodEnd":"2020-01-01 00:00:00"}`), time.Now())
	if err != nil || exp.Active || exp.PlanName != "pro" {
		t.Fatalf("expired NormalizeSubscription = (%+v, %v)", exp, err)
	}

	// Vision text/plain response
	ans, err := c.VisionAnalyze(context.Background(), srv.URL+"/xiaozhi/api/vision", "tok-ok", "aa:bb:cc:dd:ee:ff", "这是什么", []byte("fakejpeg"))
	if err != nil || ans != "桌上有一杯咖啡" {
		t.Fatalf("VisionAnalyze = (%q, %v)", ans, err)
	}
}

func TestResolveAvatarURLAndAlarmPayload(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{`"https://cdn/a.jpg"`, "https://cdn/a.jpg"},
		{`{"url":"https://cdn/b.jpg"}`, "https://cdn/b.jpg"},
		{`{"appUrl":"https://cdn/c.jpg","url":"https://cdn/b.jpg"}`, "https://cdn/c.jpg"},
		{`{"app_url":"https://cdn/d.jpg"}`, "https://cdn/d.jpg"},
	}
	for _, tc := range cases {
		if got := ResolveAvatarURL(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatalf("ResolveAvatarURL(%s) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	p := BuildAlarmPayload("aa:bb", "", 99, -5, "   ", "1,3,5", true)
	if p.Hour != 23 || p.Minute != 0 || p.Message != AlarmImprovMessage {
		t.Fatalf("BuildAlarmPayload = %+v", p)
	}
}

func TestDefaultProductionEndpoints(t *testing.T) {
	if DefaultManagerBaseURL != "https://cyberspirit.io/xiaozhi" {
		t.Fatalf("DefaultManagerBaseURL = %q, want production URL", DefaultManagerBaseURL)
	}
	if DefaultRealtimeWSURL != "wss://realtime.cyberspirit.io/xiaozhi/v1" {
		t.Fatalf("DefaultRealtimeWSURL = %q, want production WS URL", DefaultRealtimeWSURL)
	}
	c := NewClient("", nil)
	if c.BaseURL() != "https://cyberspirit.io/xiaozhi" {
		t.Fatalf("NewClient default BaseURL = %q, want production URL", c.BaseURL())
	}
}
