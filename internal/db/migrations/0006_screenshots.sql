-- A picture of each project's front page, and the attempts to take one.
CREATE TABLE app_screenshots (
  app_id     uuid PRIMARY KEY REFERENCES apps ON DELETE CASCADE,
  version_id uuid NOT NULL REFERENCES deployments ON DELETE CASCADE,  -- last tried
  attempts   integer NOT NULL DEFAULT 1,
  tried_at   timestamptz NOT NULL DEFAULT now(),
  done       boolean NOT NULL DEFAULT false,
  image      bytea,                         -- JPEG; NULL if there is no page to show
  taken_at   timestamptz
);
