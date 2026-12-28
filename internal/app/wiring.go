// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"time"

	"github.com/kolapsis/maintenant/internal/alert"
	v1 "github.com/kolapsis/maintenant/internal/api/v1"
	"github.com/kolapsis/maintenant/internal/certificate"
	"github.com/kolapsis/maintenant/internal/container"
	"github.com/kolapsis/maintenant/internal/endpoint"
	"github.com/kolapsis/maintenant/internal/event"
	"github.com/kolapsis/maintenant/internal/extension"
	"github.com/kolapsis/maintenant/internal/heartbeat"
	"github.com/kolapsis/maintenant/internal/redact"
	"github.com/kolapsis/maintenant/internal/security"
	"github.com/kolapsis/maintenant/internal/uid"
	"github.com/kolapsis/maintenant/internal/update"
)

const restartLoopAlertType = "restart_loop"

// heartbeatAlertEvents builds the alert events for a heartbeat callback. A recovery
// clears both failure keys (the engine ignores the one not active). Caller sets Timestamp.
func heartbeatAlertEvents(h *heartbeat.Heartbeat, alertType string, details map[string]any) []alert.Event {
	build := func(t string, isRecover bool, severity, message string) alert.Event {
		return alert.Event{
			Source:     alert.SourceHeartbeat,
			AlertType:  t,
			Severity:   severity,
			IsRecover:  isRecover,
			Message:    message,
			EntityType: "heartbeat",
			EntityID:   h.ID,
			EntityName: h.Name,
			AgentID:    h.AgentID,
			Details:    details,
		}
	}

	if alertType == "recovery" {
		msg := fmt.Sprintf("Heartbeat '%s' recovered", h.Name)
		return []alert.Event{
			build(heartbeat.AlertTypeDeadlineMissed, true, alert.SeverityInfo, msg),
			build(heartbeat.AlertTypeExitCodeFailure, true, alert.SeverityInfo, msg),
		}
	}

	hbAlertType := heartbeat.AlertTypeDeadlineMissed
	if t, ok := details["alert_type"].(string); ok {
		hbAlertType = t
	}
	msg := fmt.Sprintf("Heartbeat '%s' missed deadline", h.Name)
	if hbAlertType == heartbeat.AlertTypeExitCodeFailure {
		msg = fmt.Sprintf("Heartbeat '%s' failed with exit code %v", h.Name, details["exit_code"])
	}
	return []alert.Event{build(hbAlertType, false, alert.SeverityCritical, msg)}
}

// certificateRecoveryEvent resolves the certificate alert whose type the recovery names. Caller sets Timestamp.
func certificateRecoveryEvent(m map[string]any) alert.Event {
	alertType := toString(m["previous_alert_type"])
	host := toString(m["hostname"])
	msg := fmt.Sprintf("Certificate renewed for %s", host)
	switch alertType {
	case certificate.AlertTypeChainInvalid:
		msg = fmt.Sprintf("Certificate chain for %s verifies again", host)
	case certificate.AlertTypeHostnameMismatch:
		msg = fmt.Sprintf("Certificate for %s matches its hostname again", host)
	case certificate.AlertTypeOCSPRevoked:
		msg = fmt.Sprintf("Certificate for %s is no longer reported revoked", host)
	}
	return alert.Event{
		Source:     alert.SourceCertificate,
		AlertType:  alertType,
		Severity:   alert.SeverityInfo,
		IsRecover:  true,
		Message:    msg,
		EntityType: "certificate",
		EntityID:   toString(m["monitor_id"]),
		EntityName: host,
		AgentID:    agentIDOf(m),
		Details:    m,
	}
}

// wireAlertCallbacks wires all service event callbacks for SSE broadcasting,
// alert event forwarding, and status page integration.
func (a *App) wireAlertCallbacks(alertDetector *alert.EndpointAlertDetector) {
	if a.downDetector != nil {
		a.downDetector.SetEmitter(a.emitAlert)
		a.downDetector.SetSilenced(a.alertEngine.SilencedAlerts)
	}
	a.wireContainerEvents()
	a.wireEndpointEvents(alertDetector)
	a.wireHeartbeatEvents()
	a.wireCertificateEvents()
	a.wireResourceEvents()
	a.wireSecurityEvents()
}

func (a *App) wireContainerEvents() {
	ctx := context.Background()
	a.containerSvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})

		if eventType == "container.state_changed" || eventType == "container.health_changed" {
			if m, ok := data.(map[string]any); ok {
				a.statusSvc.NotifyMonitorChanged(ctx, "container", toString(m["id"]))
			}
		}

		switch eventType {
		case "container.restart_alert":
			if ra, ok := data.(*alert.RestartAlert); ok && ra != nil {
				a.emitAlert(restartAlertEvent(ra))
			}
		case "container.restart_recovery":
			if m, ok := data.(map[string]any); ok {
				evt := restartRecoveryEvent(m)
				evt.Timestamp = time.Now()
				a.emitAlert(evt)
			}
		case "container.archived":
			if m, ok := data.(map[string]any); ok {
				cid := toString(m["id"])
				a.alertEngine.ResolveByEntity(ctx, "container", cid)
				if err := a.statusCompStore.RemoveDanglingMonitorRefs(ctx, "container", cid); err != nil {
					a.logger.Error("failed to remove dangling container refs from status components", "container_id", cid, "error", err)
				}
			}
		case "container.health_changed":
			if m, ok := data.(map[string]any); ok {
				if evt, raised := containerHealthEvent(m); raised {
					evt.Timestamp = time.Now()
					a.emitAlert(evt)
				}
			}
		}
	})
}

func restartAlertEvent(ra *alert.RestartAlert) alert.Event {
	severity := alert.SeverityWarning
	if ra.RestartCount >= ra.Threshold*alert.CriticalRestartMultiplier {
		severity = alert.SeverityCritical
	}
	return alert.Event{
		Source:     alert.SourceContainer,
		AlertType:  restartLoopAlertType,
		Severity:   severity,
		Message:    fmt.Sprintf("Container %s exceeded restart threshold (%d/%d)", ra.ContainerName, ra.RestartCount, ra.Threshold),
		EntityType: "container",
		EntityID:   ra.ContainerID,
		EntityName: ra.ContainerName,
		AgentID:    ra.AgentID,
		Details: map[string]any{
			"restart_count": ra.RestartCount,
			"threshold":     ra.Threshold,
		},
		Timestamp: ra.Timestamp,
	}
}

// restartRecoveryEvent resolves a container's restart_loop alert. Caller sets Timestamp.
func restartRecoveryEvent(m map[string]any) alert.Event {
	msg := fmt.Sprintf("Container %s restart rate returned to normal", toString(m["container_name"]))
	if state, _ := m["state"].(container.ContainerState); state == container.StateCompleted {
		msg = fmt.Sprintf("Container %s stopped cleanly, it no longer restarts", toString(m["container_name"]))
	}
	return alert.Event{
		Source:     alert.SourceContainer,
		AlertType:  restartLoopAlertType,
		Severity:   alert.SeverityInfo,
		IsRecover:  true,
		Message:    msg,
		EntityType: "container",
		EntityID:   toString(m["container_id"]),
		EntityName: toString(m["container_name"]),
		AgentID:    agentIDOf(m),
	}
}

// containerHealthEvent builds the alert of a change to unhealthy, or the recovery of a change to healthy or of an unhealthy container that stopped, false for any other change. Caller sets Timestamp.
func containerHealthEvent(m map[string]any) (alert.Event, bool) {
	prev, _ := m["previous_health"].(*container.HealthStatus)
	newH, _ := m["health_status"].(container.HealthStatus)
	evt := alert.Event{
		Source:     alert.SourceContainer,
		AlertType:  "health_unhealthy",
		EntityType: "container",
		EntityID:   toString(m["id"]),
		EntityName: toString(m["container_name"]),
		AgentID:    agentIDOf(m),
		Details:    m,
	}
	switch {
	case newH == container.HealthUnhealthy && (prev == nil || *prev != container.HealthUnhealthy):
		evt.Severity = alert.SeverityWarning
		evt.Message = "Container became unhealthy"
	case newH == container.HealthHealthy:
		evt.Severity = alert.SeverityInfo
		evt.IsRecover = true
		evt.Message = "Container recovered to healthy"
	case newH == "" && prev != nil && *prev == container.HealthUnhealthy:
		evt.Severity = alert.SeverityInfo
		evt.IsRecover = true
		evt.Message = "Container stopped, its health check no longer runs"
	default:
		return evt, false
	}
	return evt, true
}

func (a *App) wireEndpointEvents(alertDetector *alert.EndpointAlertDetector) {
	ctx := context.Background()

	// Endpoint events: the alerts they announce are raised by the alert callback below.
	a.endpointSvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
		if m, ok := data.(map[string]any); ok && eventType == event.EndpointStatusChanged {
			a.statusSvc.NotifyMonitorChanged(ctx, "endpoint", toString(m["endpoint_id"]))
		}
		if eventType == event.EndpointDiscovered || eventType == event.EndpointLimitChanged {
			a.applyCertLimit(ctx)
		}
	})

	a.endpointSvc.SetAlertCallback(func(ep *endpoint.Endpoint, result endpoint.CheckResult) (string, any) {
		if evt, raised := endpointTrustEvent(ep, result); raised {
			a.emitAlert(evt)
		}

		al := alertDetector.EvaluateCheckResult(ep, result)
		if al == nil {
			return "", nil
		}
		evt, sseType, sseData := endpointThresholdAlert(ep, al)
		a.emitAlert(evt)
		return sseType, sseData
	})

	// Endpoint removal → alert, certificate monitor and status component cleanup.
	a.endpointSvc.SetEndpointRemovedCallback(func(callCtx context.Context, endpointID string) {
		a.alertEngine.ResolveByEntity(callCtx, "endpoint", endpointID)
		a.certSvc.DeleteByEndpointID(callCtx, endpointID)
		if err := a.statusCompStore.RemoveDanglingMonitorRefs(callCtx, "endpoint", endpointID); err != nil {
			a.logger.Error("failed to remove dangling endpoint refs from status components", "endpoint_id", endpointID, "error", err)
		}
		a.applyCertLimit(callCtx)
	})
}

// monitoredHTTPSTargets lists the targets of the monitored HTTPS endpoints, whose certificates the cap does not count.
func (a *App) monitoredHTTPSTargets(ctx context.Context) ([]string, error) {
	eps, err := a.endpointSvc.ListEndpoints(ctx, endpoint.ListEndpointsOpts{EndpointType: string(endpoint.TypeHTTP)})
	if err != nil {
		return nil, err
	}
	var targets []string
	for _, ep := range eps {
		if !ep.Limited && certificate.IsHTTPS(ep.Target) {
			targets = append(targets, ep.Target)
		}
	}
	return targets, nil
}

func (a *App) applyCertLimit(ctx context.Context) {
	if err := a.certSvc.ApplyLimit(ctx); err != nil {
		a.logger.Error("certificate: apply limit after an endpoint change", "error", err)
	}
}

// endpointTrustEvent raises or clears the certificate_untrusted alert of a check, false when the check does neither.
func endpointTrustEvent(ep *endpoint.Endpoint, result endpoint.CheckResult) (alert.Event, bool) {
	epName := ep.ContainerName
	if epName == "" {
		epName = ep.Name
	}

	// Certificate trust is independent of the failure thresholds: a degraded
	// host is answering, so it never trips them. Raise it as its own warning
	// and clear it once the chain verifies. Both directions are idempotent —
	// the engine dedups the alert and ignores a recovery with nothing active.
	evt := alert.Event{
		Source:     alert.SourceEndpoint,
		AlertType:  "certificate_untrusted",
		EntityType: "endpoint",
		EntityID:   ep.ID,
		EntityName: epName,
		AgentID:    ep.AgentID,
		Timestamp:  result.Timestamp,
	}
	switch {
	case result.Degraded:
		evt.Severity = alert.SeverityWarning
		evt.Message = fmt.Sprintf("Endpoint %s is reachable but its certificate is not trusted: %s", redact.URL(ep.Target), redact.Text(result.DegradedReason))
		evt.Details = map[string]any{
			"target": redact.URL(ep.Target),
			"reason": redact.Text(result.DegradedReason),
		}
	case result.Success:
		evt.Severity = alert.SeverityInfo
		evt.IsRecover = true
		evt.Message = fmt.Sprintf("Endpoint %s now presents a trusted certificate", redact.URL(ep.Target))
	default:
		return evt, false
	}
	return evt, true
}

// endpointThresholdAlert builds the consecutive_failure alert of a crossed threshold and the SSE event announcing it.
func endpointThresholdAlert(ep *endpoint.Endpoint, al *alert.EndpointAlert) (alert.Event, string, map[string]any) {
	entityName := al.ContainerName
	if entityName == "" {
		entityName = ep.Name
	}
	target, lastError := redact.URL(al.Target), redact.Text(al.LastError)
	if al.Type == "alert" {
		evt := alert.Event{
			Source:     alert.SourceEndpoint,
			AlertType:  "consecutive_failure",
			Severity:   alert.SeverityCritical,
			Message:    fmt.Sprintf("Endpoint %s failed %d consecutive checks", target, al.Failures),
			EntityType: "endpoint",
			EntityID:   al.EndpointID,
			EntityName: entityName,
			AgentID:    ep.AgentID,
			Details: map[string]any{
				"target":     target,
				"failures":   al.Failures,
				"threshold":  al.Threshold,
				"last_error": lastError,
			},
			Timestamp: al.Timestamp,
		}
		return evt, "endpoint.alert", map[string]any{
			"endpoint_id":          al.EndpointID,
			"container_name":       al.ContainerName,
			"target":               target,
			"consecutive_failures": al.Failures,
			"threshold":            al.Threshold,
			"last_error":           lastError,
			"timestamp":            al.Timestamp,
		}
	}
	evt := alert.Event{
		Source:     alert.SourceEndpoint,
		AlertType:  "consecutive_failure",
		Severity:   alert.SeverityInfo,
		IsRecover:  true,
		Message:    fmt.Sprintf("Endpoint %s recovered after %d consecutive successes", target, al.Successes),
		EntityType: "endpoint",
		EntityID:   al.EndpointID,
		EntityName: entityName,
		AgentID:    ep.AgentID,
		Details: map[string]any{
			"target":    target,
			"successes": al.Successes,
			"threshold": al.Threshold,
		},
		Timestamp: al.Timestamp,
	}
	return evt, "endpoint.recovery", map[string]any{
		"endpoint_id":           al.EndpointID,
		"container_name":        al.ContainerName,
		"target":                target,
		"consecutive_successes": al.Successes,
		"threshold":             al.Threshold,
		"timestamp":             al.Timestamp,
	}
}

func (a *App) wireHeartbeatEvents() {
	ctx := context.Background()

	a.heartbeatSvc.SetAlertCallback(func(h *heartbeat.Heartbeat, alertType string, details map[string]any) {
		a.statusSvc.NotifyMonitorChanged(ctx, "heartbeat", h.ID)
		for _, evt := range heartbeatAlertEvents(h, alertType, details) {
			evt.Timestamp = time.Now()
			a.emitAlert(evt)
		}
	})

	a.heartbeatSvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
		m, ok := data.(map[string]any)
		if !ok {
			return
		}
		switch eventType {
		case event.HeartbeatDeleted:
			hid := toString(m["heartbeat_id"])
			a.alertEngine.ResolveByEntity(ctx, "heartbeat", hid)
			if err := a.statusCompStore.RemoveDanglingMonitorRefs(ctx, "heartbeat", hid); err != nil {
				a.logger.Error("failed to remove dangling heartbeat refs from status components", "heartbeat_id", hid, "error", err)
			}
		case event.HeartbeatStatusChanged:
			// Pausing takes the heartbeat out of monitoring: clear its active alerts.
			if newStatus, _ := m["new_status"].(string); newStatus == string(heartbeat.StatusPaused) {
				a.alertEngine.ResolveByEntity(ctx, "heartbeat", toString(m["heartbeat_id"]))
			}
		}
	})
}

func (a *App) wireCertificateEvents() {
	ctx := context.Background()
	a.certSvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
		m, ok := data.(map[string]any)
		if !ok {
			return
		}

		if eventType == "certificate.alert" || eventType == "certificate.recovery" {
			a.statusSvc.NotifyMonitorChanged(ctx, "certificate", toString(m["monitor_id"]))
		}

		if eventType == event.CertificateDeleted || (eventType == event.CertificateLimitChanged && m["limited"] == true) {
			certID := toString(m["monitor_id"])
			a.alertEngine.ResolveByEntity(ctx, "certificate", certID)
			if err := a.statusCompStore.RemoveDanglingMonitorRefs(ctx, "certificate", certID); err != nil {
				a.logger.Error("failed to remove dangling certificate refs from status components", "certificate_id", certID, "error", err)
			}
		}

		var evt alert.Event
		switch eventType {
		case "certificate.alert":
			evt = certificateAlertEvent(m)
		case "certificate.recovery":
			evt = certificateRecoveryEvent(m)
		default:
			return
		}
		evt.Timestamp = time.Now()
		a.emitAlert(evt)
	})
}

// certificateAlertEvent raises the certificate alert the event names, critical unless it carries a severity. Caller sets Timestamp.
func certificateAlertEvent(m map[string]any) alert.Event {
	certAlertType, _ := m["alert_type"].(string)
	severity := alert.SeverityCritical
	if s, ok := m["severity"].(string); ok && s != "" {
		severity = s
	}
	msg := fmt.Sprintf("Certificate alert (%s) for %v:%v", certAlertType, m["hostname"], m["port"])
	_, reminder := m["threshold_days"]
	if days, ok := m["days_remaining"].(int); ok && reminder {
		left := fmt.Sprintf("%d days", days)
		switch {
		case days < 1:
			left = "less than a day"
		case days == 1:
			left = "1 day"
		}
		msg = fmt.Sprintf("Certificate for %v:%v expires in %s", m["hostname"], m["port"], left)
	}
	return alert.Event{
		Source:     alert.SourceCertificate,
		AlertType:  certAlertType,
		Severity:   severity,
		Renotify:   reminder,
		Message:    msg,
		EntityType: "certificate",
		EntityID:   toString(m["monitor_id"]),
		EntityName: toString(m["hostname"]),
		AgentID:    agentIDOf(m),
		Details:    m,
	}
}

func (a *App) wireResourceEvents() {
	a.resourceSvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
		m, ok := data.(map[string]any)
		if !ok {
			return
		}
		switch eventType {
		case "resource.alert":
			resAlertType, _ := m["alert_type"].(string)
			a.emitAlert(alert.Event{
				Source:     alert.SourceResource,
				AlertType:  resAlertType + "_threshold",
				Severity:   alert.SeverityWarning,
				Message:    fmt.Sprintf("Resource %s threshold exceeded for container %v", resAlertType, m["container_name"]),
				EntityType: "container",
				EntityID:   toString(m["container_id"]),
				EntityName: toString(m["container_name"]),
				AgentID:    agentIDOf(m),
				Details:    m,
				Timestamp:  time.Now(),
			})
		case "resource.recovery":
			recoveredType, _ := m["recovered_type"].(string)
			a.emitAlert(alert.Event{
				Source:     alert.SourceResource,
				AlertType:  recoveredType + "_threshold",
				Severity:   alert.SeverityInfo,
				IsRecover:  true,
				Message:    fmt.Sprintf("Resource usage returned to normal for container %v", m["container_name"]),
				EntityType: "container",
				EntityID:   toString(m["container_id"]),
				EntityName: toString(m["container_name"]),
				AgentID:    agentIDOf(m),
				Details:    m,
				Timestamp:  time.Now(),
			})
		}
	})
}

func (a *App) wireSecurityEvents() {
	ctx := context.Background()
	a.securitySvc.SetAlertCallback(func(containerID string, containerName string, insights []security.Insight, isRecover bool) {
		agentID := a.containerAgentID(ctx, containerID)
		if isRecover {
			a.emitAlert(alert.Event{
				Source:     alert.SourceSecurity,
				AlertType:  alert.AlertTypeDangerousConfig,
				Severity:   alert.SeverityInfo,
				IsRecover:  true,
				Message:    fmt.Sprintf("All security issues resolved for container %s", containerName),
				EntityType: "container",
				EntityID:   containerID,
				EntityName: containerName,
				AgentID:    agentID,
				Details:    map[string]any{},
				Timestamp:  time.Now(),
			})
			return
		}
		hs := security.HighestSeverity(insights)
		a.emitAlert(alert.Event{
			Source:     alert.SourceSecurity,
			AlertType:  alert.AlertTypeDangerousConfig,
			Severity:   MapSecuritySeverity(hs),
			Message:    security.FormatAlertMessage(insights),
			EntityType: "container",
			EntityID:   containerID,
			EntityName: containerName,
			AgentID:    agentID,
			Details: map[string]any{
				"insight_count":    fmt.Sprintf("%d", len(insights)),
				"highest_severity": hs,
				"issues":           security.InsightTitles(insights),
			},
			Timestamp: time.Now(),
		})
	})
	a.securitySvc.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
	})
}

// updateDetectedAlert builds the alert event for a freshly detected image
// update. EntityID is the container's canonical store PK (uid.Container) so the
// alert links to the container detail panel — and so each container's update is
// its own alert; without a unique id every update shares the dedup key
// {update,update_available,container,""} and collides, mixing one container's
// message with another's entity. Falls back to the external id if the UID is
// unavailable. Severity follows the risk score. The caller sets Timestamp.
func updateDetectedAlert(m map[string]any, withChangelog bool) alert.Event {
	severity := alert.SeverityInfo
	if rs, ok := m["risk_score"].(int); ok {
		if rs >= 81 {
			severity = alert.SeverityCritical
		} else if rs >= 61 {
			severity = alert.SeverityWarning
		}
	}

	details := map[string]any{
		"image":       m["image"],
		"current_tag": m["current_tag"],
		"latest_tag":  m["latest_tag"],
		"update_type": m["update_type"],
	}
	if v, ok := m["major_tag"]; ok {
		details["major_tag"] = v
	}
	// The changelog capability decides whether the richer fields ride along.
	if withChangelog {
		for _, k := range []string{"update_command", "rollback_command", "changelog_url", "has_breaking_changes"} {
			if v, ok := m[k]; ok {
				details[k] = v
			}
		}
	}

	containerID, _ := m["container_id"].(string)
	containerName, _ := m["container_name"].(string)
	latestTag, _ := m["latest_tag"].(string)
	entityID, _ := m["container_uid"].(string)
	if entityID == "" {
		entityID = containerID
	}
	return alert.Event{
		Source:     "update",
		AlertType:  "update_available",
		Severity:   severity,
		Message:    fmt.Sprintf("Update available for %s: %s", onHost(containerName, m), latestTag),
		EntityType: "container",
		EntityID:   entityID,
		EntityName: containerName,
		AgentID:    agentIDOf(m),
		Details:    details,
	}
}

// updateAlertWanted applies the container's maintenant.update.alert_on label to the severity computed for its update.
func updateAlertWanted(m map[string]any, severity string) bool {
	alertOn, _ := m["alert_on"].(string)
	switch alertOn {
	case update.AlertOnNone:
		return false
	case update.AlertOnCritical:
		return severity == alert.SeverityCritical
	default:
		return true
	}
}

// updateResolvedAlert builds the recovery event when a container's update is no
// longer pending. EntityID uses the same container UID as updateDetectedAlert so
// the right alert is resolved by dedup key. The caller sets Timestamp.
func updateResolvedAlert(m map[string]any) alert.Event {
	containerID, _ := m["container_id"].(string)
	containerName, _ := m["container_name"].(string)
	entityID, _ := m["container_uid"].(string)
	if entityID == "" {
		entityID = containerID
	}
	return alert.Event{
		Source:     "update",
		AlertType:  "update_available",
		Severity:   alert.SeverityInfo,
		IsRecover:  true,
		Message:    fmt.Sprintf("Update no longer required for %s", onHost(containerName, m)),
		EntityType: "container",
		EntityID:   entityID,
		EntityName: containerName,
		AgentID:    agentIDOf(m),
	}
}

// wireUpdateCallback wires the update service event callback.
func (a *App) wireUpdateCallback() {
	ctx := context.Background()

	sendAlert := func(evt alert.Event) {
		evt.Timestamp = time.Now()
		a.emitAlert(evt)
	}

	a.updateSvc.SetEventCallback(func(eventType string, data any) {
		m, ok := data.(map[string]any)
		if id := agentIDOf(m); ok && id != "" && id != uid.LocalAgent {
			m["agent_name"] = a.agentName(ctx, id)
		}
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
		if !ok {
			return
		}

		switch eventType {
		case event.UpdateResolved:
			if name, _ := m["container_name"].(string); name == "" {
				return
			}
			sendAlert(updateResolvedAlert(m))
		case event.UpdateDetected:
			evt := updateDetectedAlert(m, extension.Allows(extension.CapChangelog))
			if updateAlertWanted(m, evt.Severity) {
				sendAlert(evt)
			}
		}
	})
}

// agentName returns the label of an agent, else its hostname, else its id.
func (a *App) agentName(ctx context.Context, agentID string) string {
	if a.agentStore == nil {
		return agentID
	}
	ag, err := a.agentStore.Get(ctx, agentID)
	if err != nil || ag == nil {
		return agentID
	}
	if ag.Label != "" {
		return ag.Label
	}
	if ag.Hostname != "" {
		return ag.Hostname
	}
	return agentID
}

// wirePostureCallbacks wires the security posture scoring callbacks.
func (a *App) wirePostureCallbacks() {
	a.scorer.SetPostureAlertCallback(func(score int, previousScore int, color string, isBreach bool) {
		severity := alert.SeverityWarning
		if score < a.scorer.Threshold()-20 {
			severity = alert.SeverityCritical
		}
		msg := fmt.Sprintf("Infrastructure security score dropped to %d (threshold: %d)", score, a.scorer.Threshold())
		if !isBreach {
			severity = alert.SeverityInfo
			msg = fmt.Sprintf("Infrastructure security score recovered to %d (threshold: %d)", score, a.scorer.Threshold())
		}
		a.emitAlert(alert.Event{
			Source:     alert.SourceSecurity,
			AlertType:  alert.AlertTypePostureThreshold,
			Severity:   severity,
			IsRecover:  !isBreach,
			Message:    msg,
			EntityType: "infrastructure",
			EntityID:   "",
			EntityName: "infrastructure",
			AgentID:    uid.LocalAgent,
			Details: map[string]any{
				"score":          score,
				"previous_score": previousScore,
				"color":          color,
			},
			Timestamp: time.Now(),
		})
	})
	a.scorer.SetPostureEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
	})
}

// wireSwarmCallbacks routes the Swarm manager's events to the SSE broker and
// its alerts to the alert engine.
func (a *App) wireSwarmCallbacks(m *swarmManager) {
	sseBroadcast := func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
	}

	m.events.SetCallback(sseBroadcast)
	m.events.SetReplicaChecker(m.replicaChecker)
	m.events.SetNodeService(m.nodeSvc)

	m.nodeSvc.SetEventCallback(sseBroadcast)
	m.nodeSvc.SetAlertCallback(a.emitLocalRuntimeAlert)
	m.crashLoop.SetEventCallback(sseBroadcast)
	m.crashLoop.SetAlertCallback(a.emitLocalRuntimeAlert)
	m.updateTracker.SetEventCallback(sseBroadcast)
	m.updateTracker.SetAlertCallback(a.emitLocalRuntimeAlert)
	m.replicaChecker.SetEventCallback(sseBroadcast)
	m.replicaChecker.SetAlertCallback(a.emitLocalRuntimeAlert)
}

// wireKubernetesAlerts routes the local cluster's alerts to the alert engine and
// their SSE events to the broker.
func (a *App) wireKubernetesAlerts() {
	a.k8sAlerts.SetAlertCallback(a.emitLocalRuntimeAlert)
	a.k8sAlerts.SetEventCallback(func(eventType string, data any) {
		a.broker.Broadcast(v1.SSEEvent{Type: eventType, Data: data})
	})
}

// agentLifecycleEvent builds the alert event for an agent connection-state
// change. A genuine outage (stream drop or stale liveness past the threshold)
// raises a Warning — the severity is owned by the alert engine and surfaced
// verbatim by every consumer (dashboard, Alerts page). Reconnection and
// intentional removal (revoke/delete) emit a recovery that clears any pending
// alert. The caller sets Timestamp.
func agentLifecycleEvent(agentID, name, reason string, connected bool) alert.Event {
	evt := alert.Event{
		Source:     alert.SourceAgent,
		AlertType:  "disconnected",
		EntityType: "agent",
		EntityID:   agentID,
		EntityName: name,
		AgentID:    agentID,
	}
	switch {
	case connected:
		// Reconnection clears a pending disconnect alert (no-op if none).
		evt.Severity = alert.SeverityInfo
		evt.IsRecover = true
		evt.Message = fmt.Sprintf("Agent %s reconnected", name)
	case reason == "revoked" || reason == "deleted":
		// Intentional removal: clear any pending alert, never raise one.
		evt.Severity = alert.SeverityInfo
		evt.IsRecover = true
		evt.Message = fmt.Sprintf("Agent %s %s", name, reason)
	default:
		// stream_ended (drop) or stale (liveness) → genuine outage.
		evt.Severity = alert.SeverityWarning
		evt.Message = fmt.Sprintf("Agent %s disconnected (%s)", name, reason)
		evt.Details = map[string]any{"agent_id": agentID, "reason": reason}
	}
	return evt
}

// agentRuntimeEvent builds the alert raised while a connected agent reports that its container runtime stopped answering, or its recovery.
func agentRuntimeEvent(agentID, name string, unreachable bool) alert.Event {
	evt := alert.Event{
		Source:     alert.SourceAgent,
		AlertType:  "runtime_unreachable",
		EntityType: "agent",
		EntityID:   agentID,
		EntityName: name,
		AgentID:    agentID,
	}
	if unreachable {
		evt.Severity = alert.SeverityWarning
		evt.Message = fmt.Sprintf("Agent %s is connected but its container runtime stopped answering", name)
		evt.Details = map[string]any{"agent_id": agentID}
		return evt
	}
	evt.Severity = alert.SeverityInfo
	evt.IsRecover = true
	evt.Message = fmt.Sprintf("The container runtime of agent %s answers again", name)
	return evt
}

// agentAlertEvents translates what the session registry tells about an agent into the alert events to emit.
func agentAlertEvents(agentID, name, reason string, connected bool) []alert.Event {
	switch reason {
	case "runtime_unreachable":
		return []alert.Event{agentRuntimeEvent(agentID, name, true)}
	case "runtime_reachable":
		return []alert.Event{agentRuntimeEvent(agentID, name, false)}
	}
	lifecycle := agentLifecycleEvent(agentID, name, reason, connected)
	if connected {
		return []alert.Event{lifecycle}
	}
	gone := agentRuntimeEvent(agentID, name, false)
	gone.Message = lifecycle.Message
	return []alert.Event{lifecycle, gone}
}

// wireAgentLifecycleAlerts raises a Warning alert when a remote agent's stream
// drops unexpectedly (network outage, or stale liveness past the threshold) and
// resolves it when the agent reconnects. Intentional removals (revoke/delete)
// and graceful shutdown never page. The agent UUID is the alert entity id.
func (a *App) wireAgentLifecycleAlerts() {
	if a.agentSessions == nil {
		return
	}
	ctx := context.Background()

	a.agentSessions.SetLifecycleAlertHook(func(agentID, reason string, connected bool) {
		// Suppress the disconnect storm when the whole server is going down.
		if a.shuttingDown.Load() {
			return
		}

		now := time.Now()
		for _, evt := range agentAlertEvents(agentID, a.agentName(ctx, agentID), reason, connected) {
			evt.Timestamp = now
			a.emitAlert(evt)
		}
	})
}

// emitAlert pushes an event into the alert engine and the status page, and drops it once the app has stopped.
func (a *App) emitAlert(evt alert.Event) {
	// Container alerts carry a stable natural key (compose project/service, swarm
	// service, k8s workload, container name) so silence rules can keep matching
	// after the container is recreated with a new Docker SHA. The key is filled
	// centrally here because every container-source event funnels through this.
	if evt.EntityType == "container" && evt.EntityKey == "" && a.containerSvc != nil {
		if c, err := a.containerSvc.GetContainer(context.Background(), evt.EntityID); err == nil && c != nil {
			evt.EntityKey = c.StableEntityKey()
		}
	}
	select {
	case a.alertEngine.EventChannel() <- evt:
	case <-a.stopped:
		return
	}
	a.statusSvc.HandleAlertEvent(context.Background(), evt)
}

// emitLocalRuntimeAlert pushes an alert raised by the server's own Swarm or Kubernetes runtime.
func (a *App) emitLocalRuntimeAlert(evt alert.Event) {
	evt.AgentID = uid.LocalAgent
	a.emitAlert(evt)
}

// containerAgentID returns the agent that runs the container, empty when the container is unknown.
func (a *App) containerAgentID(ctx context.Context, containerID string) string {
	c, err := a.containerSvc.GetContainer(ctx, containerID)
	if err != nil || c == nil {
		return ""
	}
	return c.AgentID
}

// broadcastAgentUpdated republishes an agent over SSE after its identity changed.
func (a *App) broadcastAgentUpdated(ctx context.Context, agentID string) {
	ag, err := a.agentStore.Get(ctx, agentID)
	if err != nil {
		a.logger.Warn("agent.updated not broadcast", "agent_id", agentID, "error", err)
		return
	}
	stale := time.Duration(a.cfg.MultiHost.AgentStaleThresholdSeconds) * time.Second
	state := v1.ConnectionState(a.agentSessions, stale, agentID, ag.LastSeenAt)
	a.broker.Broadcast(v1.SSEEvent{
		Type: event.AgentUpdated,
		Data: v1.AgentPayload(ag, state, nil, a.eolSvc.Current()),
	})
}

// startOSEOL seeds the per-host severities, records the server's own OS and starts the daily pass.
func (a *App) startOSEOL(ctx context.Context) {
	if active, err := a.alertStore.ListActiveAlerts(ctx); err != nil {
		a.logger.Error("seed os end-of-support severities", "error", err)
	} else {
		alerts := make([]alert.Alert, 0, len(active))
		for _, al := range active {
			alerts = append(alerts, *al)
		}
		a.eolSvc.SeedSeverities(alerts)
	}

	a.background.Go(func() {
		if err := a.eolSvc.RefreshLocalOS(ctx); err != nil {
			a.logger.Warn("local os identity not stored", "error", err)
		}
		if err := a.eolSvc.Start(ctx); err != nil {
			a.logger.Error("os end-of-support service stopped", "error", err)
		}
	})
}

func onHost(containerName string, m map[string]any) string {
	if host, _ := m["agent_name"].(string); host != "" {
		return containerName + " on " + host
	}
	return containerName
}

func agentIDOf(m map[string]any) string {
	id, _ := m["agent_id"].(string)
	return id
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprintf("%v", v)
}

// wireLicenseSubscriber reapplies the endpoint and certificate caps and
// propagates edition transitions to the escalation service. Must be called before licenseMgr.Start so the initial transition is
// never missed.
//
// It compares access to alert_escalation before and after rather than the
// editions themselves: of the six directed transitions between three editions,
// four leave escalation untouched (community↔personal, and either of them to
// itself) and only crossing the Pro boundary flips it. Reasoning in capability
// terms means the matrix never has to be enumerated here.
func (a *App) wireLicenseSubscriber(_ context.Context) {
	if a.licenseMgr == nil {
		return
	}
	required := extension.MinEdition(extension.CapAlertEscalation)

	a.licenseMgr.RegisterEditionChangeCallback(func(ctx context.Context, prev, next extension.Edition) {
		if err := a.endpointSvc.ApplyLimit(ctx); err != nil {
			a.logger.ErrorContext(ctx, "endpoint: apply limit on edition change failed", "error", err, "from", prev, "to", next)
		}
		if err := a.certSvc.ApplyLimit(ctx); err != nil {
			a.logger.ErrorContext(ctx, "certificate: apply limit on edition change failed", "error", err, "from", prev, "to", next)
		}
		if a.escalationSvc == nil {
			return
		}
		was, now := prev.AtLeast(required), next.AtLeast(required)
		switch {
		case was && !now:
			if err := a.escalationSvc.OnEditionDowngraded(ctx); err != nil {
				a.logger.ErrorContext(ctx, "escalation: OnEditionDowngraded failed",
					"error", err, "from", prev, "to", next)
			}
		case !was && now:
			if err := a.escalationSvc.OnEditionUpgraded(ctx); err != nil {
				a.logger.ErrorContext(ctx, "escalation: OnEditionUpgraded failed",
					"error", err, "from", prev, "to", next)
			}
		}
	})
}
