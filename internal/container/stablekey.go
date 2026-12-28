// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package container

import (
	"fmt"

	"github.com/kolapsis/maintenant/internal/uid"
)

// StableEntityKey returns a natural key that survives a recreation of the
// runtime object. Unlike ID (derived from ExternalID, the Docker SHA / pod
// uid, which changes on every recreate), this key is built from names the
// orchestrator keeps stable:
//
//   - docker compose:  compose:<project>/<service>      (labels com.docker.compose.*)
//   - swarm task:      swarm:<service>.<slot>           (labels com.docker.swarm.*)
//   - kubernetes
//     workload:        k8s-workload:<namespace>/<kind>/<name>  (stable: the controller outlives its pods)
//     bare pod:        k8s-pod:<namespace>/<pod>        (best effort: pod names change on reschedule)
//   - plain docker:    docker:<container name>
//
// A remote agent's id is appended (@<agent_id>) so the same compose service
// running on two hosts never shares a key; the local agent needs no suffix.
// The key feeds alert.EntityKey, which silence rules can match instead of the
// volatile entity_id.
func (c *Container) StableEntityKey() string {
	var key string
	switch {
	case c.RuntimeType == "kubernetes" && c.ControllerKind != "":
		key = "k8s-workload:" + c.ExternalID
	case c.RuntimeType == "kubernetes":
		key = "k8s-pod:" + c.Namespace + "/" + c.Name
	case c.ControllerKind == ControllerSwarmService && c.SwarmServiceName != "":
		if c.SwarmTaskSlot > 0 {
			key = fmt.Sprintf("swarm:%s.%d", c.SwarmServiceName, c.SwarmTaskSlot)
		} else {
			key = "swarm:" + c.SwarmServiceName
		}
	case c.RuntimeType == "docker" && c.OrchestrationGroup != "" && c.OrchestrationUnit != "":
		key = "compose:" + c.OrchestrationGroup + "/" + c.OrchestrationUnit
	case c.Name != "":
		key = "docker:" + c.Name
	default:
		key = "container:" + c.ID
	}
	if agent := uid.Agent(c.AgentID); agent != uid.LocalAgent {
		key += "@" + agent
	}
	return key
}
