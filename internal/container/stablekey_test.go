// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kolapsis/maintenant/internal/uid"
)

func TestStableEntityKey(t *testing.T) {
	local := uid.LocalAgent
	remote := uid.New()

	tests := []struct {
		name string
		c    Container
		want string
	}{
		{
			name: "compose service is keyed by project and service, not the docker sha",
			c: Container{
				ID: "derived-from-sha", ExternalID: "sha-abc", AgentID: local,
				Name: "myproj-traefik-1", RuntimeType: "docker",
				OrchestrationGroup: "myproj", OrchestrationUnit: "traefik",
			},
			want: "compose:myproj/traefik",
		},
		{
			name: "swarm task is keyed by service and slot",
			c: Container{
				ID: "derived-from-task", AgentID: local,
				Name: "mystack_traefik.1.abc", RuntimeType: "docker",
				ControllerKind: ControllerSwarmService, SwarmServiceName: "mystack_traefik", SwarmTaskSlot: 1,
			},
			want: "swarm:mystack_traefik.1",
		},
		{
			name: "global swarm task has no slot",
			c: Container{
				ID: "derived-from-task", AgentID: local,
				ControllerKind: ControllerSwarmService, SwarmServiceName: "mystack_traefik",
			},
			want: "swarm:mystack_traefik",
		},
		{
			name: "k8s workload is keyed by its stable workload id",
			c: Container{
				ID: "derived", AgentID: local,
				ExternalID: "default/Deployment/traefik", Name: "traefik", RuntimeType: "kubernetes",
				ControllerKind: "Deployment", Namespace: "default",
			},
			want: "k8s-workload:default/Deployment/traefik",
		},
		{
			name: "bare k8s pod falls back to namespace/name",
			c: Container{
				ID: "derived", AgentID: local,
				ExternalID: "default/traefik-7d9c-abcde", Name: "traefik-7d9c-abcde", RuntimeType: "kubernetes",
				Namespace: "default",
			},
			want: "k8s-pod:default/traefik-7d9c-abcde",
		},
		{
			name: "plain docker container is keyed by name",
			c: Container{
				ID: "derived-from-sha", ExternalID: "sha-xyz", AgentID: local,
				Name: "traefik", RuntimeType: "docker",
			},
			want: "docker:traefik",
		},
		{
			name: "remote agent appends its id so two hosts never share a key",
			c: Container{
				ID: "derived", AgentID: remote,
				Name: "myproj-traefik-1", RuntimeType: "docker",
				OrchestrationGroup: "myproj", OrchestrationUnit: "traefik",
			},
			want: "compose:myproj/traefik@" + remote,
		},
		{
			name: "unnamed container falls back to its id",
			c:    Container{ID: "some-id", AgentID: local, RuntimeType: "docker"},
			want: "container:some-id",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.c.StableEntityKey())
		})
	}
}

func TestStableEntityKeySurvivesRecreate(t *testing.T) {
	before := Container{
		ExternalID: "sha-old", AgentID: uid.LocalAgent,
		Name: "myproj-traefik-1", RuntimeType: "docker",
		OrchestrationGroup: "myproj", OrchestrationUnit: "traefik",
	}
	after := before
	after.ExternalID = "sha-new" // docker compose up --force-recreate
	after.ID = "derived-from-sha-new"
	assert.Equal(t, before.StableEntityKey(), after.StableEntityKey())
}
