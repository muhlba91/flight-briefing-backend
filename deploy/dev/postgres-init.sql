CREATE ROLE flight_briefing_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;
CREATE ROLE flight_briefing_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE;

ALTER DATABASE flight_briefing OWNER TO flight_briefing_owner;
CREATE DATABASE flight_briefing_test OWNER flight_briefing_owner;

\connect flight_briefing
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CREATE ON SCHEMA public TO flight_briefing_owner;

\connect flight_briefing_test
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT CREATE ON SCHEMA public TO flight_briefing_owner;
