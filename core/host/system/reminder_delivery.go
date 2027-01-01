package system

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// errRemindersDisabled is the recorded delivery error when the reminders
// master switch is off at delivery time.
var errRemindersDisabled = errors.New("reminders are disabled")

// errRemindersMasterOff is returned by RetryDelivery when the reminders master
// switch is turned off.
var errRemindersMasterOff = errors.New("提醒总开关已关闭")

// ErrDeliverySkipped is a final no-op. Retrying it would bypass a busy or quiet period.
var ErrDeliverySkipped = errors.New("reminder skipped")

// deliveryJob identifies one notification to deliver. The notification content
// is re-read from the reminder at delivery time (under s.mu) so a reminder
// deleted, disabled or edited while queued is honoured or skipped.
type deliveryJob struct {
	scheduledAt string
	id          string
	pending     *missedReminder // nil for a scheduled (timer) or manual retry delivery
	// gen is the occurrence generation (pending.gen for catch-up, s.nextGen for
	// scheduled deliveries) — a result for a superseded occurrence is ignored.
	gen uint64
	// retry marks a one-off manual catch-up delivery for a repeated reminder
	// (daily/weekly): skips occGen/pendingMissed checks and never mutates the
	// reminder's schedule or timers.
	retry bool
}

// notificationFor builds the platform notification payload for reminder r.
// The delivery outcome is Host.Notify's return value (synchronous contract).
func (s *ReminderService) notificationFor(r Reminder) Notification {
	title, body := FormatReminderNotification(r, s.isNotifyVoice(), s.resolveAgentName())
	return Notification{
		ID:     "amadeus:reminder:" + r.ID,
		Title:  title,
		Body:   body,
		Silent: !s.isSound(),
		// SoundName stays empty: the platform host picks its own default sound
		// (Linux: message-new-instant freedesktop hint; others: system default).
	}
}

// deliverJob delivers one queued notification (caller must NOT hold s.mu).
//
// The notification content is read fresh from the reminder under s.mu right
// before Notify, so a reminder that was deleted, disabled or edited while the
// job was queued is honoured at delivery time. A failed Notify return is the
// outcome (the Host interface is synchronous; the desktop ScopeHost adapter
// waits for NSGo's done callback and returns an error when the notification was
// not shown).
func (s *ReminderService) deliverJob(job deliveryJob) error {
	s.mu.Lock()
	if s.closed {
		if job.retry {
			delete(s.retryInFlight, job.id)
		}
		// Closed: queued work must not be delivered any more.
		s.mu.Unlock()
		return ErrClosed
	}
	r, ok := s.items[job.id]
	if !ok {
		if job.retry {
			delete(s.retryInFlight, job.id)
		}
		// Deleted while queued: drop its pending entry too.
		if job.pending != nil {
			if pm, has := s.pendingMissed[job.id]; has && pm == job.pending {
				delete(s.pendingMissed, job.id)
				s.armRetryLocked()
			}
		}
		s.mu.Unlock()
		return ErrNotFound
	}
	if job.retry {
		// 周期提醒的手动重试补发：跳过 occGen 与 pendingMissed 校验，直接发送一次通知，
		// 不修改现有计划与定时器。
	} else if job.pending != nil {
		// A catch-up delivery needs the reminder still enabled and the pending
		// entry unchanged (same occurrence); one deleted/disabled/edited while
		// queued is dropped here, not sent.
		pm, has := s.pendingMissed[job.id]
		if !has || pm != job.pending || pm.gen != job.gen || !r.Enabled {
			if has && pm == job.pending {
				delete(s.pendingMissed, job.id)
				s.armRetryLocked()
			}
			s.mu.Unlock()
			return nil
		}
		// Deadline re-check at delivery time: a queued catch-up whose window
		// expired while earlier deliveries were blocking is skipped (not sent).
		if !s.now().Before(pm.dueAt) {
			delete(s.pendingMissed, job.id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + r.DeliveryError)
			}
			s.items[job.id] = r
			if perr := s.persistLocked(); perr != nil {
				s.logReason("persist_failed")
			}
			s.armRetryLocked()
			onChange := s.onChange
			onFailed := s.onDeliveryFailed
			s.mu.Unlock()
			if onChange != nil {
				onChange()
			}
			if onFailed != nil {
				onFailed(job.id)
			}
			return nil
		}
	} else {
		// A scheduled firing: the timer already consumed (once) or advanced
		// (daily/weekly) the reminder, so Enabled may be false now. Skip only if
		// the occurrence was superseded (reload/re-fire/update changed occGen)
		// or the reminder was deleted (handled above).
		if job.gen != 0 && r.occGen != job.gen {
			s.mu.Unlock()
			return nil
		}
	}
	if !s.isEnabled() {
		if job.retry {
			delete(s.retryInFlight, job.id)
			s.mu.Unlock()
			return errRemindersMasterOff
		}
		if job.pending != nil {
			// Master switch off: the catch-up delivery is held (paused) until
			// the switch is back on (ReconcileEnabled re-arms it).
			pm := s.pendingMissed[job.id]
			if pm != nil {
				pm.inFlight = false
				s.armRetryLocked()
			}
			s.mu.Unlock()
			return errRemindersDisabled
		}
		// A scheduled firing consumed the occurrence when its timer fired; with
		// the master switch off the notification is suppressed and the status
		// recorded as failed.
		s.mu.Unlock()
		s.handleDeliveryResult(job, errRemindersDisabled)
		return errRemindersDisabled
	}
	n := s.notificationFor(r)
	n.Occurrence = job.scheduledAt
	if n.Occurrence == "" {
		n.Occurrence = r.At
	}
	if job.retry {
		n.Occurrence = s.now().Format(time.RFC3339Nano)
	}
	s.mu.Unlock()

	err := func() (err error) {
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("reminder host panic: %v", rec)
			}
		}()
		if s.host == nil {
			return errors.New("reminder host unavailable")
		}
		return s.host.Notify(n)
	}()
	s.handleDeliveryResult(job, err)
	return err
}

func deliveryLabel(err error) (status, msg string) {
	if errors.Is(err, ErrDeliverySkipped) {
		return "skipped", ""
	}
	if err == nil {
		return "delivered", ""
	}
	return "failed", err.Error()
}

// truncateErr bounds a recorded delivery error to maxErrBytes bytes without
// splitting a UTF-8 sequence (cuts back to the last rune boundary).
func truncateErr(msg string) string {
	const maxErrBytes = 300
	if len(msg) <= maxErrBytes {
		return msg
	}
	cut := maxErrBytes
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

// handleDeliveryResult applies the outcome of one delivery attempt under s.mu
// in a single critical section: the in-flight flag, attempt count, next retry
// time (or consumption/skip) and the retry timer are committed together, so
// no timer can observe a half-applied state and re-send the same occurrence.
//
// The Host adapter is synchronous (ScopeHost.Notify waits for NSGo's done
// callback), so this runs on the caller's goroutine right after Notify
// returns; the Go-side result application cannot start after Close without
// seeing s.closed under the lock and discarding it (the OS-side notification
// itself is not recalled).
func (s *ReminderService) handleDeliveryResult(job deliveryJob, err error) {
	now := s.now()
	status, msg := deliveryLabel(err)
	msg = truncateErr(msg)
	changed := false
	notifyChange := false
	// failedSignal is set when this occurrence ended in a recorded failure that
	// the caller should surface (a consumed scheduled occurrence whose delivery
	// failed, or a missed catch-up occurrence that was skipped); it never
	// carries reminder content beyond the ID.
	failedSignal := false
	s.mu.Lock()
	if job.retry {
		delete(s.retryInFlight, job.id)
	}
	if s.closed {
		// Closed: a late result must not mutate or persist the state any more
		// (another instance may own the file by now).
		s.mu.Unlock()
		if err != nil {
			s.logReason("notify_failed")
		}
		return
	}
	r, ok := s.items[job.id]
	if !ok {
		s.mu.Unlock()
		if err != nil {
			s.logReason("notify_failed")
		}
		return
	}
	if job.pending == nil {
		// Scheduled (timer) delivery or manual retry delivery for a repeated
		// reminder: the reminder was already advanced (daily/weekly) or
		// consumed (once) when the timer fired (or kept untouched for retry).
		// A successful delivery records the success time; either way the status
		// is recorded. A result for a superseded scheduled occurrence is ignored.
		if !job.retry && job.gen != 0 && r.occGen != job.gen {
			s.mu.Unlock()
			return
		}
		if r.DeliveryStatus != status || r.DeliveryError != msg {
			r.DeliveryStatus = status
			r.DeliveryError = msg
			changed = true
		}
		if err == nil {
			r.LastFiredAt = now.Format(time.RFC3339)
			changed = true
		}
		if changed {
			s.items[job.id] = r
			if perr := s.persistLocked(); perr != nil {
				s.logReason("persist_failed")
			}
		}
		// Each scheduled occurrence is a separate event: always notify and
		// signal a failure even when the status text did not change (e.g. a
		// daily reminder refused twice with the same error).
		notifyChange = true
		failedSignal = err != nil && status != "skipped"
		onChange := s.onChange
		onFailed := s.onDeliveryFailed
		s.mu.Unlock()
		if err != nil {
			s.logReason("notify_failed")
		}
		if notifyChange && onChange != nil {
			onChange()
		}
		if failedSignal && onFailed != nil {
			onFailed(job.id)
		}
		return
	}
	pm, stillPending := s.pendingMissed[job.id]
	if !stillPending || pm != job.pending || pm.gen != job.gen {
		// Stale result for a settled / superseded occurrence: ignore.
		s.mu.Unlock()
		if err != nil {
			s.logReason("notify_failed")
		}
		return
	}
	pm.inFlight = false
	switch {
	case status == "skipped":
		delete(s.pendingMissed, job.id)
		r.Enabled = false
		r.NextAt = ""
		r.DeliveryStatus = status
		r.DeliveryError = ""
		changed = true
		notifyChange = true
	case err == nil:
		// Catch-up delivered: consume the one-time reminder.
		delete(s.pendingMissed, job.id)
		if r.Repeat == "once" {
			r.LastFiredAt = now.Format(time.RFC3339)
			r.Enabled = false
			r.NextAt = ""
		}
		r.DeliveryStatus = status
		r.DeliveryError = ""
		changed = true
		notifyChange = true
	default:
		// A real (attempted) delivery failed: count it now.
		pm.attempts++
		if pm.attempts >= len(retrySchedule) || !now.Before(pm.dueAt) {
			// Retry budget or the catch-up window exhausted: skip the missed
			// occurrence (no success timestamp).
			delete(s.pendingMissed, job.id)
			if r.Repeat == "once" {
				r.Enabled = false
				r.NextAt = ""
				r.DeliveryStatus = "failed"
				r.DeliveryError = truncateErr("missed delivery window expired: " + msg)
			}
			changed = true
			notifyChange = true
			failedSignal = true
		} else {
			// Intermediate retry failure: this entry gets its own next retry
			// time (bounded by the 5-minute window). Only a status change is a
			// logical change worth an invalidation event.
			delay := retrySchedule[pm.attempts-1]
			if remaining := pm.dueAt.Sub(now); delay > remaining {
				delay = remaining
			}
			pm.nextRetryAt = now.Add(delay)
			if r.DeliveryStatus != status || r.DeliveryError != msg {
				r.DeliveryStatus = status
				r.DeliveryError = msg
				changed = true
			}
			if changed {
				notifyChange = true
			}
		}
	}
	if changed {
		s.items[job.id] = r
		if perr := s.persistLocked(); perr != nil {
			s.logReason("persist_failed")
		}
	}
	s.armRetryLocked()
	onChange := s.onChange
	onFailed := s.onDeliveryFailed
	s.mu.Unlock()
	if err != nil {
		s.logReason("notify_failed")
	}
	if notifyChange && onChange != nil {
		onChange()
	}
	if failedSignal && onFailed != nil {
		onFailed(job.id)
	}
}

// retrySchedule lists the delays between delivery retries of a missed reminder
// (after the first failed attempt waits retrySchedule[0], after the second
// retrySchedule[1], ...).
var retrySchedule = []time.Duration{30 * time.Second, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute}

// armRetryLocked (re)arms the single retry timer for the earliest next retry
// of all pending missed reminders (caller holds s.mu). A no-op before Start,
// after Close, when the master switch is off (ReconcileEnabled re-arms the
// timer when the switch is turned back on), or when nothing is pending.
func (s *ReminderService) armRetryLocked() {
	if s.closed || !s.started {
		return
	}
	if !s.isEnabled() {
		s.stopRetryLocked()
		return
	}
	var earliest time.Time
	for _, pm := range s.pendingMissed {
		if pm.inFlight {
			continue
		}
		next := pm.nextRetryAt
		if next.IsZero() {
			next = s.now()
		}
		if earliest.IsZero() || next.Before(earliest) {
			earliest = next
		}
	}
	if earliest.IsZero() {
		s.stopRetryLocked()
		return
	}
	delay := earliest.Sub(s.now())
	if delay < 0 {
		delay = 0
	}
	s.stopRetryLocked()
	s.nextGen++
	gen := s.nextGen
	stop := s.after(delay, func() {
		s.mu.Lock()
		if s.closed || !s.started || s.retryTimer == nil || s.retryTimer.gen != gen {
			s.mu.Unlock()
			return
		}
		s.retryTimer = nil
		jobs := s.collectDueRetryJobsLocked()
		s.armRetryLocked()
		skippedIDs := s.skippedSinceArm
		if len(skippedIDs) > 0 {
			if perr := s.persistLocked(); perr != nil {
				s.logReason("persist_failed")
			}
			s.skippedSinceArm = nil
		}
		onChange := s.onChange
		onFailed := s.onDeliveryFailed
		s.mu.Unlock()
		if len(skippedIDs) > 0 && onChange != nil {
			onChange()
		}
		if onFailed != nil {
			for _, id := range skippedIDs {
				onFailed(id)
			}
		}
		for _, job := range jobs {
			s.deliverJob(job)
		}
	})
	s.retryTimer = &activeTimer{gen: gen, stop: stop}
}

// ReconcileEnabled re-reads the reminders master switch (the Enabled
// callback reflects the atomically published capabilities) and reconciles the
// retry timer with it. Callers pass no boolean: a stale argument could arrive
// out of order after a newer switch state was published. With the switch off
// the retry timer is stopped (pending entries stay pending); with it on the
// timer is re-armed per each entry's own nextRetryAt (overdue entries are
// tried immediately; entries whose window expired are skipped when due).
func (s *ReminderService) ReconcileEnabled() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if !s.isEnabled() {
		s.stopRetryLocked()
		return
	}
	s.armRetryLocked()
}

// collectDueRetryJobsLocked starts delivery of every pending missed reminder
// whose next retry is due (caller holds s.mu). Each entry's own result drives
// its next retry; entries retry independently.
func (s *ReminderService) collectDueRetryJobsLocked() []deliveryJob {
	now := s.now()
	var out []deliveryJob
	for id, pm := range s.pendingMissed {
		if pm.inFlight || now.Before(pm.nextRetryAt) {
			continue
		}
		r, ok := s.items[id]
		if !ok || !r.Enabled || r.Repeat != "once" {
			delete(s.pendingMissed, id)
			continue
		}
		if !now.Before(pm.dueAt) {
			// Catch-up window exhausted: skip the missed occurrence.
			delete(s.pendingMissed, id)
			r.Enabled = false
			r.NextAt = ""
			r.DeliveryStatus = "failed"
			r.DeliveryError = truncateErr("missed delivery window expired: " + r.DeliveryError)
			s.items[id] = r
			s.skippedSinceArm = append(s.skippedSinceArm, id)
			continue
		}
		pm.inFlight = true
		out = append(out, deliveryJob{id: id, pending: pm, gen: pm.gen})
	}
	return out
}
