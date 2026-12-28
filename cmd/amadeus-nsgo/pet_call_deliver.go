//go:build (darwin && !ios) || windows || (linux && !android)

package main

import (
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

const (
	// petCallNoticeShowDuration is how long the stage call card stays up before
	// it fades on its own (the frontend also allows closing it).
	petCallNoticeShowDuration = 45 * time.Second
	// petCallDedupeWindow suppresses a second delivery (notification press
	// right after the in-app stage-only delivery) for the same call.
	petCallDedupeWindow = 8 * time.Second
)

var (
	petCallDeliverMu   sync.Mutex
	petCallLastDeliver time.Time
)

// petCallInAppFront reports whether the main window is on screen and the app
// is in front: the call then only shows the in-app card (no OS notification,
// 「不打断」 while the user is already looking at her).
func petCallInAppFront(cx *core.Scope) bool {
	if cx == nil || cx.Disposed() {
		return false
	}
	if cx.Env().Lifecycle() != core.LifecycleActive {
		return false
	}
	w := cx.MainWindow()
	return w != nil && w.Visible()
}

// deliverPetCall sends one proactive call out:
//   - app in front with the main window visible → only the in-app stage card
//     (pet.callNotice), no OS notification;
//   - otherwise → a system notification ID amadeus:callme, title = her name,
//     body in her voice; pressing it opens the stage with the call card
//     (see resolveNotificationPress / OnNotificationPress in app.go).
func deliverPetCall(cx *core.Scope, hub *StageStateHub, emitEvent func(string, any), n petCallNotice) error {
	if cx == nil || cx.Disposed() {
		return nil
	}
	title := strings.TrimSpace(n.Title)
	if title == "" {
		title = "牧濑红莉栖"
	}
	body := strings.TrimSpace(n.Body)
	if body == "" {
		return nil
	}
	petCallDeliverMu.Lock()
	recent := time.Since(petCallLastDeliver) < petCallDedupeWindow
	petCallDeliverMu.Unlock()
	if recent {
		return nil
	}

	if petCallInAppFront(cx) {
		petCallDeliverMu.Lock()
		petCallLastDeliver = time.Now()
		petCallDeliverMu.Unlock()
		text := hub.SetReminderBubble(title, body)
		if emitEvent != nil {
			emitEvent(petCallEvent, map[string]any{
				"title": title,
				"body":  body,
				"text":  text,
			})
		}
		return nil
	}

	if hub != nil {
		hub.SetReminderBubble(title, body)
	}
	// ShowNotification is called on the scheduler goroutine (outside any
	// owner); NSGo holds it to the app scope's access, so it is safe from any
	// goroutine. The callback reports whether the OS actually took it.
	shownCh := make(chan bool, 1)
	err := cx.ShowNotification(core.Notification{
		ID:    petCallNotificationID,
		Title: title,
		Body:  body,
	}, func(shown bool) {
		select {
		case shownCh <- shown:
		default:
		}
	})
	if err != nil {
		log.Printf("amadeus-nsgo: pet call notification failed: %v", err)
		return err
	}
	// The scheduler goroutine does not wait for the OS answer: on some targets
	// the callback needs the engine to pump, and the caller is a timer.
	go func() {
		select {
		case shown := <-shownCh:
			if shown {
				petCallDeliverMu.Lock()
				petCallLastDeliver = time.Now()
				petCallDeliverMu.Unlock()
			} else {
				log.Printf("amadeus-nsgo: pet call notification was not shown (system refused or notifications unavailable)")
			}
		case <-time.After(uiCallTimeout):
		}
	}()
	return nil
}
