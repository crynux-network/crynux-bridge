package taskengine

import (
	"context"
	"crynux_bridge/models"
	"crynux_bridge/relay"
	"encoding/json"
	"testing"
)

func completedMutation(t *testing.T, task *models.InferenceTask, operation models.TaskOperationType, outcome relay.BatchOutcome, message string) {
	t.Helper()
	encoded, err := json.Marshal(mutationOperationResult{Outcome: outcome, Error: message})
	if err != nil {
		t.Fatal(err)
	}
	task.OperationType = operation
	task.OperationStatus = models.TaskOperationStatusCompleted
	task.OperationResult = string(encoded)
}

func TestCreateRejectionPreservesErrorAcrossRepeats(t *testing.T) {
	engine, db := newTestEngine(t)
	client := models.Client{ClientId: "client"}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}
	logical := models.ClientTask{ClientID: client.ID, RepeatExpanded: true}
	if err := db.Create(&logical).Error; err != nil {
		t.Fatal(err)
	}
	first := models.InferenceTask{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "first"}
	second := models.InferenceTask{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "second", Status: models.InferenceTaskCreated}
	completedMutation(t, &first, models.TaskOperationCreate, relay.BatchOutcomePermanentError, "invalid base model")
	if err := db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if err := engine.applyOperationResult(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&first, first.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&logical, logical.ID).Error; err != nil {
		t.Fatal(err)
	}
	if first.Status != models.InferenceTaskEndAborted || first.AbortReason != models.TaskAbortReasonNone || first.ErrorMessage != "invalid base model" || first.TaskError != models.TaskErrorRelayCreateRejected {
		t.Fatalf("rejected repeat status=%d reason=%d task_error=%d message=%q", first.Status, first.AbortReason, first.TaskError, first.ErrorMessage)
	}
	if logical.Status != models.ClientTaskStatusRunning || logical.FailedCount != 1 {
		t.Fatalf("logical status=%q failed_count=%d", logical.Status, logical.FailedCount)
	}
	if err := db.Model(&second).Update("status", models.InferenceTaskResultDownloaded).Error; err != nil {
		t.Fatal(err)
	}
	if err := engine.recalculateClientTask(context.Background(), db, logical.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&logical, logical.ID).Error; err != nil {
		t.Fatal(err)
	}
	if logical.Status != models.ClientTaskStatusSuccess {
		t.Fatalf("logical status=%q", logical.Status)
	}
}

func TestVSSCreateRejectionPreservesSiblingStates(t *testing.T) {
	engine, db := newTestEngine(t)
	client := models.Client{ClientId: "client"}
	if err := db.Create(&client).Error; err != nil {
		t.Fatal(err)
	}
	logical := models.ClientTask{ClientID: client.ID, RepeatExpanded: true}
	if err := db.Create(&logical).Error; err != nil {
		t.Fatal(err)
	}
	members := []models.InferenceTask{
		{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "group", RelayChecked: true, RelayFound: true},
		{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "group", RelayChecked: true, RelayFound: true, TaskError: models.TaskErrorParametersValidationFailed, ErrorMessage: "unsupported parameter"},
		{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "group", Status: models.InferenceTaskPending},
	}
	completedMutation(t, &members[2], models.TaskOperationCreate, relay.BatchOutcomePermanentError, "invalid base model")
	if err := db.Create(&members).Error; err != nil {
		t.Fatal(err)
	}
	for i, status := range []models.TaskStatus{models.InferenceTaskScoreReady, models.InferenceTaskErrorReported} {
		if err := db.Model(&members[i]).Update("status", status).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := engine.applyOperationResult(context.Background(), members[2]); err != nil {
		t.Fatal(err)
	}
	var updated []models.InferenceTask
	if err := db.Where("task_id = ?", "group").Order("id").Find(&updated).Error; err != nil {
		t.Fatal(err)
	}
	if len(updated) != len(members) {
		t.Fatalf("group has %d members, want %d", len(updated), len(members))
	}
	for i := 0; i < 2; i++ {
		if updated[i].Status != members[i].Status || updated[i].TaskError != members[i].TaskError || updated[i].ErrorMessage != members[i].ErrorMessage || !updated[i].SiblingCancellationRequired {
			t.Fatalf("unexpected sibling state after create rejection: %+v", updated[i])
		}
	}
	rejected := updated[2]
	if rejected.Status != models.InferenceTaskEndAborted || rejected.AbortReason != models.TaskAbortReasonNone || rejected.TaskError != models.TaskErrorRelayCreateRejected || rejected.ErrorMessage != "invalid base model" {
		t.Fatalf("unexpected rejected member state: %+v", rejected)
	}

	completedMutation(t, &updated[1], models.TaskOperationCancel, relay.BatchOutcomeNotCancellable, "")
	if err := db.Model(&updated[1]).Updates(map[string]any{"operation_type": updated[1].OperationType, "operation_status": updated[1].OperationStatus, "operation_result": updated[1].OperationResult}).Error; err != nil {
		t.Fatal(err)
	}
	if err := engine.applyOperationResult(context.Background(), updated[1]); err != nil {
		t.Fatal(err)
	}
	var sibling models.InferenceTask
	if err := db.First(&sibling, updated[1].ID).Error; err != nil {
		t.Fatal(err)
	}
	if sibling.Status != members[1].Status || sibling.TaskError != members[1].TaskError || sibling.ErrorMessage != members[1].ErrorMessage || sibling.SiblingCancellationRequired {
		t.Fatalf("unexpected sibling state after cancellation refusal: %+v", sibling)
	}
	updated[1] = sibling
	if !validationGroupReady(updated) {
		t.Fatalf("legacy group validation readiness changed: statuses %d/%d/%d, abort reasons %d/%d/%d", updated[0].Status, updated[1].Status, updated[2].Status, updated[0].AbortReason, updated[1].AbortReason, updated[2].AbortReason)
	}
}

func TestVSSRejectedMemberRequiresConfirmedCancellation(t *testing.T) {
	for _, tc := range []struct {
		outcome relay.BatchOutcome
		reason  models.TaskAbortReason
	}{
		{relay.BatchOutcomeNotFound, models.TaskAbortReasonNone},
		{relay.BatchOutcomeNotCancellable, models.TaskAbortReasonNone},
		{relay.BatchOutcomeCancelled, models.TaskAbortCreatorCancelled},
		{relay.BatchOutcomeAlreadyCancelled, models.TaskAbortCreatorCancelled},
	} {
		t.Run(string(tc.outcome), func(t *testing.T) {
			engine, db := newTestEngine(t)
			ctx := context.Background()
			client := models.Client{ClientId: "client"}
			if err := db.Create(&client).Error; err != nil {
				t.Fatal(err)
			}
			logical := models.ClientTask{ClientID: client.ID, RepeatExpanded: true}
			if err := db.Create(&logical).Error; err != nil {
				t.Fatal(err)
			}
			members := make([]models.InferenceTask, 3)
			for i := range members {
				members[i] = models.InferenceTask{ClientID: client.ID, ClientTaskID: logical.ID, TaskType: models.TaskTypeVideo, TaskID: "group", RelayChecked: true}
			}
			completedMutation(t, &members[1], models.TaskOperationCreate, relay.BatchOutcomePermanentError, "first create error")
			completedMutation(t, &members[2], models.TaskOperationCreate, relay.BatchOutcomePermanentError, "second create error")
			if err := db.Create(&members).Error; err != nil {
				t.Fatal(err)
			}
			for i := 1; i < len(members); i++ {
				if err := engine.applyOperationResult(ctx, members[i]); err != nil {
					t.Fatal(err)
				}
			}
			var member models.InferenceTask
			if err := db.First(&member, members[2].ID).Error; err != nil {
				t.Fatal(err)
			}
			decision, err := engine.decideOperation(ctx, member)
			if err != nil || decision.operation != models.TaskOperationCancel {
				t.Fatalf("expected existing sibling cancellation, got %q, %v", decision.operation, err)
			}
			completedMutation(t, &member, models.TaskOperationCancel, tc.outcome, "")
			if err := db.Model(&member).Updates(map[string]any{"operation_type": member.OperationType, "operation_status": member.OperationStatus, "operation_result": member.OperationResult}).Error; err != nil {
				t.Fatal(err)
			}
			if err := engine.applyOperationResult(ctx, member); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&member, member.ID).Error; err != nil {
				t.Fatal(err)
			}
			if member.Status != models.InferenceTaskEndAborted || member.AbortReason != tc.reason || member.TaskError != models.TaskErrorRelayCreateRejected || member.ErrorMessage != "second create error" || member.SiblingCancellationRequired {
				t.Fatalf("unexpected member state after cancellation: %+v", member)
			}
		})
	}
}
