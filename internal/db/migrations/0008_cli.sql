-- The harbour command signs in with a session of its own kind: not usable in a
-- browser, and ending only when it has not been used for a while.
ALTER TABLE sessions ADD COLUMN cli boolean NOT NULL DEFAULT false;

-- Sign-ins approved in the dashboard, waiting for the command to collect them.
CREATE TABLE cli_logins (
  challenge  bytea PRIMARY KEY CHECK (octet_length(challenge) = 32),  -- SHA-256 of the command's secret
  user_id    uuid NOT NULL REFERENCES users ON DELETE CASCADE,
  name       text NOT NULL,                 -- of the computer, as it says itself
  expires_at timestamptz NOT NULL
);
