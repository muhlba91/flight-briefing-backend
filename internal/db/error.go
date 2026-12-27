package db

import "errors"

var (
	// ErrEmptyDatabaseURL is returned when a required PostgreSQL connection URL is empty.
	ErrEmptyDatabaseURL = errors.New("database url is empty")
	// ErrNilPool is returned when a required PostgreSQL connection pool is nil.
	ErrNilPool = errors.New("database pool is nil")
	// ErrUnsafeTestDatabase is returned when a test database URL does not target a *_test database.
	ErrUnsafeTestDatabase = errors.New("test database name must end with _test")
	// ErrSchemaNotReady is returned when the database schema is older than the binary requires.
	ErrSchemaNotReady = errors.New("database schema is older than required migrations")
	// ErrTxLimit is returned when a transaction runs longer than its limit.
	ErrTxLimit = errors.New("transaction limit exceeded")
	// ErrEmptySeedFile is returned when no reference seed file path is provided.
	ErrEmptySeedFile = errors.New("seed file path is empty")
	// ErrSeedTooLarge is returned when a reference seed YAML exceeds the maximum allowed size.
	ErrSeedTooLarge = errors.New("reference seed exceeds maximum size")
	// ErrSeedYAMLAliasForbidden is returned when a reference seed YAML contains YAML aliases.
	ErrSeedYAMLAliasForbidden = errors.New("yaml aliases are forbidden in reference seed")
	// ErrInvalidSeedData is returned when a reference seed document fails schema or domain validation.
	ErrInvalidSeedData = errors.New("invalid reference seed data")
	// ErrOlderSeedEdition is returned when an incoming seed edition is older than or replaced by the current edition,
	// by its start date, its revision or because it was loaded before.
	ErrOlderSeedEdition = errors.New("seed edition is older than or replaced by the current edition")
	// ErrSeedEditionImmutable is returned when a seed reload attempts to modify an edition cited by briefings.
	ErrSeedEditionImmutable = errors.New("seed edition is cited by briefings and cannot be modified")

	errMissingAerodromeICAO = errors.New("runway references unknown aerodrome")
	errSeedYAMLTooComplex   = errors.New("reference seed yaml exceeds nesting depth or node count limits")
	errSeedPathIsDir        = errors.New("seed file path is a directory")
)
