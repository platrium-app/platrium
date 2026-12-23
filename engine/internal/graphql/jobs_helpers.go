package graphql

import "platrium/internal/worker"

func mapJob(j worker.JobStatus) *BackgroundJob {
	return &BackgroundJob{
		ID:              j.Name,
		Description:     j.Description,
		IntervalSeconds: int(j.Every.Seconds()),
		NextRunAt:       j.NextAt,
		State:           j.State,
		Requested:       j.Requested,
		StartedAt:       j.StartedAt,
		FinishedAt:      j.FinishedAt,
		Error:           j.Error,
		Result:          j.Result,
	}
}
