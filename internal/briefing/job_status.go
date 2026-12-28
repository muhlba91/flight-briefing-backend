package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/db/sqlc"
)

// Job is what a client may see of a briefing job: no rating, weather, claim or error text.
type Job struct {
	// ID is the job UUID.
	ID uuid.UUID
	// Trigger is the snapshot trigger of the job.
	Trigger string
	// State is one of the JobState values.
	State string
	// ErrorCode is one of the JobError values of a failed job, or nil.
	ErrorCode *string
	// EnqueuedAt is the time the job was queued.
	EnqueuedAt time.Time
	// StartedAt is the time of the latest claim, or nil.
	StartedAt *time.Time
	// FinishedAt is the time the job ended, or nil.
	FinishedAt *time.Time
	// ExpiresAt is the time after which the job writes nothing anymore.
	ExpiresAt time.Time
	// Progress is the progress of the current or last attempt.
	Progress JobProgress
}

// JobProgress is the stage of a run and the fetch state of its stations.
type JobProgress struct {
	// Stage is one of the JobStage values.
	Stage string `json:"stage"`
	// Stations lists the selected stations once they are known.
	Stations []StationProgress `json:"stations"`
}

// StationProgress is the fetch state of one station.
type StationProgress struct {
	// ICAO is the station code.
	ICAO string `json:"icao"`
	// Status is one of the StationStatus values.
	Status string `json:"status"`
}

// Status is the briefing status of a flight.
type Status struct {
	// FlightID is the flight UUID.
	FlightID uuid.UUID
	// Sequence rises with every change of the flight's jobs and snapshots, 0 before the first one.
	Sequence int64
	// VersionFloor is the highest version number of the snapshots which a change has hidden, 0 without one.
	VersionFloor int
	// LatestSnapshotID is the newest snapshot, or nil.
	LatestSnapshotID *uuid.UUID
	// Refreshing is true while a flight with a snapshot has an active job.
	Refreshing bool
	// RefreshFailed is true while a flight with a snapshot waits for a success after a failed or expired job.
	RefreshFailed bool
	// RefreshFailure is the run behind RefreshFailed, nil without one.
	RefreshFailure *RefreshFailure
	// Job is the newest job in any state, or nil.
	Job *Job
}

// RefreshFailure is the failed or expired run after which a flight waits for a success.
type RefreshFailure struct {
	// FailedAt is the time the run ended.
	FailedAt time.Time
	// ErrorCode is one of the JobError values, or nil for an expired run.
	ErrorCode *string
}

// ListedJob is a briefing job in the list of a user's jobs.
type ListedJob struct {
	// Flight identifies the flight of the job.
	Flight JobFlight
	// Job is the job itself.
	Job Job
	// Attempt counts the claims of the job, 0 before the first one.
	Attempt int
	// RetainUntil is the earliest deletion time of an ended job, or nil.
	RetainUntil *time.Time
}

// JobFlight is what the job list shows of a flight.
type JobFlight struct {
	// ID is the flight UUID.
	ID uuid.UUID
	// Title is the title of the flight, or nil.
	Title *string
	// TargetAerodrome is the ICAO code of the quick-check aerodrome, or nil.
	TargetAerodrome *string
	// Departure is where a route flight starts, or nil.
	Departure *RouteEnd
	// Destination is where a route flight ends, or nil.
	Destination *RouteEnd
	// ETDUTC is the estimated time of departure.
	ETDUTC time.Time
	// VersionFloor is the highest version number of the snapshots which a change has hidden, 0 without one.
	VersionFloor int
}

// ListBriefingJobs returns the briefing jobs of a user, newest first. The second result is true when there are
// more jobs than the limit.
// ctx: Request context.
// userID: Authenticated user UUID.
// limit: Maximum number of jobs from 1 to 200, nil for 50.
func (s *Service) ListBriefingJobs(ctx context.Context, userID uuid.UUID, limit *int) ([]ListedJob, bool, error) {
	if s.pool == nil {
		return nil, false, ErrNilPool
	}
	effLimit, err := listLimit(limit, defaultJobsListLimit, maxJobsListLimit)
	if err != nil {
		return nil, false, err
	}

	// one more row than asked for tells whether there are older ones
	rows, err := sqlc.New(s.pool).ListBriefingJobsByUser(ctx, sqlc.ListBriefingJobsByUserParams{
		UserID:  userID,
		MaxRows: int32(effLimit) + 1, //nolint:gosec // listLimit bounds it
	})
	if err != nil {
		return nil, false, fmt.Errorf("failed to list briefing jobs: %w", err)
	}
	more := len(rows) > effLimit
	if more {
		rows = rows[:effLimit]
	}

	items := make([]ListedJob, 0, len(rows))
	for _, r := range rows {
		job := newJob(Job{
			ID:         r.ID,
			Trigger:    r.Trigger,
			State:      r.State,
			ErrorCode:  r.ErrorCode,
			EnqueuedAt: r.EnqueuedAt,
			StartedAt:  r.StartedAt,
			FinishedAt: r.FinishedAt,
			ExpiresAt:  r.ExpiresAt,
		}, r.Progress)
		items = append(items, ListedJob{
			Flight: JobFlight{
				ID:              r.FlightID,
				Title:           r.Title,
				TargetAerodrome: r.TargetAerodrome,
				Departure:       routeEnd(r.DepartureIcao, r.DepartureName, r.DepartureLat, r.DepartureLon),
				Destination: routeEnd(
					r.DestinationIcao, r.DestinationName, r.DestinationLat, r.DestinationLon,
				),
				ETDUTC:       r.EtdUtc,
				VersionFloor: int(r.VersionFloor),
			},
			Job:         *job,
			Attempt:     int(r.Attempt),
			RetainUntil: r.RetainUntil,
		})
	}
	return items, more, nil
}

// GetBriefingStatus returns the briefing status of a flight, read in one statement.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Target flight UUID.
func (s *Service) GetBriefingStatus(ctx context.Context, userID, flightID uuid.UUID) (Status, error) {
	if s.pool == nil {
		return Status{}, ErrNilPool
	}
	return loadStatus(ctx, sqlc.New(s.pool), userID, flightID)
}

func loadStatus(ctx context.Context, q *sqlc.Queries, userID, flightID uuid.UUID) (Status, error) {
	row, err := q.GetBriefingStatus(ctx, sqlc.GetBriefingStatusParams{ID: flightID, UserID: userID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Status{}, ErrFlightNotFound
		}
		return Status{}, fmt.Errorf("failed to load briefing status: %w", err)
	}

	job := joinedJob(sqlc.ListFlightsByUserRow{
		JobID:         row.JobID,
		JobTrigger:    row.JobTrigger,
		JobState:      row.JobState,
		JobErrorCode:  row.JobErrorCode,
		JobProgress:   row.JobProgress,
		JobEnqueuedAt: row.JobEnqueuedAt,
		JobStartedAt:  row.JobStartedAt,
		JobFinishedAt: row.JobFinishedAt,
		JobExpiresAt:  row.JobExpiresAt,
	})
	failure := refreshFailure(
		row.LatestSnapshotID, row.LastRunState, row.LastRunErrorCode, row.LastRunFinishedAt)
	return Status{
		FlightID:         row.FlightID,
		Sequence:         row.Sequence,
		VersionFloor:     int(row.VersionFloor),
		LatestSnapshotID: row.LatestSnapshotID,
		Refreshing:       isRefreshing(row.LatestSnapshotID, job),
		RefreshFailed:    failure != nil,
		RefreshFailure:   failure,
		Job:              job,
	}, nil
}

// CheckBriefingJob returns ErrJobNotFound unless the flight of the user has the job, in any state.
// ctx: Request context.
// userID: Authenticated user UUID.
// flightID: Flight UUID of the job.
// jobID: Job UUID.
func (s *Service) CheckBriefingJob(ctx context.Context, userID, flightID, jobID uuid.UUID) error {
	if s.pool == nil {
		return ErrNilPool
	}
	found, err := sqlc.New(s.pool).HasBriefingJob(ctx, sqlc.HasBriefingJobParams{
		ID:       jobID,
		FlightID: flightID,
		UserID:   userID,
	})
	if err != nil {
		return fmt.Errorf("failed to look up briefing job: %w", err)
	}
	if !found {
		return ErrJobNotFound
	}
	return nil
}

// joinedJob reads the job columns of a left join, which are all null for a flight without a job.
func joinedJob(row sqlc.ListFlightsByUserRow) *Job {
	if row.JobID == nil || row.JobTrigger == nil || row.JobState == nil ||
		row.JobEnqueuedAt == nil || row.JobExpiresAt == nil {
		return nil
	}
	return newJob(Job{
		ID:         *row.JobID,
		Trigger:    *row.JobTrigger,
		State:      *row.JobState,
		ErrorCode:  row.JobErrorCode,
		EnqueuedAt: *row.JobEnqueuedAt,
		StartedAt:  row.JobStartedAt,
		FinishedAt: row.JobFinishedAt,
		ExpiresAt:  *row.JobExpiresAt,
	}, row.JobProgress)
}

// newJob completes job with the stored progress, which is empty before the first progress write of an attempt.
func newJob(job Job, stored []byte) *Job {
	// progress is only informative, an unreadable value must not hide the state of the job
	if err := json.Unmarshal(stored, &job.Progress); err != nil {
		job.Progress = JobProgress{}
	}
	if job.Progress.Stage == "" {
		job.Progress.Stage = JobStageQueued
		if job.State == JobStateRunning {
			job.Progress.Stage = JobStagePreparing
		}
	}
	if job.Progress.Stations == nil {
		job.Progress.Stations = []StationProgress{}
	}
	return &job
}

// refreshFailure is nil unless a flight with a snapshot waits for a success after its last ended run.
func refreshFailure(latestSnapshotID *uuid.UUID, state, errorCode *string, finishedAt *time.Time) *RefreshFailure {
	if latestSnapshotID == nil || state == nil || finishedAt == nil ||
		(*state != JobStateFailed && *state != JobStateExpired) {
		return nil
	}
	return &RefreshFailure{FailedAt: finishedAt.UTC(), ErrorCode: errorCode}
}

func isRefreshing(latestSnapshotID *uuid.UUID, job *Job) bool {
	return latestSnapshotID != nil && job != nil &&
		(job.State == JobStateQueued || job.State == JobStateRunning)
}
