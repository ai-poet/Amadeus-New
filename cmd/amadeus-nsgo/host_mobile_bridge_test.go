package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ai-poet/amadeus-system-new/core/host"
	"github.com/ai-poet/amadeus-system-new/internal/platform"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type embeddedMethod func(*core.HostCall, host.EnvelopeV2)

func embeddedBridge(t *testing.T, methods []string, handle embeddedMethod) (*ScopeHost, *nsgotest.App, *core.Host) {
	t.Helper()
	h := core.NewHost()
	var handlers []platform.HostHandler
	for _, method := range methods {
		handlers = append(handlers, platform.HostHandler{Name: method, Version: 1})
	}
	h.Handle("amadeus.ping", func(c *core.HostCall) {
		c.Resolve(map[string]any{"bridgeV2": true, "hostProtocol": []int{1, 2}, "hostInstance": "process", "handlers": handlers})
	})
	var epoch string
	h.Handle("bridge.control/v2", func(c *core.HostCall) {
		f, err := host.ParseEnvelopeV2([]byte(c.Data.(string)))
		if err != nil {
			t.Fatal(err)
		}
		epoch = f.Epoch
		f.Kind, f.ID, f.ReplyTo, f.Payload = "response", "reply", f.ID, nil
		f.Result = json.RawMessage(`{"ok":true,"version":2}`)
		c.Resolve(f)
	})
	h.Handle("amadeus.bridge/v2", func(c *core.HostCall) {
		var f host.EnvelopeV2
		if json.Unmarshal([]byte(c.Data.(string)), &f) != nil || f.V != 2 || f.Kind != "request" || f.Capability != "host" ||
			f.Epoch != epoch || f.ID == "" || f.TraceID == "" || f.Seq <= 0 || f.TTL < 1 || f.TTL > 300000 ||
			f.TS <= 0 || len(f.Payload) == 0 || f.Payload[0] != '{' {
			t.Fatal("invalid host request")
		}
		handle(c, f)
	})
	sh := newScopeHost(nil)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		sh.SetNativeBridge(platform.NewNativeBridge(cx))
		return core.View{}
	}, nsgotest.Environment(core.Environment{OS: core.OSAndroid}), nsgotest.Host(h))
	app.Settle()
	nb := sh.getNativeBridge()
	if !nb.HostBridgeV2() || !nb.HostProtocolV2() || nb.HostInstance() != "process" || len(nb.HostHandlers()) != len(methods) {
		t.Fatal("missing negotiated host directory")
	}
	clear(nb.HostHandlers())
	if len(nb.HostHandlers()) != len(methods) {
		t.Fatal("mutable host directory")
	}
	return sh, app, h
}

func hostAnswer(f host.EnvelopeV2) map[string]any {
	return map[string]any{"v": 2, "id": "reply", "replyTo": f.ID, "kind": "response", "capability": "host",
		"op": f.Op, "epoch": f.Epoch, "seq": f.Seq, "traceId": f.TraceID, "ts": time.Now().UnixMilli(), "ttl": f.TTL}
}

func settleHost(t *testing.T, app *nsgotest.App, results <-chan error) error {
	t.Helper()
	end := time.Now().Add(3 * time.Second)
	for time.Now().Before(end) {
		app.Settle()
		select {
		case err := <-results:
			return err
		default:
			time.Sleep(time.Millisecond)
		}
	}
	t.Fatal("host did not finish")
	return nil
}

func TestAndroidBusinessTransport(t *testing.T) {
	const method = "widget.pin"
	for _, test := range []struct {
		mode    string
		v1, v2  int
		wantErr string
	}{
		{"ok", 0, 1, ""}, {"unadvertised", 1, 0, ""}, {"unsupported", 1, 1, ""},
		{"rejected", 0, 1, "HANDLER_FAILED"}, {"ambiguous", 0, 1, "UNSUPPORTED"},
		{"executed", 0, 1, "UNSUPPORTED"}, {"mismatch", 0, 1, "invalid host response"},
		{"both", 0, 1, "invalid host response"}, {"timeout", 0, 1, "deadline exceeded"},
	} {
		t.Run(test.mode, func(t *testing.T) {
			v1, v2, effects := 0, 0, 0
			methods := []string{method}
			if test.mode == "unadvertised" {
				methods = []string{"pip.status"}
			}
			sh, app, h := embeddedBridge(t, methods, func(c *core.HostCall, f host.EnvelopeV2) {
				v2++
				if f.Op != method || string(f.Payload) != `{"kind":"companion"}` || f.TTL > 5000 {
					t.Fatal("wrong business request")
				}
				r := hostAnswer(f)
				switch test.mode {
				case "ok":
					effects++
					r["result"] = map[string]any{"requested": true}
				case "unsupported", "ambiguous", "executed":
					failure := map[string]any{"code": "UNSUPPORTED", "message": "unavailable"}
					if test.mode != "ambiguous" {
						failure["dispatched"] = test.mode == "executed"
					}
					r["error"] = failure
				case "rejected":
					r["error"] = map[string]any{"code": "HANDLER_FAILED", "message": "private", "dispatched": true}
				case "mismatch", "both":
					r["error"] = map[string]any{"code": "UNSUPPORTED", "dispatched": false}
					if test.mode == "mismatch" {
						r["replyTo"] = "other"
					} else {
						r["result"] = true
					}
				case "timeout":
					effects++
					return
				default:
					t.Fatal("unexpected v2 call")
				}
				c.Resolve(r)
			})
			h.Handle(method, func(c *core.HostCall) {
				v1++
				effects++
				c.Resolve(map[string]any{"requested": true})
			})
			if test.mode == "timeout" {
				sh.timeout = 100 * time.Millisecond
			}
			var out host.WidgetPinResult
			results := make(chan error, 1)
			go func() { results <- sh.callAndroidHost(method, map[string]any{"kind": "companion"}, &out) }()
			err := settleHost(t, app, results)
			if test.wantErr == "" {
				if err != nil || !out.Requested || effects != 1 {
					t.Fatal(out, err, effects)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.wantErr) || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
			if v1 != test.v1 || v2 != test.v2 {
				t.Fatalf("v1 = %d v2 = %d", v1, v2)
			}
		})
	}
}

func TestAndroidHostConcurrentReplies(t *testing.T) {
	const n = 12
	var last int64
	seen := map[string]bool{}
	var pending []func()
	sh, app, _ := embeddedBridge(t, []string{"widget.canPin"}, func(c *core.HostCall, f host.EnvelopeV2) {
		if f.Seq <= last || seen[f.ID] {
			t.Fatal("sequence or ID reused")
		}
		last, seen[f.ID] = f.Seq, true
		pending = append(pending, func() {
			r := hostAnswer(f)
			r["result"] = f.Payload
			c.Resolve(r)
		})
		if len(pending) == n {
			for i := n - 1; i >= 0; i-- {
				pending[i]()
			}
		}
	})
	results := make(chan error, n)
	for i := range n {
		go func() {
			var out struct{ Kind int }
			err := sh.callAndroidHost("widget.canPin", map[string]int{"kind": i}, &out)
			if err == nil && out.Kind != i {
				err = errors.New("crossed replies")
			}
			results <- err
		}()
	}
	for range n {
		if err := settleHost(t, app, results); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAndroidPermissionBudgetAndCancellation(t *testing.T) {
	for _, method := range []string{"permissions.request/v1", "permissions.openSettings/v1"} {
		ctx, cancel := context.WithCancel(t.Context())
		called := false
		sh, app, h := embeddedBridge(t, []string{method}, func(c *core.HostCall, f host.EnvelopeV2) {
			if f.TTL <= 120000 || f.TTL > 125000 || string(f.Payload) != "{}" {
				t.Fatal("wrong permission budget or payload", f.TTL)
			}
			called = true
			cancel()
		})
		h.Handle(method, func(c *core.HostCall) { t.Fatal("replayed cancelled permission") })
		results := make(chan error, 1)
		go func() { results <- sh.callAndroidContext(ctx, method, nil, nil) }()
		if err := settleHost(t, app, results); !errors.Is(err, context.Canceled) || !called || sh.dialogs.Load() != 0 {
			t.Fatal(err, called)
		}
		cancel()
	}
}
