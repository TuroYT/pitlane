package store

import (
	"context"
	"strings"
	"time"
)

// Job is one GitHub Actions job handled by a Pitlane runner.
type Job struct {
	ID          int64  `json:"id"`
	TargetID    int64  `json:"targetId"`
	JobID       string `json:"jobId"`
	RunID       int64  `json:"runId"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	WorkflowRef string `json:"workflowRef"`
	JobName     string `json:"jobName"`
	Event       string `json:"event"`
	RunnerName  string `json:"runnerName"`
	Slot        int    `json:"slot"`
	QueuedAt    int64  `json:"queuedAt"`
	StartedAt   int64  `json:"startedAt"`
	FinishedAt  int64  `json:"finishedAt"`
	Result      string `json:"result"`
	// WorkflowFullRef is the full workflow reference GitHub sent with the job,
	// e.g. "owner/repo/.github/workflows/ci.yml@refs/heads/main" (empty for
	// jobs recorded before it was stored). WorkflowRef keeps the file name.
	WorkflowFullRef string `json:"workflowFullRef"`
	// Ref is the git ref of WorkflowFullRef: "refs/heads/main",
	// "refs/pull/42/merge", "refs/tags/v1"… Derived, not stored.
	Ref string `json:"ref"`
	// Usage is what the job used (nil: not measured).
	Usage *JobUsage `json:"usage"`
}

// WorkflowRefParts splits a full workflow reference into the workflow file
// path ("owner/repo/.github/workflows/ci.yml") and the git ref ("refs/heads/main").
func WorkflowRefParts(full string) (path, ref string) {
	// Repository and workflow paths never contain "@", branch names may.
	if i := strings.Index(full, "@"); i >= 0 {
		return full[:i], full[i+1:]
	}
	return full, ""
}

// queryUpsertJob inserts a job, or fills in what a later event of the same
// job tells. queued_at keeps the earliest known queue time.
const queryUpsertJob = `INSERT INTO jobs (target_id, job_id, run_id, owner, repo, workflow_ref, job_name, event, runner_name, slot, queued_at, started_at, finished_at, result, workflow_full_ref)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(job_id) DO UPDATE SET
		run_id = CASE WHEN excluded.run_id != 0 THEN excluded.run_id ELSE run_id END,
		workflow_ref = CASE WHEN excluded.workflow_ref != '' THEN excluded.workflow_ref ELSE workflow_ref END,
		workflow_full_ref = CASE WHEN excluded.workflow_full_ref != '' THEN excluded.workflow_full_ref ELSE workflow_full_ref END,
		job_name = CASE WHEN excluded.job_name != '' THEN excluded.job_name ELSE job_name END,
		runner_name = CASE WHEN excluded.runner_name != '' THEN excluded.runner_name ELSE runner_name END,
		slot = CASE WHEN excluded.slot >= 0 THEN excluded.slot ELSE slot END,
		queued_at = CASE WHEN excluded.queued_at = 0 THEN queued_at WHEN queued_at = 0 THEN excluded.queued_at ELSE MIN(queued_at, excluded.queued_at) END,
		started_at = CASE WHEN excluded.started_at != 0 THEN excluded.started_at ELSE started_at END,
		finished_at = CASE WHEN excluded.finished_at != 0 THEN excluded.finished_at ELSE finished_at END,
		result = CASE WHEN excluded.result != '' THEN excluded.result ELSE result END`

// UpsertJob inserts or updates a job keyed by its GitHub job id. Zero values
// never overwrite existing data.
func (s *Store) UpsertJob(j Job) error {
	_, err := s.db.Exec(queryUpsertJob,
		j.TargetID, j.JobID, j.RunID, j.Owner, j.Repo, j.WorkflowRef, j.JobName, j.Event, j.RunnerName, j.Slot, j.QueuedAt, j.StartedAt, j.FinishedAt, j.Result, j.WorkflowFullRef)
	return err
}

const jobColumns = `SELECT id, target_id, job_id, run_id, owner, repo, workflow_ref, job_name, event, runner_name, slot, queued_at, started_at, finished_at, result, workflow_full_ref, ` + usageColumns + ` FROM jobs`

// dest returns the scan destinations of jobColumns before the usage ones.
func (j *Job) dest() []any {
	return []any{&j.ID, &j.TargetID, &j.JobID, &j.RunID, &j.Owner, &j.Repo, &j.WorkflowRef, &j.JobName, &j.Event, &j.RunnerName, &j.Slot, &j.QueuedAt, &j.StartedAt, &j.FinishedAt, &j.Result, &j.WorkflowFullRef}
}

// scanJob reads a row of jobColumns and derives Ref and Usage.
func scanJob(sc rowScanner) (Job, error) {
	var j Job
	var u usageScan
	if err := sc.Scan(append(j.dest(), u.dest()...)...); err != nil {
		return j, err
	}
	_, j.Ref = WorkflowRefParts(j.WorkflowFullRef)
	j.Usage = u.usage()
	return j, nil
}

const queryJobByRunner = jobColumns + ` WHERE runner_name = ? ORDER BY id DESC LIMIT 1`

// JobByRunner returns the job a runner picked up.
func (s *Store) JobByRunner(ctx context.Context, runner string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, queryJobByRunner, runner))
}

const queryInFlightJobs = `SELECT target_id, job_id, runner_name, started_at FROM jobs j
	WHERE finished_at = 0 AND started_at > 0 AND runner_name != ''
	AND EXISTS (SELECT 1 FROM runners r WHERE r.name = j.runner_name AND r.target_id = j.target_id)`

// InFlightJobs returns the jobs that started and have not finished on a
// runner that is still recorded as registered on GitHub. Used at startup to
// find the jobs of runners that died while Pitlane was stopped.
func (s *Store) InFlightJobs(ctx context.Context) ([]Job, error) {
	return queryRows(ctx, s.db, nil, func(sc rowScanner) (Job, error) {
		var j Job
		err := sc.Scan(&j.TargetID, &j.JobID, &j.RunnerName, &j.StartedAt)
		return j, err
	}, queryInFlightJobs)
}

// Jobs returns the most recent jobs.
func (s *Store) Jobs(ctx context.Context, limit int) ([]Job, error) {
	jobs, _, err := s.JobsPage(ctx, JobFilter{}, limit, 0)
	return jobs, err
}

// JobFilter narrows a job listing. Empty fields match everything.
type JobFilter struct {
	Owner, Repo string // repository (both set) or nothing
	Result      string // "running" (not finished yet) or a result, case-insensitive
	Ref         string // substring of the branch, tag or pull request ref, case-insensitive
}

// resultRunning is the JobFilter.Result of the jobs not finished yet.
const resultRunning = "running"

// where returns the WHERE clause of f ("" when it matches everything) and
// its arguments. The clause is built from constant fragments only: values
// are always bound parameters.
func (f JobFilter) where() (string, []any) {
	var conds []string
	var args []any
	if f.Owner != "" && f.Repo != "" {
		conds = append(conds, "owner = ? COLLATE NOCASE AND repo = ? COLLATE NOCASE")
		args = append(args, f.Owner, f.Repo)
	}
	switch r := strings.ToLower(strings.TrimSpace(f.Result)); r {
	case "":
	case resultRunning:
		conds = append(conds, "finished_at = 0")
	default:
		conds = append(conds, "finished_at != 0 AND lower(result) = ?")
		args = append(args, r)
	}
	if ref := strings.ToLower(strings.TrimSpace(f.Ref)); ref != "" {
		// Only the part after "@" (refs/heads/main, refs/pull/12/merge…).
		conds = append(conds, "instr(workflow_full_ref, '@') > 0 AND instr(lower(substr(workflow_full_ref, instr(workflow_full_ref, '@') + 1)), ?) > 0")
		args = append(args, ref)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// queries returns the count and page queries of a job listing, and their
// arguments (the page query takes LIMIT and OFFSET after them). Pages are
// ordered by queue time, or by start time for jobs GitHub sent no queue
// time for, the order of the jobs_recent2 and jobs_repo2 indexes.
func (f JobFilter) queries() (count, page string, args []any) {
	where, args := f.where()
	return `SELECT count(*) FROM jobs` + where,
		jobColumns + where + ` ORDER BY COALESCE(NULLIF(queued_at, 0), started_at) DESC, id DESC LIMIT ? OFFSET ?`, //nolint:gosec // G202: constant fragments, bound values
		args
}

// JobsPage returns one page of the most recent jobs matching f, and how many
// jobs match in total.
func (s *Store) JobsPage(ctx context.Context, f JobFilter, limit, offset int) ([]Job, int, error) {
	count, page, args := f.queries()
	var total int
	if err := s.db.QueryRowContext(ctx, count, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	jobs, err := queryRows(ctx, s.db, nil, scanJob, page, append(args, limit, offset)...)
	return jobs, total, err
}

// JobRepos lists the repositories ("owner/repo") that have jobs.
func (s *Store) JobRepos(ctx context.Context) ([]string, error) {
	return queryRows(ctx, s.db, []string{}, func(sc rowScanner) (string, error) {
		var r string
		err := sc.Scan(&r)
		return r, err
	}, `SELECT DISTINCT owner || '/' || repo FROM jobs WHERE owner != '' AND repo != '' ORDER BY 1 COLLATE NOCASE`)
}

// PruneJobs deletes jobs older than the given age. A job's latest known date
// decides; a job without any date is kept (queued_at alone was 0 when GitHub
// sent no queue time, which deleted the whole recent history on every pass).
func (s *Store) PruneJobs(olderThan time.Duration) error {
	_, err := s.db.Exec(`DELETE FROM jobs WHERE MAX(queued_at, started_at, finished_at) > 0
		AND MAX(queued_at, started_at, finished_at) < ?`, time.Now().Add(-olderThan).Unix())
	return err
}

// ResultLost is the result of a job whose end Pitlane never heard of: its
// JobCompleted message was lost, for example while Pitlane was stopped.
const ResultLost = "lost"

const (
	// selfHostedJobLimit is GitHub's own time limit of a job on a
	// self-hosted runner, used when the target sets none (max_job_minutes 0).
	selfHostedJobLimit = 5 * 24 * time.Hour
	// queuedJobLimit is how long GitHub lets a job wait for a runner before
	// it cancels it.
	queuedJobLimit = 24 * time.Hour
	// lostJobGrace is the margin past a limit: stopping the runner and
	// GitHub's own messages take a while.
	lostJobGrace = time.Hour
)

// The time limit of a job, in seconds, plus the grace: the target's own
// limit, or GitHub's when the target sets none or is gone.
const jobLimitExpr = `(COALESCE((SELECT NULLIF(t.max_job_minutes, 0) * 60 FROM targets t WHERE t.id = jobs.target_id), ?) + ?)`

// CloseLostJobs ends the jobs that cannot still be running or waiting
// although no JobCompleted message ever came: a started job past its time
// limit, a queued one past GitHub's wait limit. Without this they stayed
// "running" in the history until pruned. Their result is ResultLost and
// their end the latest time they could have ended. It returns how many
// jobs it closed.
func (s *Store) CloseLostJobs(now time.Time) (int64, error) {
	limit, grace := int64(selfHostedJobLimit.Seconds()), int64(lostJobGrace.Seconds())
	started, err := s.db.Exec(`UPDATE jobs SET result = ?, finished_at = started_at + `+jobLimitExpr+`
		WHERE finished_at = 0 AND started_at > 0 AND started_at + `+jobLimitExpr+` < ?`,
		ResultLost, limit, grace, limit, grace, now.Unix())
	if err != nil {
		return 0, err
	}
	queued, err := s.db.Exec(`UPDATE jobs SET result = ?, finished_at = queued_at + ?
		WHERE finished_at = 0 AND started_at = 0 AND queued_at > 0 AND queued_at + ? < ?`,
		ResultLost, int64((queuedJobLimit + lostJobGrace).Seconds()), int64((queuedJobLimit + lostJobGrace).Seconds()), now.Unix())
	if err != nil {
		return 0, err
	}
	a, _ := started.RowsAffected()
	b, _ := queued.RowsAffected()
	return a + b, nil
}
