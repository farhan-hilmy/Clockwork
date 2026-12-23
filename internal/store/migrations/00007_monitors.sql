-- +goose Up
-- Monitors watch jobs that run outside Clockwork (AI scheduled tasks, cron on
-- other machines). The job checks in; Clockwork alerts when a check-in is
-- missing or reports a failure.
CREATE TABLE monitors (
    id                  text PRIMARY KEY,
    application_id      text NOT NULL REFERENCES applications (id) ON DELETE CASCADE,
    name                text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    description         text NOT NULL DEFAULT '',
    -- Either cron (with timezone) or interval_seconds describes when the job runs.
    cron                text,
    timezone            text NOT NULL DEFAULT 'UTC',
    interval_seconds    integer,
    grace_seconds       integer NOT NULL,
    max_runtime_seconds integer NOT NULL,
    enabled             boolean NOT NULL DEFAULT true,
    state               text NOT NULL CHECK (state IN ('new', 'up', 'running', 'late', 'failed')),
    token_hash          bytea NOT NULL UNIQUE, -- SHA-256 of the secret check-in token
    token_prefix        text NOT NULL,
    last_check_in_at    timestamptz,
    last_kind           text,
    last_message        text,
    last_started_at     timestamptz, -- the open "start", to measure the run's duration
    deadline_at         timestamptz NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    CHECK ((cron IS NULL) <> (interval_seconds IS NULL))
);
CREATE INDEX monitors_app_idx ON monitors (application_id, id DESC);
-- The sweep looks only at monitors that can still become late.
CREATE INDEX monitors_deadline_idx ON monitors (deadline_at)
    WHERE enabled AND state IN ('new', 'up', 'running', 'failed');

CREATE TABLE check_ins (
    id          text PRIMARY KEY,
    monitor_id  text NOT NULL REFERENCES monitors (id) ON DELETE CASCADE,
    kind        text NOT NULL CHECK (kind IN ('start', 'success', 'fail')),
    message     text NOT NULL DEFAULT '',
    duration_ms bigint,
    source      text NOT NULL CHECK (source IN ('url', 'api')),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX check_ins_monitor_idx ON check_ins (monitor_id, id DESC);
CREATE INDEX check_ins_retention_idx ON check_ins (created_at);

-- +goose Down
DROP TABLE check_ins;
DROP TABLE monitors;
