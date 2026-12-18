// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: LicenseRef-Maintenant-Commercial
// See internal/commercial/LICENSE.

package escalation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	esc "github.com/kolapsis/maintenant/internal/alert/escalation"

	"github.com/kolapsis/maintenant/internal/alert"
	"github.com/kolapsis/maintenant/internal/event"
	"github.com/kolapsis/maintenant/internal/extension"
	"github.com/kolapsis/maintenant/internal/uid"
)

// Reserved level indices for non-step deliveries (negative values are intentional —
// they let us trace ack/exhausted notifications in the same table without a
// separate schema). -2 is reserved for resolve notifications (not dispatched
// today; the engine's recovery broadcast already covers user-visible feedback).
const (
	specialLevelAck       = -1
	specialLevelExhausted = -3
)

const (
	defaultOrphanTimeout = 2 * time.Minute
	maintenanceRecheck   = 60 * time.Second
	recordTimeout        = 5 * time.Second

	firstRetryDelay = 5 * time.Second
	maxRetryDelay   = time.Hour
	deliveryMaxAge  = 24 * time.Hour
)

// retryDelay is the wait after the attempts-th failed attempt, the schedule of the alert notifications: 5 seconds, doubling up to an hour.
func retryDelay(attempts int) time.Duration {
	d := firstRetryDelay
	for i := 1; i < attempts && d < maxRetryDelay; i++ {
		d *= 2
	}
	return min(d, maxRetryDelay)
}

func isPermanent(err error) bool {
	var p interface{ Permanent() bool }
	return errors.As(err, &p) && p.Permanent()
}

// Sender abstracts the synchronous-send capability of *alert.Notifier so the
// Runner can be unit-tested without spinning up an HTTP server. *alert.Notifier
// satisfies it.
type Sender interface {
	SendEventNow(ctx context.Context, eventType string, a *alert.Alert, ch *alert.NotificationChannel) error
}

// RunnerDeps bundles the dependencies of the concrete Pro escalator.
type RunnerDeps struct {
	Store         esc.Store
	AlertStore    alert.AlertStore
	ChannelStore  alert.ChannelStore
	Notifier      Sender
	Suppressor    alert.MaintenanceSuppressor
	Service       *Service
	Logger        *slog.Logger
	Clock         func() time.Time
	OrphanTimeout time.Duration
}

// Runner is the concrete alert.Escalator. It owns the runtime state machine
// (active runs, paused runs, exhausted runs) and dispatches escalation
// notifications via the provided alert.Notifier — its delivery rows live in
// escalation_deliveries (separate from notification_deliveries).
//
// Idempotence (R4): ReserveDelivery enforces a UNIQUE (run_id, level_index,
// channel_id) constraint, so a crash between ReserveDelivery and the network
// send is recovered once the claim taken with the reservation runs out, without duplicate notifications.
type Runner struct {
	store         esc.Store
	queue         esc.DeliveryQueue
	alertStore    alert.AlertStore
	channelStore  alert.ChannelStore
	notifier      Sender
	suppressor    alert.MaintenanceSuppressor
	service       *Service
	logger        *slog.Logger
	clock         func() time.Time
	orphanTimeout time.Duration

	createMu  sync.Mutex           // serializes run creation, so the engine and the retry never both start a run
	unstarted map[string]time.Time // alert id → when its runs should have started, retried each cycle

	life    context.Context // bounds the sends started in the background, whatever context asked for them
	stop    context.CancelFunc
	sendMu  sync.Mutex // orders a new background send against the stop
	sending sync.WaitGroup
}

// NewRunner wires a Runner. Store, which must also be an escalation.DeliveryQueue, AlertStore, ChannelStore,
// Notifier, Service, Logger must be non-nil. Suppressor defaults to a no-op when omitted.
func NewRunner(d RunnerDeps) *Runner {
	queue, _ := d.Store.(esc.DeliveryQueue)
	if queue == nil || d.AlertStore == nil || d.ChannelStore == nil ||
		d.Notifier == nil || d.Service == nil || d.Logger == nil {
		panic("escalation.NewRunner: required dependency missing")
	}
	clock := d.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	timeout := d.OrphanTimeout
	if timeout <= 0 {
		timeout = defaultOrphanTimeout
	}
	suppressor := d.Suppressor
	if suppressor == nil {
		suppressor = noopRunnerSuppressor{}
	}
	life, stop := context.WithCancel(context.Background())
	return &Runner{
		store:         d.Store,
		queue:         queue,
		alertStore:    d.AlertStore,
		channelStore:  d.ChannelStore,
		notifier:      d.Notifier,
		suppressor:    suppressor,
		service:       d.Service,
		logger:        d.Logger,
		clock:         clock,
		orphanTimeout: timeout,
		unstarted:     map[string]time.Time{},
		life:          life,
		stop:          stop,
	}
}

// Run holds the background sends of the runner until ctx ends, then cancels them and returns once each has recorded its outcome.
func (r *Runner) Run(ctx context.Context) {
	<-ctx.Done()
	r.sendMu.Lock()
	r.stop()
	r.sendMu.Unlock()
	r.sending.Wait()
}

// sendInBackground sends a claimed delivery on the runner's own lifetime; once the runner has stopped,
// the delivery stays pending and is retried once its claim runs out.
func (r *Runner) sendInBackground(d *esc.Delivery, a *alert.Alert, ch *alert.NotificationChannel) {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	if r.life.Err() != nil {
		return
	}
	r.sending.Go(func() { r.deliverAndUpdate(d, a, ch) })
}

type noopRunnerSuppressor struct{}

func (noopRunnerSuppressor) IsSuppressed(_ context.Context, _, _, _ string) (bool, error) {
	return false, nil
}

// --- alert.Escalator implementation ---

// OnAlertCreated starts a Run for every active policy whose filters match the
// alert and that never had a run for this alert, whatever its end. Idempotent
// per (alertID, policyID) tuple — safe to call multiple times (e.g. on severity
// escalation, when new policies become applicable).
func (r *Runner) OnAlertCreated(ctx context.Context, a *alert.Alert) error {
	// Checked per call: the licence is only validated after the runner is built.
	if a == nil || a.ID == "" || !extension.Allows(extension.CapAlertEscalation) {
		return nil
	}
	r.createMu.Lock()
	defer r.createMu.Unlock()
	now := r.clock()
	if err := r.startRuns(ctx, a, now); err != nil {
		if _, ok := r.unstarted[a.ID]; !ok {
			r.unstarted[a.ID] = now
		}
		return err
	}
	delete(r.unstarted, a.ID)
	return nil
}

// retryUnstarted starts the runs that a storage error kept from starting, on the schedule of their first attempt.
func (r *Runner) retryUnstarted(ctx context.Context) {
	r.createMu.Lock()
	ids := slices.Collect(maps.Keys(r.unstarted))
	r.createMu.Unlock()
	for _, id := range ids {
		r.retryStart(ctx, id)
	}
}

func (r *Runner) retryStart(ctx context.Context, id string) {
	r.createMu.Lock()
	defer r.createMu.Unlock()
	at, pending := r.unstarted[id]
	if !pending {
		return
	}
	a, err := r.alertStore.GetAlert(ctx, id)
	if err == nil && a != nil && a.Status == alert.StatusActive && a.AcknowledgedAt == nil {
		err = r.startRuns(ctx, a, at)
	}
	if err != nil {
		r.logger.WarnContext(ctx, "escalation: run start left for the next cycle", "error", err, "alert_id", id)
		return
	}
	delete(r.unstarted, id)
}

func (r *Runner) startRuns(ctx context.Context, a *alert.Alert, now time.Time) error {
	existing, err := r.store.SelectRunsByAlert(ctx, a.ID)
	if err != nil {
		return fmt.Errorf("escalation: list existing runs: %w", err)
	}
	covered := make(map[string]struct{}, len(existing))
	for _, run := range existing {
		if run.PolicyID != nil {
			covered[*run.PolicyID] = struct{}{}
		}
	}

	policies, err := r.store.SelectPolicies(ctx, true)
	if err != nil {
		return fmt.Errorf("escalation: list policies: %w", err)
	}

	var errs []error
	for _, p := range policies {
		if _, already := covered[p.ID]; already {
			continue
		}
		if !matchPolicyFilters(a, p) {
			continue
		}
		if len(p.Levels) == 0 {
			continue
		}

		snapshot, mErr := json.Marshal(p)
		if mErr != nil {
			r.logger.ErrorContext(ctx, "escalation: snapshot marshal", "error", mErr, "policy_id", p.ID)
			continue
		}

		nextAt := now.Add(time.Duration(p.Levels[0].DelaySeconds) * time.Second)
		policyID := p.ID
		run := &esc.Run{
			PolicyID:               &policyID,
			PolicySnapshotJSON:     string(snapshot),
			AlertID:                a.ID,
			Status:                 esc.RunStatusActive,
			LastExecutedLevelIndex: -1,
			StartedAt:              now,
			NextActionAt:           &nextAt,
		}
		if _, err := r.store.InsertRun(ctx, run); err != nil {
			errs = append(errs, fmt.Errorf("escalation: insert run of policy %s: %w", p.ID, err))
			continue
		}
		r.logger.InfoContext(ctx, "escalation: run started",
			"run_id", run.ID, "alert_id", a.ID, "policy_id", p.ID,
			"next_action_at", nextAt.Format(time.RFC3339))
	}
	return errors.Join(errs...)
}

// OnAlertAcknowledged terminates every active run attached to the alert and
// dispatches an ack notification on every channel the run has notified.
func (r *Runner) OnAlertAcknowledged(ctx context.Context, alertID string, ack alert.Acknowledgment) error {
	runs, err := r.store.SelectActiveRunsByAlert(ctx, alertID)
	if err != nil {
		return fmt.Errorf("escalation: list runs for ack: %w", err)
	}
	if len(runs) == 0 {
		return nil
	}

	a, err := r.alertStore.GetAlert(ctx, alertID)
	if err != nil {
		r.logger.ErrorContext(ctx, "escalation: load alert for ack notif", "error", err, "alert_id", alertID)
	}

	now := r.clock()
	for _, run := range runs {
		if termErr := r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByAck, now); termErr != nil {
			r.logger.ErrorContext(ctx, "escalation: terminate on ack", "error", termErr, "run_id", run.ID)
			continue
		}
		r.logger.InfoContext(ctx, "escalation: run stopped by ack",
			"run_id", run.ID, "alert_id", alertID, "by", ack.By)

		if a == nil {
			continue
		}
		channelIDs, cErr := r.notifiedChannels(ctx, run.ID)
		if cErr != nil {
			r.logger.ErrorContext(ctx, "escalation: list notified channels for ack", "error", cErr, "run_id", run.ID)
			continue
		}
		if dErr := r.dispatchLevel(ctx, run.ID, specialLevelAck, channelIDs, formatAckAlert(a, ack)); dErr != nil {
			r.logger.ErrorContext(ctx, "escalation: ack notice", "error", dErr, "run_id", run.ID)
		}
	}
	return nil
}

// notifiedChannels returns, once each and in delivery order, the channels a
// level of the run has sent to or is still sending to.
func (r *Runner) notifiedChannels(ctx context.Context, runID string) ([]string, error) {
	deliveries, err := r.store.SelectRunDeliveries(ctx, runID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(deliveries))
	var ids []string
	for _, d := range deliveries {
		if d.LevelIndex < 0 || d.ChannelID == nil {
			continue
		}
		if d.Status != esc.DeliveryStatusSent && d.Status != esc.DeliveryStatusPending {
			continue
		}
		if _, dup := seen[*d.ChannelID]; dup {
			continue
		}
		seen[*d.ChannelID] = struct{}{}
		ids = append(ids, *d.ChannelID)
	}
	return ids, nil
}

// OnAlertResolved terminates every active run attached to the alert. The
// recovery broadcast already covers user-visible feedback; we do not send a
// per-channel "resolved" notification (avoids dedup work — channels usually
// receive the recovery via the standard alert pipeline).
func (r *Runner) OnAlertResolved(ctx context.Context, alertID string, resolvedAt time.Time) error {
	runs, err := r.store.SelectActiveRunsByAlert(ctx, alertID)
	if err != nil {
		return fmt.Errorf("escalation: list runs for resolve: %w", err)
	}
	for _, run := range runs {
		if err := r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByResolution, resolvedAt); err != nil {
			r.logger.ErrorContext(ctx, "escalation: terminate on resolve", "error", err, "run_id", run.ID)
			continue
		}
		r.logger.InfoContext(ctx, "escalation: run stopped by resolution",
			"run_id", run.ID, "alert_id", alertID)
	}
	return nil
}

// OnEditionDowngraded delegates to the CE service's bulk-deactivate routine.
func (r *Runner) OnEditionDowngraded(ctx context.Context) error {
	return r.service.OnEditionDowngraded(ctx)
}

// EvaluateCycle is invoked periodically by the alert engine (default 60s). It
// retries the deliveries that are due again, then steps every due run forward.
func (r *Runner) EvaluateCycle(ctx context.Context) error {
	if !extension.Allows(extension.CapAlertEscalation) {
		r.createMu.Lock()
		clear(r.unstarted)
		r.createMu.Unlock()
		return nil
	}
	now := r.clock()
	r.retryUnstarted(ctx)

	if err := r.retryDue(ctx, now); err != nil {
		r.logger.ErrorContext(ctx, "escalation: delivery retries", "error", err)
	}

	runs, err := r.store.SelectDueRuns(ctx, now)
	if err != nil {
		return fmt.Errorf("escalation: select due runs: %w", err)
	}
	for _, run := range runs {
		if err := r.processRun(ctx, run, now); err != nil {
			r.logger.ErrorContext(ctx, "escalation: process run", "error", err, "run_id", run.ID)
		}
	}
	return nil
}

// --- internals ---

func (r *Runner) processRun(ctx context.Context, run *esc.Run, now time.Time) error {
	a, err := r.alertStore.GetAlert(ctx, run.AlertID)
	if err != nil {
		return fmt.Errorf("load alert: %w", err)
	}
	if a == nil {
		// Alert was deleted; close the run silently.
		return r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByResolution, now)
	}
	// Defensive: alert may have transitioned to resolved/silenced via a path
	// that bypassed our hooks (e.g. retention purge in flight). Stop the run.
	if a.Status != alert.StatusActive {
		return r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByResolution, now)
	}
	if a.AcknowledgedAt != nil {
		return r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByAck, now)
	}

	if r.suppressed(ctx, a) {
		recheckAt := now.Add(maintenanceRecheck)
		if err := r.store.PauseRunForMaintenance(ctx, run.ID, recheckAt); err != nil {
			return fmt.Errorf("pause run: %w", err)
		}
		r.logger.DebugContext(ctx, "escalation: run paused by maintenance", "run_id", run.ID)
		return nil
	}

	if run.Status == esc.RunStatusPausedByMaintenance {
		// Maintenance window cleared — back to active. Don't consume a level
		// this tick; the next call to EvaluateCycle will pick it up via the
		// standard active path.
		return r.store.ResumeRunFromMaintenance(ctx, run.ID, now)
	}

	policy, err := unmarshalPolicySnapshot(run.PolicySnapshotJSON)
	if err != nil {
		r.logger.ErrorContext(ctx, "escalation: bad snapshot — terminating run",
			"run_id", run.ID, "error", err)
		return r.store.TerminateRun(ctx, run.ID, esc.RunStatusStoppedByPolicyDelete, now)
	}

	nextLevel := run.LastExecutedLevelIndex + 1
	if nextLevel >= len(policy.Levels) {
		if run.LastExecutedLevelIndex >= 0 && run.LastExecutedLevelIndex < len(policy.Levels) {
			retrying, err := r.pendingAt(ctx, run.ID, run.LastExecutedLevelIndex)
			if err != nil {
				return fmt.Errorf("exhaustion notice left due: %w", err)
			}
			if retrying {
				return nil
			}
			exhAlert := formatExhaustedAlert(a, len(policy.Levels))
			err = r.dispatchLevel(ctx, run.ID, specialLevelExhausted,
				policy.Levels[run.LastExecutedLevelIndex].ChannelIDs, exhAlert)
			if errors.Is(err, errRunStopped) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("exhaustion notice left due: %w", err)
			}
		}
		return r.store.TerminateRun(ctx, run.ID, esc.RunStatusExhausted, now)
	}

	level := policy.Levels[nextLevel]
	err = r.dispatchLevel(ctx, run.ID, nextLevel, level.ChannelIDs, a)
	if errors.Is(err, errRunStopped) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("level %d left due: %w", nextLevel, err)
	}
	if err := r.alertStore.SetEscalatedAt(ctx, a.ID, now); err != nil {
		r.logger.ErrorContext(ctx, "escalation: set escalated_at", "error", err, "alert_id", a.ID, "run_id", run.ID)
	}

	// Schedule the next tick. After the last level we still want the run to
	// surface once more so the next cycle can dispatch the "exhausted" notif
	// and terminate the run: next_action_at = now makes that happen.
	nextAt := now
	if nextLevel+1 < len(policy.Levels) {
		// Step from the due slot, not from now: delays are cumulative and only a maintenance pause shifts them.
		dueAt := now
		if run.NextActionAt != nil {
			dueAt = *run.NextActionAt
		}
		gap := policy.Levels[nextLevel+1].DelaySeconds - level.DelaySeconds
		nextAt = dueAt.Add(time.Duration(gap) * time.Second)
	}
	if err := r.store.UpdateRunProgress(ctx, run.ID, nextLevel, &nextAt, esc.RunStatusActive); err != nil {
		return fmt.Errorf("update run progress: %w", err)
	}
	return nil
}

// suppressed reports whether a maintenance window covers the alert's entity, and false when that cannot be read, so
// that a failing suppressor never stalls an escalation.
func (r *Runner) suppressed(ctx context.Context, a *alert.Alert) bool {
	covered, err := r.suppressor.IsSuppressed(ctx, a.Source, a.EntityType, a.EntityID)
	if err != nil {
		r.logger.ErrorContext(ctx, "escalation: suppressor", "error", err, "alert_id", a.ID)
	}
	return covered
}

// pendingAt reports whether a delivery of a level of the run is still being sent or waits for a retry.
func (r *Runner) pendingAt(ctx context.Context, runID string, levelIndex int) (bool, error) {
	deliveries, err := r.store.SelectRunDeliveries(ctx, runID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(deliveries, func(d *esc.Delivery) bool {
		return d.LevelIndex == levelIndex && d.Status == esc.DeliveryStatusPending
	}), nil
}

var errRunStopped = errors.New("run stopped, or its alert acknowledged or resolved")

// dispatchLevel hands a level to each of its channels; it fails when one is left to a later attempt, at once with errRunStopped.
func (r *Runner) dispatchLevel(ctx context.Context, runID string, levelIndex int, channelIDs []string, a *alert.Alert) error {
	now := r.clock()
	var errs []error
	for _, chID := range channelIDs {
		err := r.dispatchToChannel(ctx, runID, levelIndex, chID, a, now)
		if errors.Is(err, errRunStopped) {
			return err
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (r *Runner) reserve(ctx context.Context, d *esc.Delivery) (bool, error) {
	if d.LevelIndex == specialLevelAck { // sent once the run has stopped, so the guard would refuse it
		_, err := r.store.InsertDelivery(ctx, d)
		return err == nil, err
	}
	return r.store.ReserveDelivery(ctx, d)
}

// dispatchToChannel reserves a delivery row (UNIQUE constraint catches crash-recovery
// duplicates, FR-022): a pending one sent in a goroutine for an enabled channel, a failed
// one that traces a disabled or deleted channel. One channel's failure must not block the others.
func (r *Runner) dispatchToChannel(ctx context.Context, runID string, levelIndex int, chID string, a *alert.Alert, now time.Time) error {
	ch, err := r.channelStore.GetChannel(ctx, chID)
	if err != nil {
		return fmt.Errorf("read channel %s: %w", chID, err)
	}
	delivery := &esc.Delivery{
		RunID:            runID,
		LevelIndex:       levelIndex,
		ChannelID:        &chID,
		Status:           esc.DeliveryStatusPending,
		AttemptStartedAt: now,
		CreatedAt:        now,
	}
	switch {
	case ch == nil:
		r.logger.WarnContext(ctx, "escalation: channel not found", "channel_id", chID, "run_id", runID)
		// The foreign key refuses the channel id, so the derived row id is what keeps one trace per level.
		delivery.ChannelID, delivery.ID = nil, uid.LevelTrace(runID, levelIndex, chID)
		delivery.Status, delivery.Error = esc.DeliveryStatusFailed, "channel deleted: "+chID
	case !ch.Enabled:
		delivery.Status, delivery.Error = esc.DeliveryStatusFailed, "channel disabled"
	default:
		delivery.Attempts, delivery.NextAttemptAt = 1, now.Add(r.orphanTimeout) // reserved with its first attempt already taken
	}
	reserved, err := r.reserve(ctx, delivery)
	switch {
	case errors.Is(err, esc.ErrDeliveryDuplicate):
		return nil
	case err != nil:
		return fmt.Errorf("reserve delivery to channel %s: %w", chID, err)
	case !reserved:
		return errRunStopped
	}
	if delivery.Status == esc.DeliveryStatusPending {
		r.sendInBackground(delivery, a, ch)
	}
	return nil
}

// deliverAndUpdate makes the attempt of a claimed delivery, then records it sent, failed, or due again after the
// retry delay while it is not past its 24 hours.
func (r *Runner) deliverAndUpdate(delivery *esc.Delivery, a *alert.Alert, ch *alert.NotificationChannel) {
	eventType := event.AlertFired
	if delivery.LevelIndex == specialLevelAck {
		eventType = event.AlertAcknowledged
	}
	claim := delivery.NextAttemptAt
	// Over before the claim runs out and the attempt could be taken a second time.
	sendCtx, cancelSend := context.WithTimeout(r.life, r.orphanTimeout-recordTimeout)
	err := r.notifier.SendEventNow(sendCtx, eventType, a, ch)
	cancelSend()
	now := r.clock()
	next := now.Add(retryDelay(delivery.Attempts))
	switch {
	case err == nil:
		delivery.Status, delivery.Error, delivery.SentAt = esc.DeliveryStatusSent, "", &now
	case !isPermanent(err) && !next.After(delivery.CreatedAt.Add(deliveryMaxAge)):
		delivery.Error, delivery.NextAttemptAt = truncateErr(err.Error()), next
	default:
		delivery.Status, delivery.Error = esc.DeliveryStatusFailed, truncateErr(err.Error())
	}
	// Still written when the runner stops right after the send, so the outcome is not sent again at the next start.
	recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(r.life), recordTimeout)
	defer cancelRecord()
	held, uErr := r.queue.SettleDelivery(recordCtx, delivery, claim)
	switch {
	case uErr != nil:
		r.logger.ErrorContext(recordCtx, "escalation: record delivery, it is due again once its claim runs out", "error", uErr, "delivery_id", delivery.ID)
	case !held:
		r.logger.InfoContext(recordCtx, "escalation: delivery claimed by another worker meanwhile, outcome left to it", "delivery_id", delivery.ID)
	}
}

// retryDue sends again the pending deliveries whose next attempt is due, while what they announce still holds.
func (r *Runner) retryDue(ctx context.Context, now time.Time) error {
	due, err := r.queue.SelectDueDeliveries(ctx, now)
	if err != nil {
		return fmt.Errorf("select due deliveries: %w", err)
	}
	for _, d := range due {
		if now.After(d.CreatedAt.Add(deliveryMaxAge)) {
			r.closeDelivery(ctx, d, esc.DeliveryStatusFailed, fmt.Sprintf("not delivered within %d hours", int(deliveryMaxAge.Hours())))
			continue
		}
		run, err := r.store.SelectRun(ctx, d.RunID)
		if err != nil {
			r.keepDue(ctx, d, err)
			continue
		}
		if run == nil {
			r.closeDelivery(ctx, d, esc.DeliveryStatusAbandoned, "run vanished")
			continue
		}
		a, err := r.alertStore.GetAlert(ctx, run.AlertID)
		if err != nil {
			r.keepDue(ctx, d, err)
			continue
		}
		if reason := outdated(d, run, a); reason != "" {
			r.closeDelivery(ctx, d, esc.DeliveryStatusAbandoned, reason)
			continue
		}
		if d.LevelIndex != specialLevelAck && r.suppressed(ctx, a) {
			continue // retried once the maintenance window is over
		}
		if d.ChannelID == nil {
			r.closeDelivery(ctx, d, esc.DeliveryStatusAbandoned, "channel removed")
			continue
		}
		ch, err := r.channelStore.GetChannel(ctx, *d.ChannelID)
		if err != nil {
			r.keepDue(ctx, d, err)
			continue
		}
		switch {
		case ch == nil:
			r.closeDelivery(ctx, d, esc.DeliveryStatusAbandoned, "channel unavailable")
			continue
		case !ch.Enabled:
			r.closeDelivery(ctx, d, esc.DeliveryStatusFailed, "channel disabled")
			continue
		}
		taken, err := r.queue.ClaimDelivery(ctx, d, now, now.Add(r.orphanTimeout))
		if err != nil {
			r.keepDue(ctx, d, err)
			continue
		}
		if taken {
			r.sendInBackground(d, retriedPayload(d, run, a), ch)
		}
	}
	return nil
}

// outdated says why a due delivery no longer has to go out, or "" when it still does.
func outdated(d *esc.Delivery, run *esc.Run, a *alert.Alert) string {
	switch {
	case a == nil || a.Status != alert.StatusActive:
		return "alert no longer active"
	case d.LevelIndex == specialLevelAck:
		return ""
	case a.AcknowledgedAt != nil:
		return "alert acknowledged"
	case run.Status != esc.RunStatusActive && run.Status != esc.RunStatusPausedByMaintenance && run.Status != esc.RunStatusExhausted:
		return "run stopped"
	}
	return ""
}

// retriedPayload is the alert a retried delivery carries, worded as its first attempt was.
func retriedPayload(d *esc.Delivery, run *esc.Run, a *alert.Alert) *alert.Alert {
	switch d.LevelIndex {
	case specialLevelAck:
		ack := alert.Acknowledgment{By: a.AcknowledgedBy}
		if a.AcknowledgedAt != nil {
			ack.At = *a.AcknowledgedAt
		}
		return formatAckAlert(a, ack)
	case specialLevelExhausted:
		return formatExhaustedAlert(a, run.LastExecutedLevelIndex+1)
	}
	return a
}

func (r *Runner) keepDue(ctx context.Context, d *esc.Delivery, err error) {
	r.logger.WarnContext(ctx, "escalation: delivery retry left for the next cycle", "error", err, "delivery_id", d.ID)
}

func (r *Runner) closeDelivery(ctx context.Context, d *esc.Delivery, status, reason string) {
	d.Status = status
	d.Error = reason
	if err := r.store.UpdateDelivery(ctx, d); err != nil {
		r.logger.WarnContext(ctx, "escalation: close delivery, left for the next cycle", "error", err, "delivery_id", d.ID)
	}
}

// --- helpers ---

// matchPolicyFilters reports whether an alert satisfies a policy's filters.
// Empty filter buckets match everything (universe).
func matchPolicyFilters(a *alert.Alert, p *esc.Policy) bool {
	if len(p.Filters.Severities) > 0 && !slices.Contains(p.Filters.Severities, a.Severity) {
		return false
	}
	if len(p.Filters.Scopes) > 0 {
		matched := false
		for _, sc := range p.Filters.Scopes {
			if sc.Kind == a.EntityType && sc.RefID == a.EntityID {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func unmarshalPolicySnapshot(s string) (*esc.Policy, error) {
	if s == "" {
		return nil, errors.New("empty snapshot")
	}
	var p esc.Policy
	if err := json.Unmarshal([]byte(s), &p); err != nil {
		return nil, fmt.Errorf("unmarshal snapshot: %w", err)
	}
	return &p, nil
}

// formatAckAlert produces a synthetic *Alert reusing the notifier's formatting
// pipeline. Cloning lets us override Message without mutating the
// upstream alert tracked by the engine.
func formatAckAlert(a *alert.Alert, ack alert.Acknowledgment) *alert.Alert {
	cp := *a
	at := ack.At.UTC().Format(time.RFC3339)
	if ack.By == "" {
		cp.Notice = "Acknowledged at " + at
	} else {
		cp.Notice = fmt.Sprintf("Acknowledged by %s at %s", ack.By, at)
	}
	cp.Message = cp.Notice + ": " + a.Message
	return &cp
}

// formatExhaustedAlert produces a synthetic *Alert for the "escalation
// exhausted, human intervention required" notification (FR-013).
func formatExhaustedAlert(a *alert.Alert, totalLevels int) *alert.Alert {
	cp := *a
	// Keep severity/status of the original alert so the notifier still routes
	// it as a critical/warning event but with an explicit message.
	levels := "levels"
	if totalLevels == 1 {
		levels = "level"
	}
	cp.Notice = fmt.Sprintf("Escalation exhausted after %d %s without acknowledgment, human action required", totalLevels, levels)
	cp.Message = cp.Notice + ": " + a.Message
	return &cp
}

// truncateErr keeps the persisted error column compact (DB-friendly).
func truncateErr(s string) string {
	const max = 500
	s = strings.TrimSpace(s)
	if len(s) > max {
		return s[:max]
	}
	return s
}
