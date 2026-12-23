package graphql

import "platrium/internal/worker"

func mapJob(j worker.JobStatus) *BackgroundJob {
	args := make([]*worker.Arg, len(j.Args))
	for i := range args {
		args[i] = &j.Args[i]
	}
	return &BackgroundJob{
		ID:              j.Name,
		Description:     j.Description,
		Args:            args,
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
