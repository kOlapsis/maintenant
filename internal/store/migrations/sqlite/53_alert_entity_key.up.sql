-- entity_key: stable natural key of the alert's entity (compose project/service,
-- swarm service, k8s workload, container name), so silence rules can target the
-- same app across container recreations.
ALTER TABLE alerts ADD COLUMN entity_key TEXT NOT NULL DEFAULT '';
ALTER TABLE silence_rules ADD COLUMN entity_key TEXT;
