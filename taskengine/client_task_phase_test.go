package taskengine

import (
	"crynux_bridge/models"
	"testing"
	"time"
)

func TestComputeClientTaskPhaseQueuedWithoutMembers(t *testing.T) {
	info := computeClientTaskPhase(models.ClientTask{Status: models.ClientTaskStatusRunning}, nil)
	if info.Phase != ClientTaskPhaseQueued {
		t.Fatalf("phase = %s, want queued", info.Phase)
	}
}

func TestComputeClientTaskPhaseSingleTaskProgression(t *testing.T) {
	cases := []struct {
		status models.TaskStatus
		phase  string
	}{
		{models.InferenceTaskCreated, ClientTaskPhaseQueued},
		{models.InferenceTaskStarted, ClientTaskPhaseRunning},
		{models.InferenceTaskScoreReady, ClientTaskPhaseValidating},
		{models.InferenceTaskValidated, ClientTaskPhaseUploading},
		{models.InferenceTaskEndSuccess, ClientTaskPhaseFinalizing},
		{models.InferenceTaskResultDownloaded, ClientTaskPhaseSuccess},
	}
	for _, tc := range cases {
		info := computeClientTaskPhase(
			models.ClientTask{Status: models.ClientTaskStatusRunning},
			[]models.InferenceTask{{Status: tc.status}},
		)
		if info.Phase != tc.phase {
			t.Fatalf("status %d phase = %s, want %s", tc.status, info.Phase, tc.phase)
		}
	}
}

func TestComputeClientTaskPhaseRunningIncludesEstimatedCompletion(t *testing.T) {
	eta := time.Unix(1_700_000_000, 0).UTC()
	info := computeClientTaskPhase(
		models.ClientTask{Status: models.ClientTaskStatusRunning},
		[]models.InferenceTask{{
			Status:                models.InferenceTaskStarted,
			EstimatedCompletionAt: &eta,
		}},
	)
	if info.Phase != ClientTaskPhaseRunning {
		t.Fatalf("phase = %s, want running", info.Phase)
	}
	if info.EstimatedCompletionAt == nil || !info.EstimatedCompletionAt.Equal(eta) {
		t.Fatalf("estimated_completion_at = %v, want %v", info.EstimatedCompletionAt, eta)
	}
}

func TestComputeClientTaskPhaseRepeatPicksFurthest(t *testing.T) {
	info := computeClientTaskPhase(
		models.ClientTask{Status: models.ClientTaskStatusRunning},
		[]models.InferenceTask{
			{RootModel: models.RootModel{ID: 1}, Status: models.InferenceTaskCreated},
			{RootModel: models.RootModel{ID: 2}, Status: models.InferenceTaskValidated},
			{RootModel: models.RootModel{ID: 3}, Status: models.InferenceTaskStarted},
		},
	)
	if info.Phase != ClientTaskPhaseUploading {
		t.Fatalf("phase = %s, want uploading", info.Phase)
	}
}

func TestComputeClientTaskPhaseVSSMapsToValidating(t *testing.T) {
	info := computeClientTaskPhase(
		models.ClientTask{Status: models.ClientTaskStatusRunning},
		[]models.InferenceTask{
			{RootModel: models.RootModel{ID: 1}, TaskID: "vss", Status: models.InferenceTaskScoreReady},
			{RootModel: models.RootModel{ID: 2}, TaskID: "vss", Status: models.InferenceTaskStarted},
			{RootModel: models.RootModel{ID: 3}, TaskID: "vss", Status: models.InferenceTaskCreated},
		},
	)
	if info.Phase != ClientTaskPhaseValidating {
		t.Fatalf("phase = %s, want validating", info.Phase)
	}
}

func TestComputeClientTaskPhaseFailedUsesAbortReason(t *testing.T) {
	for _, reason := range []models.TaskAbortReason{1, 3, 6, 11, 12, 13} {
		info := computeClientTaskPhase(
			models.ClientTask{Status: models.ClientTaskStatusFailed},
			[]models.InferenceTask{{
				Status:      models.InferenceTaskEndAborted,
				AbortReason: reason,
				TaskError:   models.TaskErrorParametersValidationFailed,
			}},
		)
		if info.Phase != ClientTaskPhaseFailed || info.AbortReason != reason || info.ErrorMessage != "" {
			t.Errorf("reason %d: unexpected failure %+v", reason, info)
		}
	}
}

func TestNoSyntheticFailureForMissingRelayReason(t *testing.T) {
	for _, status := range []models.TaskStatus{models.InferenceTaskEndInvalidated, models.InferenceTaskEndGroupRefund, models.InferenceTaskEndAborted} {
		info := computeClientTaskPhase(models.ClientTask{}, []models.InferenceTask{{Status: status}})
		if info.Phase != ClientTaskPhaseFailed || info.AbortReason != 0 || info.ErrorMessage != "" {
			t.Fatalf("status %d: %+v", status, info)
		}
	}
}

func TestComputeClientTaskPhaseFailedForwardsProtocolErrorMessage(t *testing.T) {
	const protocolMessage = "pipeline does not support strength"
	info := computeClientTaskPhase(
		models.ClientTask{Status: models.ClientTaskStatusFailed},
		[]models.InferenceTask{{
			Status:       models.InferenceTaskEndAborted,
			AbortReason:  models.TaskAbortErrorReported,
			ErrorMessage: protocolMessage,
		}},
	)
	if info.Phase != ClientTaskPhaseFailed {
		t.Fatalf("phase = %s, want failed", info.Phase)
	}
	if info.AbortReason != models.TaskAbortErrorReported || info.ErrorMessage != protocolMessage {
		t.Fatalf("error_message = %s, want %s", info.ErrorMessage, protocolMessage)
	}
}

func TestClientTaskForwardsReasonIndependentlyOfReport(t *testing.T) {
	client := models.ClientTask{Status: models.ClientTaskStatusFailed}
	ApplyClientTaskPhase(&client, []models.InferenceTask{{
		Status: models.InferenceTaskEndAborted, AbortReason: models.TaskAbortIncorrectResult,
		TaskError: models.TaskErrorParametersValidationFailed, ErrorMessage: "unsupported argument",
	}})
	if client.AbortReason != 3 || client.ErrorMessage != "unsupported argument" {
		t.Fatal("lost reason or node report")
	}
	client.Status = models.ClientTaskStatusSuccess
	ApplyClientTaskPhase(&client, nil)
	if client.AbortReason != 0 || client.ErrorMessage != "" {
		t.Fatal("stale failure")
	}
}

func TestComputeClientTaskPhaseSuccessFromDownloaded(t *testing.T) {
	info := computeClientTaskPhase(
		models.ClientTask{Status: models.ClientTaskStatusRunning},
		[]models.InferenceTask{
			{RootModel: models.RootModel{ID: 1}, Status: models.InferenceTaskResultDownloaded},
			{RootModel: models.RootModel{ID: 2}, Status: models.InferenceTaskStarted},
		},
	)
	if info.Phase != ClientTaskPhaseSuccess {
		t.Fatalf("phase = %s, want success", info.Phase)
	}
}

func TestApplyClientTaskPhaseWritesFields(t *testing.T) {
	eta := time.Unix(1_700_000_100, 0).UTC()
	clientTask := models.ClientTask{Status: models.ClientTaskStatusRunning}
	ApplyClientTaskPhase(&clientTask, []models.InferenceTask{{
		Status:                models.InferenceTaskStarted,
		EstimatedCompletionAt: &eta,
	}})
	if clientTask.Phase != ClientTaskPhaseRunning {
		t.Fatalf("phase = %s, want running", clientTask.Phase)
	}
	if clientTask.EstimatedCompletionAt == nil || !clientTask.EstimatedCompletionAt.Equal(eta) {
		t.Fatalf("estimated_completion_at = %v, want %v", clientTask.EstimatedCompletionAt, eta)
	}
}
