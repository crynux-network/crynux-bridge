package taskengine

import (
	"crynux_bridge/models"
	"time"
)

const (
	ClientTaskPhaseQueued     = "queued"
	ClientTaskPhaseRunning    = "running"
	ClientTaskPhaseValidating = "validating"
	ClientTaskPhaseUploading  = "uploading"
	ClientTaskPhaseFinalizing = "finalizing"
	ClientTaskPhaseSuccess    = "success"
	ClientTaskPhaseFailed     = "failed"
)

type clientTaskPhaseInfo struct {
	Phase                 string
	EstimatedCompletionAt *time.Time
	AbortReason           models.TaskAbortReason
	ErrorMessage          string
}

func phaseRank(phase string) int {
	switch phase {
	case ClientTaskPhaseQueued:
		return 1
	case ClientTaskPhaseRunning:
		return 2
	case ClientTaskPhaseValidating:
		return 3
	case ClientTaskPhaseUploading:
		return 4
	case ClientTaskPhaseFinalizing:
		return 5
	case ClientTaskPhaseSuccess:
		return 6
	case ClientTaskPhaseFailed:
		return 0
	default:
		return 0
	}
}

func phaseFromInferenceStatus(status models.TaskStatus) string {
	switch status {
	case models.InferenceTaskPending, models.InferenceTaskCreated:
		return ClientTaskPhaseQueued
	case models.InferenceTaskStarted, models.InferenceTaskParamsUploaded:
		return ClientTaskPhaseRunning
	case models.InferenceTaskScoreReady, models.InferenceTaskErrorReported:
		return ClientTaskPhaseValidating
	case models.InferenceTaskValidated:
		return ClientTaskPhaseUploading
	case models.InferenceTaskEndSuccess:
		return ClientTaskPhaseFinalizing
	case models.InferenceTaskResultDownloaded:
		return ClientTaskPhaseSuccess
	case models.InferenceTaskEndAborted, models.InferenceTaskEndInvalidated, models.InferenceTaskEndGroupRefund:
		return ClientTaskPhaseFailed
	default:
		return ClientTaskPhaseQueued
	}
}

func earlierTask(a, b *models.InferenceTask) *models.InferenceTask {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if b.UpdatedAt.Before(a.UpdatedAt) || (b.UpdatedAt.Equal(a.UpdatedAt) && b.ID < a.ID) {
		return b
	}
	return a
}

func computeClientTaskPhase(clientTask models.ClientTask, tasks []models.InferenceTask) clientTaskPhaseInfo {
	if clientTask.Status == models.ClientTaskStatusSuccess {
		return clientTaskPhaseInfo{Phase: ClientTaskPhaseSuccess}
	}

	var downloaded *models.InferenceTask
	var unfinished []*models.InferenceTask
	var failed *models.InferenceTask
	for i := range tasks {
		task := &tasks[i]
		if task.Status == models.InferenceTaskResultDownloaded {
			downloaded = earlierTask(downloaded, task)
			continue
		}
		if !task.Finished() {
			unfinished = append(unfinished, task)
			continue
		}
		if task.Status == models.InferenceTaskEndAborted ||
			task.Status == models.InferenceTaskEndInvalidated ||
			task.Status == models.InferenceTaskEndGroupRefund {
			failed = earlierTask(failed, task)
		}
	}

	if downloaded != nil || clientTask.Status == models.ClientTaskStatusSuccess {
		return clientTaskPhaseInfo{Phase: ClientTaskPhaseSuccess}
	}

	if len(unfinished) == 0 {
		if clientTask.Status == models.ClientTaskStatusFailed || failed != nil || len(tasks) > 0 {
			info := clientTaskPhaseInfo{Phase: ClientTaskPhaseFailed}
			if failed != nil {
				info.AbortReason = failed.AbortReason
				info.ErrorMessage = failed.ErrorMessage
			} else if clientTask.CreatorCancelled {
				// Cancellation before expansion has no Relay member.
				info.AbortReason = models.TaskAbortCreatorCancelled
			}
			return info
		}
		return clientTaskPhaseInfo{Phase: ClientTaskPhaseQueued}
	}

	var leading *models.InferenceTask
	leadingPhase := ""
	for _, task := range unfinished {
		phase := phaseFromInferenceStatus(task.Status)
		if leading == nil ||
			phaseRank(phase) > phaseRank(leadingPhase) ||
			(phase == leadingPhase &&
				(task.UpdatedAt.Before(leading.UpdatedAt) ||
					(task.UpdatedAt.Equal(leading.UpdatedAt) && task.ID < leading.ID))) {
			leading = task
			leadingPhase = phase
		}
	}
	if leading == nil {
		return clientTaskPhaseInfo{Phase: ClientTaskPhaseQueued}
	}

	info := clientTaskPhaseInfo{Phase: leadingPhase}
	if leadingPhase == ClientTaskPhaseRunning && leading.EstimatedCompletionAt != nil {
		info.EstimatedCompletionAt = leading.EstimatedCompletionAt
	}
	return info
}

func ApplyClientTaskPhase(clientTask *models.ClientTask, tasks []models.InferenceTask) {
	info := computeClientTaskPhase(*clientTask, tasks)
	clientTask.Phase = info.Phase
	clientTask.EstimatedCompletionAt = info.EstimatedCompletionAt
	clientTask.AbortReason = info.AbortReason
	clientTask.ErrorMessage = info.ErrorMessage
}
