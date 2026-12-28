// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package alert_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kolapsis/maintenant/internal/alert"
)

func containerSecurityEvent(entityID, entityKey string) alert.Event {
	return alert.Event{
		Source:     alert.SourceSecurity,
		AlertType:  alert.AlertTypeDangerousConfig,
		Severity:   alert.SeverityWarning,
		Message:    "Port 443/tcp is bound to 0.0.0.0",
		EntityType: "container",
		EntityID:   entityID,
		EntityName: "myproj-traefik-1",
		EntityKey:  entityKey,
		Timestamp:  time.Now(),
	}
}

// A silence rule keyed by the stable entity key must keep covering the alert
// after the container is recreated with a new Docker SHA (new entity id), which
// is what docker compose up --force-recreate produces.
func TestSilenceByEntityKey_SurvivesContainerRecreation(t *testing.T) {
	f := newSilenceFixture(t)
	f.silence(t, alert.SilenceRule{
		Source:     alert.SourceSecurity,
		EntityType: "container",
		EntityKey:  "compose:myproj/traefik",
	})
	f.start(fastRecheck)

	// Original container (sha-old) fires.
	f.send(containerSecurityEvent("sha-old", "compose:myproj/traefik"))
	f.barrier(t)
	held := f.oneRow(t, "sha-old")
	assert.Equal(t, "compose:myproj/traefik", held.EntityKey, "the stable key must be persisted on the alert")
	assert.Zero(t, f.deliveries(t, held.ID), "nothing may be notified during the silence")

	// The compose stack is recreated: new SHA, same compose project/service.
	f.send(containerSecurityEvent("sha-new", "compose:myproj/traefik"))
	f.barrier(t)
	recreated := f.oneRow(t, "sha-new")
	assert.Zero(t, f.deliveries(t, recreated.ID), "the recreated container must stay silenced by the same rule")
	assert.Equal(t, alert.StatusSilenced, f.status(t, recreated.ID))
}

func (f *silenceFixture) oneRow(t *testing.T, entityID string) *alert.Alert {
	t.Helper()
	rows := f.rows(t, alert.SourceSecurity, entityID)
	require.Len(t, rows, 1, "the alert must be stored once")
	require.Equal(t, alert.StatusSilenced, rows[0].Status)
	return rows[0]
}

// An event whose stable key differs from the rule's must not be silenced.
func TestSilenceByEntityKey_DifferentKeyStaysActive(t *testing.T) {
	f := newSilenceFixture(t)
	f.silence(t, alert.SilenceRule{
		Source:     alert.SourceSecurity,
		EntityType: "container",
		EntityKey:  "compose:myproj/traefik",
	})
	f.start(fastRecheck)

	f.send(containerSecurityEvent("sha-other", "compose:myproj/other"))
	f.barrier(t)

	rows := f.rows(t, alert.SourceSecurity, "sha-other")
	require.Len(t, rows, 1)
	assert.Equal(t, alert.StatusActive, rows[0].Status, "a different app must not be covered by the traefik rule")
	assert.NotZero(t, f.deliveries(t, rows[0].ID))
}

// A rule carrying both entity_id and entity_key requires both to match, so a
// recreated container (new id) is NOT covered — this documents why the UI sends
// the key instead of the id.
func TestSilenceByEntityKey_EntityIDFilterStillApplies(t *testing.T) {
	f := newSilenceFixture(t)
	id := "sha-old"
	f.silence(t, alert.SilenceRule{
		Source:     alert.SourceSecurity,
		EntityType: "container",
		EntityID:   &id,
		EntityKey:  "compose:myproj/traefik",
	})
	f.start(fastRecheck)

	f.send(containerSecurityEvent("sha-new", "compose:myproj/traefik"))
	f.barrier(t)

	rows := f.rows(t, alert.SourceSecurity, "sha-new")
	require.Len(t, rows, 1)
	assert.Equal(t, alert.StatusActive, rows[0].Status, "entity_id no longer matches after recreation when both filters are set")
}
