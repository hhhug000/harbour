-- Harbour works out how to run a project from its source. An empty Dockerfile,
-- folder, start command or health check path, or port 0, means just that.
ALTER TABLE apps
  ADD COLUMN folder        text NOT NULL DEFAULT '',
  ADD COLUMN start_command text NOT NULL DEFAULT '',
  ALTER COLUMN dockerfile_path SET DEFAULT '',
  ALTER COLUMN container_port SET DEFAULT 0,
  ALTER COLUMN healthcheck_path SET DEFAULT '',
  DROP CONSTRAINT apps_container_port_check,
  DROP CONSTRAINT apps_healthcheck_path_check,
  ADD CONSTRAINT apps_container_port_check CHECK (container_port BETWEEN 0 AND 65535),
  ADD CONSTRAINT apps_healthcheck_path_check CHECK (healthcheck_path = '' OR healthcheck_path LIKE '/%');

-- This was the default, and a Dockerfile in the usual place is still used.
UPDATE apps SET dockerfile_path = '' WHERE dockerfile_path = 'Dockerfile';

ALTER TABLE deployments ADD COLUMN framework text;  -- what the source was detected as
