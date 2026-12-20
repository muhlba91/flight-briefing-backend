-- +goose Up
CREATE SCHEMA IF NOT EXISTS app;
CREATE SCHEMA IF NOT EXISTS reference;

-- reference data tables (shared, read-only for flight_briefing_app)

CREATE TABLE reference.reference_version (
    id uuid PRIMARY KEY,
    source text NOT NULL,
    edition text NOT NULL,
    origin text NOT NULL CHECK (origin IN ('seed', 'ingest')),
    valid_from date,
    valid_to date,
    fetched_at timestamptz NOT NULL DEFAULT now(),
    hash text NOT NULL,
    CHECK (valid_from IS NULL OR valid_to IS NULL OR valid_from <= valid_to),
    UNIQUE (source, edition)
);

CREATE TABLE reference.source_manifest (
    source text PRIMARY KEY,
    enabled boolean NOT NULL DEFAULT true,
    mode text NOT NULL CHECK (mode IN ('auto', 'manual')),
    schedule text,
    next_check_at timestamptz,
    status text NOT NULL CHECK (status IN ('missing', 'running', 'ok', 'stale', 'failed')),
    current_version_id uuid REFERENCES reference.reference_version(id) ON DELETE SET NULL,
    edition text,
    last_checked_at timestamptz,
    last_ok_at timestamptz,
    update_available boolean NOT NULL DEFAULT false,
    error text,
    file_path text,
    size bigint,
    sha256 text,
    etag text
);

CREATE TABLE reference.aerodrome (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES reference.reference_version(id) ON DELETE CASCADE,
    icao text NOT NULL CHECK (icao ~ '^[A-Z0-9]{4}$'),
    name text NOT NULL,
    country text NOT NULL,
    ad_category text NOT NULL CHECK (ad_category IN ('PRI', 'SRY', 'MIL')),
    lat double precision NOT NULL,
    lon double precision NOT NULL,
    elevation_ft integer NOT NULL,
    mag_var_deg double precision,
    mag_var_year integer,
    primary_freq_mhz text,
    primary_ats_callsign text,
    ats_remarks text,
    fuel_grades jsonb,
    chart_ref text,
    own_metar boolean NOT NULL DEFAULT false,
    own_taf boolean NOT NULL DEFAULT false,
    ad2 jsonb,
    UNIQUE (version_id, icao)
);

CREATE TABLE reference.runway (
    id uuid PRIMARY KEY,
    aerodrome_id uuid NOT NULL REFERENCES reference.aerodrome(id) ON DELETE CASCADE,
    designator text NOT NULL,
    status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'closed_permanently')),
    usage text NOT NULL DEFAULT 'normal' CHECK (usage IN ('normal', 'glider_only')),
    true_heading double precision,
    heading_source text CHECK (heading_source IS NULL OR heading_source IN ('published', 'chart', 'estimated')),
    length_m integer,
    width_m integer,
    surface text NOT NULL,
    displaced_threshold_m integer,
    threshold_elevation_ft integer,
    has_declared_distances boolean NOT NULL DEFAULT false,
    declared_distances_m jsonb,
    remarks text,
    CHECK (
        (has_declared_distances = false AND declared_distances_m IS NULL)
        OR (has_declared_distances = true AND declared_distances_m IS NOT NULL)
    ),
    CHECK (
        usage = 'glider_only'
        OR (true_heading IS NOT NULL AND heading_source IS NOT NULL AND length_m IS NOT NULL AND width_m IS NOT NULL)
    ),
    UNIQUE (aerodrome_id, designator, usage)
);

CREATE INDEX idx_runway_aerodrome ON reference.runway (aerodrome_id);

CREATE TABLE reference.station (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES reference.reference_version(id) ON DELETE CASCADE,
    icao text NOT NULL CHECK (icao ~ '^[A-Z0-9]{4}$'),
    name text NOT NULL,
    country text NOT NULL,
    lat double precision NOT NULL,
    lon double precision NOT NULL,
    elevation_ft integer NOT NULL,
    reports text[] NOT NULL,
    hours jsonb NOT NULL DEFAULT '{}'::jsonb,
    taf_validity_h integer,
    UNIQUE (version_id, icao)
);

CREATE TABLE reference.default_station_pin (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES reference.reference_version(id) ON DELETE CASCADE,
    aerodrome_icao text NOT NULL CHECK (aerodrome_icao ~ '^[A-Z0-9]{4}$'),
    station_icao text NOT NULL CHECK (station_icao ~ '^[A-Z0-9]{4}$'),
    role text NOT NULL CHECK (role IN ('own', 'reference', 'taf')),
    note text,
    UNIQUE (version_id, aerodrome_icao, station_icao)
);

-- application tables (user_id-scoped)

CREATE TABLE app.app_user (
    id uuid PRIMARY KEY,
    oidc_sub text NOT NULL UNIQUE,
    email text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.session (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    token_hash text NOT NULL UNIQUE,
    csrf_token text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    hard_expires_at timestamptz NOT NULL,
    revoked_at timestamptz
);

CREATE INDEX idx_session_user_id ON app.session (user_id);

CREATE TABLE app.aircraft_type (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    code text NOT NULL,
    name text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

CREATE UNIQUE INDEX uq_aircraft_type_user_code_active
    ON app.aircraft_type (user_id, code)
    WHERE deleted_at IS NULL;

CREATE TABLE app.registration (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    registration text NOT NULL,
    type_id uuid NOT NULL REFERENCES app.aircraft_type(id) ON DELETE RESTRICT,
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);

CREATE UNIQUE INDEX uq_registration_user_reg_active
    ON app.registration (user_id, registration)
    WHERE deleted_at IS NULL;

CREATE INDEX idx_registration_type_id ON app.registration (type_id);

CREATE TABLE app.settings (
    user_id uuid PRIMARY KEY REFERENCES app.app_user(id) ON DELETE CASCADE,
    display_name text,
    units jsonb NOT NULL DEFAULT '{"distance":"nm","altitude":"ft","wind":"kt","mass":"kg","fuel":"l","temperature":"degC"}'::jsonb,
    time_display text NOT NULL DEFAULT 'utc' CHECK (time_display IN ('utc', 'local')),
    theme text NOT NULL DEFAULT 'system' CHECK (theme IN ('system', 'light', 'dark')),
    etd_default_rule text,
    preferred_registration_id uuid REFERENCES app.registration(id) ON DELETE SET NULL,
    etd_before_min_default integer CHECK (etd_before_min_default >= 0 AND etd_before_min_default <= 1440),
    etd_after_min_default integer CHECK (etd_after_min_default >= 0 AND etd_after_min_default <= 1440),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE app.station_pin (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    aerodrome_icao text NOT NULL CHECK (aerodrome_icao ~ '^[A-Z0-9]{4}$'),
    station_icao text NOT NULL CHECK (station_icao ~ '^[A-Z0-9]{4}$'),
    role text NOT NULL CHECK (role IN ('own', 'reference', 'taf')),
    note text,
    UNIQUE (user_id, aerodrome_icao, station_icao)
);

CREATE INDEX idx_station_pin_user_aerodrome ON app.station_pin (user_id, aerodrome_icao);

CREATE TABLE app.import (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('pilot', 'minima', 'aircraft_type', 'registration', 'checklist')),
    format_version integer NOT NULL,
    file_sha256 text NOT NULL,
    result text NOT NULL CHECK (result IN ('ok', 'rejected')),
    messages jsonb NOT NULL DEFAULT '[]'::jsonb,
    imported_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_import_user_imported_at ON app.import (user_id, imported_at DESC);

CREATE TABLE app.pilot_profile_revision (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    rev_no integer NOT NULL CHECK (rev_no >= 1),
    data jsonb NOT NULL,
    data_hash text NOT NULL,
    import_id uuid REFERENCES app.import(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, rev_no)
);

CREATE TABLE app.personal_minima_revision (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    rev_no integer NOT NULL CHECK (rev_no >= 1),
    data jsonb NOT NULL,
    data_hash text NOT NULL,
    import_id uuid REFERENCES app.import(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, rev_no)
);

CREATE TABLE app.aircraft_type_revision (
    id uuid PRIMARY KEY,
    type_id uuid NOT NULL REFERENCES app.aircraft_type(id) ON DELETE CASCADE,
    rev_no integer NOT NULL CHECK (rev_no >= 1),
    code text NOT NULL,
    name text NOT NULL,
    data jsonb NOT NULL,
    data_hash text NOT NULL,
    import_id uuid REFERENCES app.import(id) ON DELETE SET NULL,
    status text NOT NULL DEFAULT 'unverified' CHECK (status IN ('unverified', 'confirmed')),
    confirmed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (status = 'unverified' AND confirmed_at IS NULL)
        OR (status = 'confirmed' AND confirmed_at IS NOT NULL)
    ),
    UNIQUE (type_id, rev_no)
);

CREATE TABLE app.registration_revision (
    id uuid PRIMARY KEY,
    registration_id uuid NOT NULL REFERENCES app.registration(id) ON DELETE CASCADE,
    rev_no integer NOT NULL CHECK (rev_no >= 1),
    registration text NOT NULL,
    type_id uuid NOT NULL,
    type_code text NOT NULL,
    active boolean NOT NULL,
    data jsonb NOT NULL,
    data_hash text NOT NULL,
    import_id uuid REFERENCES app.import(id) ON DELETE SET NULL,
    status text NOT NULL DEFAULT 'unverified' CHECK (status IN ('unverified', 'confirmed')),
    confirmed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (
        (status = 'unverified' AND confirmed_at IS NULL)
        OR (status = 'confirmed' AND confirmed_at IS NOT NULL)
    ),
    UNIQUE (registration_id, rev_no)
);

CREATE TABLE app.route (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    name text NOT NULL,
    saved boolean NOT NULL DEFAULT false,
    source_format text NOT NULL CHECK (source_format IN ('flightplan', 'flightplan+gpx', 'gpx')),
    plan_meta jsonb NOT NULL DEFAULT '{}'::jsonb,
    source_file bytea NOT NULL,
    source_sha256 text NOT NULL,
    gpx_file bytea,
    gpx_sha256 text,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_route_user_id ON app.route (user_id);

CREATE TABLE app.route_waypoint (
    id uuid PRIMARY KEY,
    route_id uuid NOT NULL REFERENCES app.route(id) ON DELETE CASCADE,
    seq integer NOT NULL CHECK (seq >= 0),
    name text,
    icao text,
    lat double precision NOT NULL,
    lon double precision NOT NULL,
    altitude_ft integer,
    altitude_ref text CHECK (altitude_ref IS NULL OR altitude_ref IN ('amsl', 'fl')),
    kind text NOT NULL,
    CHECK ((altitude_ft IS NULL AND altitude_ref IS NULL) OR (altitude_ft IS NOT NULL AND altitude_ref IS NOT NULL)),
    UNIQUE (route_id, seq)
);

CREATE TABLE app.flight (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES app.app_user(id) ON DELETE CASCADE,
    title text,
    route_id uuid REFERENCES app.route(id) ON DELETE RESTRICT,
    target_aerodrome text CHECK (target_aerodrome IS NULL OR target_aerodrome ~ '^[A-Z0-9]{4}$'),
    etd_utc timestamptz NOT NULL,
    etd_before_min integer,
    etd_after_min integer,
    alternate_icao text CHECK (alternate_icao IS NULL OR alternate_icao ~ '^[A-Z0-9]{4}$'),
    registration_id uuid REFERENCES app.registration(id) ON DELETE RESTRICT,
    keep boolean NOT NULL DEFAULT false,
    keep_until timestamptz,
    briefed_snapshot_id uuid,
    briefed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((route_id IS NOT NULL) <> (target_aerodrome IS NOT NULL)),
    CHECK ((target_aerodrome IS NOT NULL) OR (registration_id IS NOT NULL))
);

CREATE INDEX idx_flight_user_created ON app.flight (user_id, created_at DESC, id DESC);
CREATE INDEX idx_flight_registration ON app.flight (registration_id);

-- immutable briefing snapshot tables

CREATE TABLE app.briefing_snapshot (
    id uuid PRIMARY KEY,
    flight_id uuid NOT NULL REFERENCES app.flight(id) ON DELETE RESTRICT,
    version_no integer NOT NULL CHECK (version_no >= 1),
    supersedes_id uuid,
    trigger text NOT NULL CHECK (trigger IN ('create', 'refresh', 'edit', 'scheduled')),
    created_at timestamptz NOT NULL DEFAULT now(),
    overall jsonb NOT NULL,
    auto_direction jsonb NOT NULL,
    inputs_status jsonb NOT NULL DEFAULT '{}'::jsonb,
    flight_params jsonb NOT NULL DEFAULT '{}'::jsonb,
    computed jsonb NOT NULL DEFAULT '{}'::jsonb,
    app_version text NOT NULL,
    oldest_input_at timestamptz,
    UNIQUE (flight_id, version_no)
);

ALTER TABLE app.flight
    ADD CONSTRAINT flight_briefed_snapshot_fkey
    FOREIGN KEY (briefed_snapshot_id) REFERENCES app.briefing_snapshot(id) ON DELETE SET NULL;

CREATE TABLE app.snapshot_input (
    id uuid PRIMARY KEY,
    snapshot_id uuid NOT NULL REFERENCES app.briefing_snapshot(id) ON DELETE CASCADE,
    source text NOT NULL,
    subject text NOT NULL,
    issued_at timestamptz,
    valid_from timestamptz,
    valid_to timestamptz,
    fetched_at timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('ok', 'missing', 'stale', 'failed', 'not_yet_available', 'not_provided')),
    expected_at timestamptz,
    payload jsonb,
    distance_nm double precision,
    bearing_deg integer,
    elev_diff_ft integer,
    station_category text CHECK (station_category IS NULL OR station_category IN ('own', 'reference', 'distant_proxy'))
);

CREATE INDEX idx_snapshot_input_snapshot ON app.snapshot_input (snapshot_id);

CREATE TABLE app.snapshot_reference (
    id uuid PRIMARY KEY,
    snapshot_id uuid NOT NULL REFERENCES app.briefing_snapshot(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('reference', 'profile', 'rules')),
    ref_id uuid,
    label text NOT NULL,
    hash text NOT NULL,
    unverified boolean NOT NULL DEFAULT false
);

CREATE INDEX idx_snapshot_reference_snapshot ON app.snapshot_reference (snapshot_id);

CREATE TABLE app.finding (
    id uuid PRIMARY KEY,
    snapshot_id uuid NOT NULL REFERENCES app.briefing_snapshot(id) ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('check', 'note')),
    check_code text,
    note_id text,
    subject text NOT NULL,
    rating text NOT NULL CHECK (rating IN ('green', 'amber', 'red', 'purple', 'unknown')),
    sub_type text CHECK (sub_type IS NULL OR sub_type IN ('incomplete', 'judgement')),
    basis text,
    reason text NOT NULL,
    values jsonb NOT NULL DEFAULT '{}'::jsonb,
    exceeds_red boolean NOT NULL DEFAULT false,
    stale_at timestamptz,
    input_ids uuid[] NOT NULL DEFAULT '{}'::uuid[],
    CHECK ((kind = 'check' AND check_code IS NOT NULL) OR (kind = 'note' AND note_id IS NOT NULL))
);

CREATE INDEX idx_finding_snapshot ON app.finding (snapshot_id);

CREATE TABLE app.not_checked_item (
    id uuid PRIMARY KEY,
    snapshot_id uuid NOT NULL REFERENCES app.briefing_snapshot(id) ON DELETE CASCADE,
    item text NOT NULL,
    reason text NOT NULL CHECK (reason IN ('later_phase', 'missing', 'stale', 'unknown_group', 'not_yet_available', 'not_provided')),
    resolves_at timestamptz
);

CREATE INDEX idx_not_checked_item_snapshot ON app.not_checked_item (snapshot_id);

-- immutability and delete-guard triggers on all five snapshot tables

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app.reject_snapshot_update()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'table %.% is immutable and cannot be updated', TG_TABLE_SCHEMA, TG_TABLE_NAME;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app.guard_snapshot_delete()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    reason text;
BEGIN
    reason := current_setting('app.delete_reason', true);
    IF reason IS NULL OR reason NOT IN ('retention', 'flight_delete') THEN
        RAISE EXCEPTION 'deleting from %.% requires app.delete_reason set to retention or flight_delete', TG_TABLE_SCHEMA, TG_TABLE_NAME;
    END IF;
    RETURN OLD;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER trg_briefing_snapshot_no_update
    BEFORE UPDATE ON app.briefing_snapshot
    FOR EACH ROW EXECUTE FUNCTION app.reject_snapshot_update();
CREATE TRIGGER trg_briefing_snapshot_guard_delete
    BEFORE DELETE ON app.briefing_snapshot
    FOR EACH ROW EXECUTE FUNCTION app.guard_snapshot_delete();

CREATE TRIGGER trg_snapshot_input_no_update
    BEFORE UPDATE ON app.snapshot_input
    FOR EACH ROW EXECUTE FUNCTION app.reject_snapshot_update();
CREATE TRIGGER trg_snapshot_input_guard_delete
    BEFORE DELETE ON app.snapshot_input
    FOR EACH ROW EXECUTE FUNCTION app.guard_snapshot_delete();

CREATE TRIGGER trg_snapshot_reference_no_update
    BEFORE UPDATE ON app.snapshot_reference
    FOR EACH ROW EXECUTE FUNCTION app.reject_snapshot_update();
CREATE TRIGGER trg_snapshot_reference_guard_delete
    BEFORE DELETE ON app.snapshot_reference
    FOR EACH ROW EXECUTE FUNCTION app.guard_snapshot_delete();

CREATE TRIGGER trg_finding_no_update
    BEFORE UPDATE ON app.finding
    FOR EACH ROW EXECUTE FUNCTION app.reject_snapshot_update();
CREATE TRIGGER trg_finding_guard_delete
    BEFORE DELETE ON app.finding
    FOR EACH ROW EXECUTE FUNCTION app.guard_snapshot_delete();

CREATE TRIGGER trg_not_checked_item_no_update
    BEFORE UPDATE ON app.not_checked_item
    FOR EACH ROW EXECUTE FUNCTION app.reject_snapshot_update();
CREATE TRIGGER trg_not_checked_item_guard_delete
    BEFORE DELETE ON app.not_checked_item
    FOR EACH ROW EXECUTE FUNCTION app.guard_snapshot_delete();

-- least-privilege role grants for flight_briefing_app (fail loud if role is missing)

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'flight_briefing_app') THEN
        RAISE EXCEPTION 'role flight_briefing_app does not exist';
    END IF;

    GRANT USAGE ON SCHEMA app, reference TO flight_briefing_app;
    GRANT USAGE ON SCHEMA public TO flight_briefing_app;
    GRANT SELECT ON public.goose_db_version TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE (email, last_login_at) ON
        app.app_user
    TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE (last_seen_at, expires_at, revoked_at) ON
        app.session
    TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE ON
        app.settings
    TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE, DELETE ON
        app.station_pin,
        app.aircraft_type,
        app.registration,
        app.route,
        app.route_waypoint,
        app.flight
    TO flight_briefing_app;

    GRANT SELECT, INSERT ON
        app.import,
        app.pilot_profile_revision,
        app.personal_minima_revision
    TO flight_briefing_app;

    GRANT SELECT, INSERT, UPDATE (status, confirmed_at) ON
        app.aircraft_type_revision,
        app.registration_revision
    TO flight_briefing_app;

    GRANT SELECT, INSERT, DELETE ON
        app.briefing_snapshot,
        app.snapshot_input,
        app.snapshot_reference,
        app.finding,
        app.not_checked_item
    TO flight_briefing_app;

    REVOKE UPDATE ON
        app.briefing_snapshot,
        app.snapshot_input,
        app.snapshot_reference,
        app.finding,
        app.not_checked_item
    FROM flight_briefing_app;

    GRANT SELECT ON
        reference.source_manifest,
        reference.reference_version,
        reference.aerodrome,
        reference.runway,
        reference.station,
        reference.default_station_pin
    TO flight_briefing_app;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP SCHEMA IF EXISTS app CASCADE;
DROP SCHEMA IF EXISTS reference CASCADE;
