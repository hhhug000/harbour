ALTER TABLE apps ADD COLUMN deleting_at timestamptz;

ALTER TABLE deployments
  ADD COLUMN cancel_requested boolean NOT NULL DEFAULT false,
  -- Set once a rollout has failed: the status it ends with after cleaning up.
  ADD COLUMN outcome text CHECK (outcome IN ('failed','rolled_back','cancelled'));

CREATE INDEX ON app_instances (app_id, node_id);
CREATE INDEX ON app_nodes (node_id);
