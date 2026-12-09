// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package heartbeat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kolapsis/maintenant/internal/event"
	"github.com/kolapsis/maintenant/internal/extension"
	"github.com/kolapsis/maintenant/internal/uid"
)

// EventCallback is called when a heartbeat event occurs (for SSE broadcasting).
type EventCallback func(eventType string, data interface{})

// AlertCallback is called when an alert or recovery event occurs.
type AlertCallback func(h *Heartbeat, alertType string, details map[string]interface{})

// LicenseChecker determines license-gated capabilities.
type LicenseChecker interface {
	CanCreateHeartbeat(currentCount int) bool
	CanStorePayload() bool
}

// DefaultLicenseChecker caps heartbeats at the running edition's limit, read at every call.
type DefaultLicenseChecker struct{}

func (DefaultLicenseChecker) CanCreateHeartbeat(currentCount int) bool {
	return extension.WithinLimit(extension.ResourceHeartbeats, currentCount)
}

func (DefaultLicenseChecker) CanStorePayload() bool {
	return false
}

var (
	ErrHeartbeatNotFound = errors.New("heartbeat not found")
	ErrLimitReached      = errors.New("heartbeat limit reached")
	ErrInvalidInput      = errors.New("invalid input")
	ErrInvalidExitCode   = errors.New("invalid exit code")
	ErrStateConflict     = errors.New("heartbeat state kept changing")
)

// Deps holds all dependencies for the heartbeat Service.
type Deps struct {
	Store          HeartbeatStore // required
	Logger         *slog.Logger   // required
	LicenseChecker LicenseChecker // optional, defaults to DefaultLicenseChecker
	EventCallback  EventCallback  // optional — nil-safe
	AlertCallback  AlertCallback  // optional — nil-safe
	BaseURL        string         // optional
	StartedAt      time.Time      // optional — zero disables the startup grace
}

// Service orchestrates heartbeat monitoring logic.
type Service struct {
	store          HeartbeatStore
	logger         *slog.Logger
	onEvent        EventCallback
	alertCallback  AlertCallback
	licenseChecker LicenseChecker
	baseURL        string
	startedAt      time.Time
	createMu       sync.Mutex
	running        sync.WaitGroup
}

// NewService creates a new heartbeat service with all dependencies.
func NewService(d Deps) *Service {
	if d.Store == nil {
		panic("heartbeat.NewService: Store is required")
	}
	if d.Logger == nil {
		panic("heartbeat.NewService: Logger is required")
	}
	lc := d.LicenseChecker
	if lc == nil {
		lc = DefaultLicenseChecker{}
	}
	return &Service{
		store:          d.Store,
		logger:         d.Logger,
		licenseChecker: lc,
		onEvent:        d.EventCallback,
		alertCallback:  d.AlertCallback,
		baseURL:        d.BaseURL,
		startedAt:      d.StartedAt,
	}
}

// SetEventCallback sets the callback for broadcasting heartbeat events.
func (s *Service) SetEventCallback(cb EventCallback) {
	s.onEvent = cb
}

// SetAlertCallback sets the callback for alert/recovery events.
func (s *Service) SetAlertCallback(cb AlertCallback) {
	s.alertCallback = cb
}

// SetBaseURL sets the base URL for generating ping URLs and snippets.
func (s *Service) SetBaseURL(url string) {
	s.baseURL = url
}

// BaseURL returns the configured base URL.
func (s *Service) BaseURL() string {
	return s.baseURL
}

// --- CRUD ---

// CreateHeartbeat creates a heartbeat pinged through the supplied token.
func (s *Service) CreateHeartbeat(ctx context.Context, input CreateHeartbeatInput, token string) (*Heartbeat, error) {
	if err := validateCreateInput(input); err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}

	h := &Heartbeat{
		ID:              uid.New(),
		PingToken:       token,
		Name:            input.Name,
		Status:          StatusNew,
		AlertState:      AlertNormal,
		IntervalSeconds: input.IntervalSeconds,
		GraceSeconds:    input.GraceSeconds,
	}

	id, err := s.createWithinLimit(ctx, h)
	if err != nil {
		return nil, err
	}

	created, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}

	s.emitEvent(event.HeartbeatCreated, map[string]interface{}{
		"heartbeat_id": created.ID,
		"name":         created.Name,
		"status":       string(created.Status),
	})

	return created, nil
}

func (s *Service) createWithinLimit(ctx context.Context, h *Heartbeat) (string, error) {
	s.createMu.Lock()
	defer s.createMu.Unlock()
	count, err := s.store.CountActiveHeartbeats(ctx)
	if err != nil {
		return "", fmt.Errorf("count heartbeats: %w", err)
	}
	if !s.licenseChecker.CanCreateHeartbeat(count) {
		return "", ErrLimitReached
	}
	id, err := s.store.CreateHeartbeat(ctx, h)
	if err != nil {
		return "", fmt.Errorf("create heartbeat: %w", err)
	}
	return id, nil
}

// GetHeartbeatByPingToken returns the heartbeat a ping token belongs to, or nil when no heartbeat has it.
func (s *Service) GetHeartbeatByPingToken(ctx context.Context, token string) (*Heartbeat, error) {
	return s.store.GetHeartbeatByPingToken(ctx, token)
}

func (s *Service) GetHeartbeat(ctx context.Context, id string) (*Heartbeat, error) {
	h, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}
	return h, nil
}

func (s *Service) ListHeartbeats(ctx context.Context, opts ListHeartbeatsOpts) ([]*Heartbeat, error) {
	return s.store.ListHeartbeats(ctx, opts)
}

// CountActiveHeartbeats returns the count of all active heartbeat monitors.
func (s *Service) CountActiveHeartbeats(ctx context.Context) (int, error) {
	return s.store.CountActiveHeartbeats(ctx)
}

func (s *Service) UpdateHeartbeat(ctx context.Context, id string, input UpdateHeartbeatInput) (*Heartbeat, error) {
	h, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}

	if input.Name != nil && (len(*input.Name) == 0 || len(*input.Name) > MaxNameLength) {
		return nil, fmt.Errorf("%w: name must be 1-%d characters", ErrInvalidInput, MaxNameLength)
	}
	if input.IntervalSeconds != nil && (*input.IntervalSeconds < MinIntervalSeconds || *input.IntervalSeconds > MaxIntervalSeconds) {
		return nil, fmt.Errorf("%w: interval must be %d-%d seconds", ErrInvalidInput, MinIntervalSeconds, MaxIntervalSeconds)
	}
	if input.IntervalSeconds != nil || input.GraceSeconds != nil {
		interval, grace := h.IntervalSeconds, h.GraceSeconds
		if input.IntervalSeconds != nil {
			interval = *input.IntervalSeconds
		}
		if input.GraceSeconds != nil {
			grace = *input.GraceSeconds
		}
		if grace < 0 || grace > interval {
			return nil, fmt.Errorf("%w: grace must be 0-%d seconds", ErrInvalidInput, interval)
		}
	}

	if err := s.store.UpdateHeartbeat(ctx, id, input); err != nil {
		return nil, err
	}

	updated, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, ErrHeartbeatNotFound
	}

	payload := map[string]interface{}{
		"heartbeat_id":     updated.ID,
		"name":             updated.Name,
		"interval_seconds": updated.IntervalSeconds,
		"grace_seconds":    updated.GraceSeconds,
	}
	if updated.NextDeadlineAt != nil {
		payload["next_deadline_at"] = updated.NextDeadlineAt
	}
	s.emitEvent(event.HeartbeatUpdated, payload)

	return updated, nil
}

func (s *Service) DeleteHeartbeat(ctx context.Context, id string) error {
	h, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return err
	}
	if h == nil {
		return ErrHeartbeatNotFound
	}

	if err := s.store.DeleteHeartbeat(ctx, id); err != nil {
		return err
	}

	s.emitEvent(event.HeartbeatDeleted, map[string]interface{}{
		"heartbeat_id": id,
	})

	return nil
}

// --- Ping Processing ---

const pingTimeout = 5 * time.Second

func (s *Service) ProcessPing(ctx context.Context, token string, sourceIP, httpMethod string, payload *string, agentID *string) (*Heartbeat, error) {
	h, _, err := s.RecordPing(ctx, token, sourceIP, httpMethod, payload, agentID)
	return h, err
}

// RecordPing processes a success ping and returns the id of the stored ping.
func (s *Service) RecordPing(ctx context.Context, token string, sourceIP, httpMethod string, payload *string, agentID *string) (*Heartbeat, string, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pingTimeout)
	defer cancel()
	h, err := s.store.GetHeartbeatByPingToken(ctx, token)
	if err != nil {
		return nil, "", err
	}
	if h == nil {
		return nil, "", ErrHeartbeatNotFound
	}

	s.logger.Debug("heartbeat: ping received", "heartbeat_id", h.ID, "source_ip", sourceIP)

	now := time.Now()

	storedPayload := s.filterPayload(payload)

	// State transition
	newStatus := StatusUp
	var runDuration *int64
	var alertState AlertState
	var recovering bool
	var before Heartbeat
	h, previousStatus, _, err := s.commitState(ctx, h, func(h *Heartbeat) (HeartbeatStatus, AlertState, bool) {
		before = *h
		deadline := now.Add(time.Duration(h.IntervalSeconds+h.GraceSeconds) * time.Second)
		h.LastPingAt = &now
		h.NextDeadlineAt = &deadline
		h.ConsecutiveSuccesses++
		h.ConsecutiveFailures = 0

		// Handle started → up (completion ping)
		runDuration = nil
		if h.Status == StatusStarted && h.CurrentRunStartedAt != nil {
			d := now.Sub(*h.CurrentRunStartedAt).Milliseconds()
			runDuration = &d
			h.LastDurationMs = &d
			h.CurrentRunStartedAt = nil
		}

		// Recover from a missed deadline or from an alerting state left
		// by a start/finish pair (down -> start -> finish never crosses StatusDown here).
		alertState = h.AlertState
		recovering = h.Status == StatusDown || h.AlertState == AlertAlerting
		if recovering {
			alertState = AlertNormal
		}
		return newStatus, alertState, true
	})
	if err != nil {
		return nil, "", err
	}

	// Record ping
	ping := &HeartbeatPing{
		HeartbeatID: h.ID,
		PingType:    PingSuccess,
		SourceIP:    sourceIP,
		HTTPMethod:  httpMethod,
		Payload:     storedPayload,
		Timestamp:   now,
	}
	pingID, err := s.store.InsertPing(ctx, ping)
	if err != nil {
		s.revertPing(ctx, h, newStatus, alertState, now, before)
		return nil, "", fmt.Errorf("insert ping: %w", err)
	}

	if runDuration != nil {
		s.logger.Debug("heartbeat: execution completed", "heartbeat_id", h.ID, "duration_ms", *runDuration)
		exec, err := s.store.GetCurrentExecution(ctx, h.ID)
		if err == nil && exec != nil {
			if err := s.store.UpdateExecution(ctx, exec.ID, &now, runDuration, nil, OutcomeSuccess, storedPayload); err != nil {
				s.logger.Error("update execution", "execution_id", exec.ID, "error", err)
			}
		}
	} else {
		// Create execution record for non-start/finish tracking
		exec := &HeartbeatExecution{
			HeartbeatID: h.ID,
			CompletedAt: &now,
			Outcome:     OutcomeSuccess,
			Payload:     storedPayload,
		}
		if _, err := s.store.InsertExecution(ctx, exec); err != nil {
			s.logger.Error("insert execution", "heartbeat_id", h.ID, "error", err)
		}
	}
	s.endPause(ctx, h.ID, previousStatus, now)

	// Emit events
	payloadOut := pingReceivedPayload(h, PingSuccess, newStatus)
	payloadOut["agent_id"] = agentID
	s.emitEvent(event.HeartbeatPingReceived, payloadOut)

	if newStatus != previousStatus {
		s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
			"heartbeat_id": h.ID,
			"old_status":   string(previousStatus),
			"new_status":   string(newStatus),
			"agent_id":     agentID,
		})
	}

	// Recovery alert
	if recovering {
		s.emitEvent(event.HeartbeatRecovery, map[string]interface{}{
			"heartbeat_id": h.ID,
			"name":         h.Name,
			"agent_id":     agentID,
		})
		if s.alertCallback != nil {
			s.alertCallback(h, "recovery", map[string]interface{}{
				"heartbeat_id": h.ID,
				"name":         h.Name,
			})
		}
	}

	h.Status = newStatus
	h.AlertState = alertState
	return h, pingID, nil
}

// revertPing restores the state a success ping committed when its ping row could not be stored, unless something changed it since.
func (s *Service) revertPing(ctx context.Context, h *Heartbeat, status HeartbeatStatus, alertState AlertState, pingAt time.Time, before Heartbeat) {
	h.Status, h.AlertState = status, alertState
	_, _, _, err := s.commitState(ctx, h, func(h *Heartbeat) (HeartbeatStatus, AlertState, bool) {
		if h.Status != status || h.LastPingAt == nil || !h.LastPingAt.Equal(pingAt) {
			return "", "", false
		}
		*h = before
		return before.Status, before.AlertState, true
	})
	if err != nil {
		s.logger.Error("revert heartbeat state", "heartbeat_id", h.ID, "error", err)
	}
}

func (s *Service) ProcessStartPing(ctx context.Context, token string, sourceIP, httpMethod string) (*Heartbeat, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pingTimeout)
	defer cancel()
	h, err := s.store.GetHeartbeatByPingToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}

	s.logger.Debug("heartbeat: start ping received", "heartbeat_id", h.ID)

	now := time.Now()

	// Record ping
	ping := &HeartbeatPing{
		HeartbeatID: h.ID,
		PingType:    PingStart,
		SourceIP:    sourceIP,
		HTTPMethod:  httpMethod,
		Timestamp:   now,
	}
	if _, err := s.store.InsertPing(ctx, ping); err != nil {
		return nil, fmt.Errorf("insert start ping: %w", err)
	}

	// Update state
	newStatus := StatusStarted
	h, previousStatus, _, err := s.commitState(ctx, h, func(h *Heartbeat) (HeartbeatStatus, AlertState, bool) {
		deadline := now.Add(time.Duration(h.IntervalSeconds+h.GraceSeconds) * time.Second)
		h.NextDeadlineAt = &deadline
		h.CurrentRunStartedAt = &now
		return newStatus, h.AlertState, true
	})
	if err != nil {
		return nil, err
	}

	// Close any in-progress execution as timeout
	currentExec, err := s.store.GetCurrentExecution(ctx, h.ID)
	if err == nil && currentExec != nil {
		s.logger.Debug("heartbeat: timing out previous execution", "heartbeat_id", h.ID, "execution_id", currentExec.ID)
		if err := s.store.UpdateExecution(ctx, currentExec.ID, &now, nil, nil, OutcomeTimeout, nil); err != nil {
			s.logger.Error("timeout previous execution", "execution_id", currentExec.ID, "error", err)
		}
	}

	// Create new execution
	exec := &HeartbeatExecution{
		HeartbeatID: h.ID,
		StartedAt:   &now,
		Outcome:     OutcomeInProgress,
	}
	if _, err := s.store.InsertExecution(ctx, exec); err != nil {
		s.logger.Error("insert start execution", "heartbeat_id", h.ID, "error", err)
	}
	s.endPause(ctx, h.ID, previousStatus, now)

	// Emit events
	s.emitEvent(event.HeartbeatPingReceived, pingReceivedPayload(h, PingStart, newStatus))

	if newStatus != previousStatus {
		s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
			"heartbeat_id": h.ID,
			"old_status":   string(previousStatus),
			"new_status":   string(newStatus),
		})
	}

	h.Status = newStatus
	return h, nil
}

func (s *Service) ProcessExitCodePing(ctx context.Context, token string, exitCode int, sourceIP, httpMethod string, payload *string) (*Heartbeat, error) {
	if exitCode < 0 || exitCode > 255 {
		return nil, ErrInvalidExitCode
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pingTimeout)
	defer cancel()

	h, err := s.store.GetHeartbeatByPingToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}

	s.logger.Debug("heartbeat: exit code ping received", "heartbeat_id", h.ID, "exit_code", exitCode)

	now := time.Now()

	// Record ping
	storedPayload := s.filterPayload(payload)
	ping := &HeartbeatPing{
		HeartbeatID: h.ID,
		PingType:    PingExitCode,
		ExitCode:    &exitCode,
		SourceIP:    sourceIP,
		HTTPMethod:  httpMethod,
		Payload:     storedPayload,
		Timestamp:   now,
	}
	if _, err := s.store.InsertPing(ctx, ping); err != nil {
		return nil, fmt.Errorf("insert exit code ping: %w", err)
	}

	newStatus := StatusUp
	var durationMs *int64
	var outcome ExecutionOutcome
	var alertState AlertState
	var recovering bool
	h, previousStatus, _, err := s.commitState(ctx, h, func(h *Heartbeat) (HeartbeatStatus, AlertState, bool) {
		// Reset deadline (job did run)
		deadline := now.Add(time.Duration(h.IntervalSeconds+h.GraceSeconds) * time.Second)
		h.LastPingAt = &now
		h.NextDeadlineAt = &deadline
		h.LastExitCode = &exitCode

		// Handle started → up (completion)
		durationMs = nil
		if h.Status == StatusStarted && h.CurrentRunStartedAt != nil {
			d := now.Sub(*h.CurrentRunStartedAt).Milliseconds()
			durationMs = &d
			h.LastDurationMs = &d
			h.CurrentRunStartedAt = nil
		}

		// Determine outcome and alert state
		alertState = h.AlertState
		recovering = false
		if exitCode == 0 {
			outcome = OutcomeSuccess
			h.ConsecutiveSuccesses++
			h.ConsecutiveFailures = 0
			if alertState == AlertAlerting {
				alertState = AlertNormal
			}
			recovering = h.Status == StatusDown || h.AlertState == AlertAlerting
		} else {
			outcome = OutcomeFailure
			h.ConsecutiveFailures++
			h.ConsecutiveSuccesses = 0
			alertState = AlertAlerting
		}
		return newStatus, alertState, true
	})
	if err != nil {
		return nil, err
	}

	// Update or create execution record
	currentExec, _ := s.store.GetCurrentExecution(ctx, h.ID)
	if currentExec != nil {
		if err := s.store.UpdateExecution(ctx, currentExec.ID, &now, durationMs, &exitCode, outcome, storedPayload); err != nil {
			s.logger.Error("update execution", "execution_id", currentExec.ID, "error", err)
		}
	} else {
		exec := &HeartbeatExecution{
			HeartbeatID: h.ID,
			CompletedAt: &now,
			DurationMs:  durationMs,
			ExitCode:    &exitCode,
			Outcome:     outcome,
			Payload:     storedPayload,
		}
		if _, err := s.store.InsertExecution(ctx, exec); err != nil {
			s.logger.Error("insert execution", "heartbeat_id", h.ID, "error", err)
		}
	}
	s.endPause(ctx, h.ID, previousStatus, now)

	// Emit events
	payloadOut := pingReceivedPayload(h, PingExitCode, newStatus)
	payloadOut["exit_code"] = exitCode
	s.emitEvent(event.HeartbeatPingReceived, payloadOut)

	if newStatus != previousStatus {
		s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
			"heartbeat_id": h.ID,
			"old_status":   string(previousStatus),
			"new_status":   string(newStatus),
		})
	}

	// Alert or recovery
	if exitCode != 0 {
		s.emitEvent(event.HeartbeatAlert, map[string]interface{}{
			"heartbeat_id": h.ID,
			"name":         h.Name,
			"alert_type":   AlertTypeExitCodeFailure,
			"details":      fmt.Sprintf("exit code %d", exitCode),
		})
		if s.alertCallback != nil {
			s.alertCallback(h, "alert", map[string]interface{}{
				"heartbeat_id": h.ID,
				"name":         h.Name,
				"exit_code":    exitCode,
				"alert_type":   AlertTypeExitCodeFailure,
				"message":      fmt.Sprintf("exit code %d", exitCode),
			})
		}
	} else if recovering {
		s.emitEvent(event.HeartbeatRecovery, map[string]interface{}{
			"heartbeat_id": h.ID,
			"name":         h.Name,
		})
		if s.alertCallback != nil {
			s.alertCallback(h, "recovery", map[string]interface{}{
				"heartbeat_id": h.ID,
				"name":         h.Name,
			})
		}
	}

	h.Status = newStatus
	h.AlertState = alertState
	return h, nil
}

// --- Deadline Checker ---

// StartupGrace is how long after startup a missed deadline is attributed to the restart rather than alerted on.
const StartupGrace = 2 * time.Minute

func (s *Service) withinStartupGrace(now time.Time, deadline *time.Time) bool {
	if deadline == nil || s.startedAt.IsZero() {
		return false
	}
	graceEnd := s.startedAt.Add(StartupGrace)
	return now.Before(graceEnd) && deadline.After(s.startedAt.Add(-StartupGrace))
}

func (s *Service) StartDeadlineChecker(ctx context.Context) {
	if n, err := s.store.PostponeOverdueDeadlines(ctx, time.Now()); err != nil {
		s.logger.Error("postpone deadlines passed while stopped", "error", err)
	} else if n > 0 {
		s.logger.Info("heartbeat: deadlines passed while stopped postponed", "count", n)
	}
	s.running.Go(func() {
		s.logger.Info("heartbeat: deadline checker started")
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.logger.Debug("heartbeat: running deadline check")
				s.checkDeadlines(ctx)
			}
		}
	})
}

// Wait blocks until the deadline checker has returned, which follows the end of its context.
func (s *Service) Wait() {
	s.running.Wait()
}

func (s *Service) checkDeadlines(ctx context.Context) {
	now := time.Now()
	overdue, err := s.store.ListOverdueHeartbeats(ctx, now)
	if err != nil {
		s.logger.Error("list overdue heartbeats", "error", err)
		return
	}

	for _, h := range overdue {
		if s.withinStartupGrace(now, h.NextDeadlineAt) {
			s.logger.Info("heartbeat: deadline missed within startup grace, not alerting",
				"heartbeat_id", h.ID, "name", h.Name, "deadline", h.NextDeadlineAt)
			continue
		}

		h, previousStatus, applied, err := s.commitState(ctx, h, func(h *Heartbeat) (HeartbeatStatus, AlertState, bool) {
			if !isOverdue(h, now) {
				return "", "", false
			}
			h.ConsecutiveFailures++
			h.ConsecutiveSuccesses = 0
			return StatusDown, AlertAlerting, true
		})
		if err != nil {
			s.logger.Error("update overdue heartbeat", "heartbeat_id", h.ID, "error", err)
			continue
		}
		if !applied {
			continue
		}

		alertMsg := "Heartbeat missed deadline"
		if previousStatus == StatusStarted {
			alertMsg = "Job started but never finished"
		}
		h.Status = StatusDown
		h.AlertState = AlertAlerting

		// Mark in-progress execution as timeout
		if previousStatus == StatusStarted {
			exec, err := s.store.GetCurrentExecution(ctx, h.ID)
			if err == nil && exec != nil {
				if err := s.store.UpdateExecution(ctx, exec.ID, &now, nil, nil, OutcomeTimeout, nil); err != nil {
					s.logger.Error("timeout execution", "execution_id", exec.ID, "error", err)
				}
			}
		}

		s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
			"heartbeat_id": h.ID,
			"old_status":   string(previousStatus),
			"new_status":   string(StatusDown),
		})

		s.emitEvent(event.HeartbeatAlert, map[string]interface{}{
			"heartbeat_id": h.ID,
			"name":         h.Name,
			"alert_type":   AlertTypeDeadlineMissed,
			"details":      alertMsg,
		})

		if s.alertCallback != nil {
			s.alertCallback(h, "alert", map[string]interface{}{
				"heartbeat_id": h.ID,
				"name":         h.Name,
				"alert_type":   AlertTypeDeadlineMissed,
				"message":      alertMsg,
			})
		}

		s.logger.Warn("heartbeat deadline missed",
			"heartbeat_id", h.ID,
			"name", h.Name,
			"previous_status", string(previousStatus))
	}

	s.logger.Debug("heartbeat: deadline check completed", "overdue_count", len(overdue))
}

func isOverdue(h *Heartbeat, now time.Time) bool {
	return (h.Status == StatusUp || h.Status == StatusStarted) && h.NextDeadlineAt != nil && h.NextDeadlineAt.Before(now)
}

const maxStateAttempts = 5

// commitState applies compute to h and writes the result only if the row still holds the status and deadline h was
// read with; when a concurrent write got there first it re-reads the row and computes again. compute reports false to
// give up on the fresh row. It returns the row it wrote (or last read), the status that row had before, and whether it wrote.
func (s *Service) commitState(ctx context.Context, h *Heartbeat,
	compute func(h *Heartbeat) (HeartbeatStatus, AlertState, bool)) (*Heartbeat, HeartbeatStatus, bool, error) {
	for attempt := 1; ; attempt++ {
		fromStatus, fromDeadline := h.Status, h.NextDeadlineAt
		status, alertState, ok := compute(h)
		if !ok {
			return h, fromStatus, false, nil
		}
		won, err := s.store.TransitionHeartbeatState(ctx, h.ID, fromStatus, fromDeadline, status, alertState,
			h.LastPingAt, h.NextDeadlineAt, h.CurrentRunStartedAt,
			h.LastExitCode, h.LastDurationMs,
			h.ConsecutiveFailures, h.ConsecutiveSuccesses)
		if err != nil {
			return h, fromStatus, false, fmt.Errorf("update heartbeat state: %w", err)
		}
		if won {
			return h, fromStatus, true, nil
		}
		if attempt == maxStateAttempts {
			return h, fromStatus, false, fmt.Errorf("update heartbeat state: %w", ErrStateConflict)
		}
		fresh, err := s.store.GetHeartbeatByID(ctx, h.ID)
		if err != nil {
			return h, fromStatus, false, err
		}
		if fresh == nil {
			return h, fromStatus, false, ErrHeartbeatNotFound
		}
		h = fresh
	}
}

func pingReceivedPayload(h *Heartbeat, pingType PingType, status HeartbeatStatus) map[string]interface{} {
	p := map[string]interface{}{
		"heartbeat_id": h.ID,
		"ping_type":    string(pingType),
		"status":       string(status),
	}
	if h.LastPingAt != nil {
		p["last_ping_at"] = h.LastPingAt
	}
	if h.NextDeadlineAt != nil {
		p["next_deadline_at"] = h.NextDeadlineAt
	}
	if h.LastDurationMs != nil {
		p["last_duration_ms"] = h.LastDurationMs
	}
	if h.LastExitCode != nil {
		p["last_exit_code"] = h.LastExitCode
	}
	return p
}

// --- Pause / Resume ---

func (s *Service) PauseHeartbeat(ctx context.Context, id string) (*Heartbeat, error) {
	h, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}
	if h.Status == StatusPaused {
		return nil, fmt.Errorf("%w: heartbeat is already paused", ErrInvalidInput)
	}

	if err := s.store.PauseHeartbeat(ctx, id, time.Now()); err != nil {
		return nil, err
	}

	s.logger.Info("heartbeat: paused", "id", id)

	s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
		"heartbeat_id": id,
		"old_status":   string(h.Status),
		"new_status":   string(StatusPaused),
	})

	return s.store.GetHeartbeatByID(ctx, id)
}

func (s *Service) ResumeHeartbeat(ctx context.Context, id string) (*Heartbeat, error) {
	h, err := s.store.GetHeartbeatByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return nil, ErrHeartbeatNotFound
	}

	if h.Status != StatusPaused {
		return nil, fmt.Errorf("%w: heartbeat is not paused", ErrInvalidInput)
	}

	now := time.Now()
	deadline := now.Add(time.Duration(h.IntervalSeconds+h.GraceSeconds) * time.Second)
	if err := s.store.ResumeHeartbeat(ctx, id, now, deadline); err != nil {
		return nil, err
	}

	s.logger.Info("heartbeat: resumed", "id", id)

	s.emitEvent(event.HeartbeatStatusChanged, map[string]interface{}{
		"heartbeat_id": id,
		"old_status":   string(StatusPaused),
		"new_status":   string(StatusUp),
	})

	return s.store.GetHeartbeatByID(ctx, id)
}

// endPause closes the pause of a heartbeat that a ping has just put back to monitoring.
func (s *Service) endPause(ctx context.Context, id string, previous HeartbeatStatus, at time.Time) {
	if previous != StatusPaused {
		return
	}
	if err := s.store.EndPause(ctx, id, at); err != nil {
		s.logger.Error("close heartbeat pause", "heartbeat_id", id, "error", err)
	}
}

// --- Pings & Executions listing ---

func (s *Service) ListPings(ctx context.Context, heartbeatID string, opts ListPingsOpts) ([]*HeartbeatPing, int, error) {
	return s.store.ListPings(ctx, heartbeatID, opts)
}

func (s *Service) ListExecutions(ctx context.Context, heartbeatID string, opts ListExecutionsOpts) ([]*HeartbeatExecution, int, error) {
	return s.store.ListExecutions(ctx, heartbeatID, opts)
}

// --- Helpers ---

func (s *Service) emitEvent(eventType string, data interface{}) {
	if s.onEvent != nil {
		s.onEvent(eventType, data)
	}
}

func (s *Service) filterPayload(payload *string) *string {
	if payload == nil {
		return nil
	}
	if !s.licenseChecker.CanStorePayload() {
		return nil
	}
	p := *payload
	if len(p) > MaxPayloadBytes {
		p = p[:MaxPayloadBytes]
	}
	return &p
}

func validateCreateInput(input CreateHeartbeatInput) error {
	if len(input.Name) == 0 || len(input.Name) > MaxNameLength {
		return fmt.Errorf("name must be 1-%d characters", MaxNameLength)
	}
	if input.IntervalSeconds < MinIntervalSeconds || input.IntervalSeconds > MaxIntervalSeconds {
		return fmt.Errorf("interval must be %d-%d seconds", MinIntervalSeconds, MaxIntervalSeconds)
	}
	if input.GraceSeconds < 0 || input.GraceSeconds > input.IntervalSeconds {
		return fmt.Errorf("grace must be 0-%d seconds", input.IntervalSeconds)
	}
	return nil
}

// RotatePingToken gives a heartbeat a new ping token and returns the updated heartbeat.
func (s *Service) RotatePingToken(ctx context.Context, id string) (*Heartbeat, error) {
	if err := s.store.RotatePingToken(ctx, id, uuid.New().String()); err != nil {
		return nil, fmt.Errorf("rotate ping token: %w", err)
	}
	return s.store.GetHeartbeatByID(ctx, id)
}
