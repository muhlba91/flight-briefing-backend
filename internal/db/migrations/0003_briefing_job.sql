-- +goose Up
CREATE TABLE app.briefing_job (
    id uuid PRIMARY KEY,
    flight_id uuid NOT NULL REFERENCES app.flight(id) ON DELETE CASCADE,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    trigger text NOT NULL CHECK (trigger IN ('create', 'refresh', 'edit')),
    state text NOT NULL CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'canceled', 'expired')),
    attempt integer NOT NULL DEFAULT 0 CHECK (attempt >= 0),
    claimed_by text,
    lease_until timestamptz,
    progress jsonb NOT NULL DEFAULT '{}'::jsonb,
    error_code text CHECK (error_code IS NULL OR error_code IN (
        'aerodrome_not_found', 'inputs_changed', 'internal_error', 'lease_expired', 'worker_shutdown'
    )),
    cancel_reason text CHECK (cancel_reason IS NULL OR cancel_reason IN ('user', 'superseded')),
    snapshot_id uuid REFERENCES app.briefing_snapshot(id) ON DELETE SET NULL,
    enqueued_at timestamptz NOT NULL DEFAULT now(),
    started_at timestamptz,
    finished_at timestamptz,
    expires_at timestamptz NOT NULL,
    retain_until timestamptz,
    CONSTRAINT chk_briefing_job_lease CHECK (
        (state = 'running') = (claimed_by IS NOT NULL)
        AND (state = 'running') = (lease_until IS NOT NULL)
    ),
    CONSTRAINT chk_briefing_job_terminal CHECK (
        (state IN ('queued', 'running')) = (finished_at IS NULL)
        AND (state IN ('queued', 'running')) = (retain_until IS NULL)
    ),
    CONSTRAINT chk_briefing_job_cancel_reason CHECK ((state = 'canceled') = (cancel_reason IS NOT NULL))
);

CREATE UNIQUE INDEX uq_briefing_job_flight_active
    ON app.briefing_job (flight_id)
    WHERE state IN ('queued', 'running');

CREATE INDEX idx_briefing_job_state_lease
    ON app.briefing_job (state, lease_until)
    WHERE state IN ('queued', 'running');

CREATE INDEX idx_briefing_job_queued
    ON app.briefing_job (enqueued_at, id)
    WHERE state = 'queued';

CREATE INDEX idx_briefing_job_retain_until
    ON app.briefing_job (retain_until)
    WHERE retain_until IS NOT NULL;

CREATE INDEX idx_briefing_job_flight ON app.briefing_job (flight_id);
CREATE INDEX idx_briefing_job_user ON app.briefing_job (user_id);

CREATE INDEX idx_briefing_job_snapshot_id
    ON app.briefing_job (snapshot_id)
    WHERE snapshot_id IS NOT NULL;

-- no backfill: the row is created by the first enqueue or snapshot insert of a flight
CREATE TABLE app.flight_briefing_sequence (
    flight_id uuid PRIMARY KEY REFERENCES app.flight(id) ON DELETE CASCADE,
    seq bigint NOT NULL
);

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'flight_briefing_app') THEN
        RAISE EXCEPTION 'role flight_briefing_app does not exist';
    END IF;

    GRANT SELECT, INSERT, DELETE, UPDATE (
        state, attempt, claimed_by, lease_until, progress, error_code, cancel_reason, snapshot_id,
        started_at, finished_at, retain_until
    ) ON
        app.briefing_job
    TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE (seq) ON
        app.flight_briefing_sequence
    TO flight_briefing_app;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS app.flight_briefing_sequence;
DROP TABLE IF EXISTS app.briefing_job;
