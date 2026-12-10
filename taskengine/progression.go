package taskengine

import (
	"context"
	"crynux_bridge/models"
	"crynux_bridge/relay"
	"crynux_bridge/tasktrace"
	"crynux_bridge/utils"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/vechain/go-ecvrf"
	"gorm.io/gorm"
)

type mutationOperationResult struct {
	Outcome relay.BatchOutcome `json:"outcome"`
	Error   string             `json:"error,omitempty"`
}

func (e *Engine) applyOperationResults(ctx context.Context) error {
	var tasks []models.InferenceTask
	if err := e.db.WithContext(ctx).
		Where("operation_status IN ?", []models.TaskOperationStatus{
			models.TaskOperationStatusCompleted,
			models.TaskOperationStatusFailed,
		}).
		Order("id ASC").
		Limit(e.config.OperationResultBatchSize).
		Find(&tasks).Error; err != nil {
		return err
	}
	for i := range tasks {
		if err := e.applyOperationResult(ctx, tasks[i]); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) applyOperationResult(ctx context.Context, task models.InferenceTask) error {
	err := e.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current models.InferenceTask
		if err := tx.First(&current, task.ID).Error; err != nil {
			return err
		}
		if current.OperationStatus == models.TaskOperationStatusFailed {
			if current.OperationUnknown && current.OperationType == models.TaskOperationValidate {
				if err := tx.Model(&models.InferenceTask{}).Where("task_id = ?", current.TaskID).Updates(map[string]any{
					"relay_checked":  false,
					"next_action_at": time.Now(),
				}).Error; err != nil {
					return err
				}
			}
			return tx.Model(&current).Updates(map[string]any{
				"operation_type":        models.TaskOperationNone,
				"operation_status":      models.TaskOperationStatusNone,
				"operation_started_at":  nil,
				"operation_result":      "",
				"operation_retry_count": gorm.Expr("operation_retry_count + ?", 1),
				"next_action_at":        time.Now().Add(e.config.RetryInterval),
			}).Error
		}

		switch current.OperationType {
		case models.TaskOperationSyncStatus:
			var status relay.BatchStatusItem
			if err := json.Unmarshal([]byte(current.OperationResult), &status); err != nil {
				return err
			}
			if err := e.applyRelayStatus(ctx, tx, &current, status); err != nil {
				return err
			}
		case models.TaskOperationCreate:
			var result mutationOperationResult
			if err := json.Unmarshal([]byte(current.OperationResult), &result); err != nil {
				return err
			}
			if result.Outcome == relay.BatchOutcomeCreated || result.Outcome == relay.BatchOutcomeAlreadyExists {
				if err := tx.Model(&current).Updates(map[string]any{
					"status":            models.InferenceTaskCreated,
					"relay_checked":     true,
					"relay_found":       true,
					"operation_unknown": false,
					"next_action_at":    time.Now(),
				}).Error; err != nil {
					return err
				}
			} else if result.Outcome == relay.BatchOutcomeTemporaryError {
				if err := tx.Model(&current).Update("next_action_at", time.Now().Add(e.config.RetryInterval)).Error; err != nil {
					return err
				}
			} else {
				message := result.Error
				if message == "" {
					message = fmt.Sprintf("Relay create rejected: %s", result.Outcome)
				}
				if err := tx.Model(&current).Updates(map[string]any{
					"status":         models.InferenceTaskEndAborted,
					"task_error":     models.TaskErrorRelayCreateRejected,
					"error_message":  message,
					"next_action_at": time.Now(),
				}).Error; err != nil {
					return err
				}
			}
		case models.TaskOperationValidate:
			var result mutationOperationResult
			if err := json.Unmarshal([]byte(current.OperationResult), &result); err != nil {
				return err
			}
			if result.Outcome == relay.BatchOutcomeValidated || result.Outcome == relay.BatchOutcomeAlreadyApplied {
				if err := tx.Model(&models.InferenceTask{}).Where("task_id = ?", current.TaskID).Updates(map[string]any{
					"validation_submitted": true,
					"next_action_at":       time.Now(),
				}).Error; err != nil {
					return err
				}
			} else if result.Outcome == relay.BatchOutcomeTemporaryError {
				if err := tx.Model(&current).Update("next_action_at", time.Now().Add(e.config.RetryInterval)).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Model(&models.InferenceTask{}).Where("task_id = ?", current.TaskID).Updates(map[string]any{
					"status":         models.InferenceTaskEndAborted,
					"next_action_at": time.Now(),
				}).Error; err != nil {
					return err
				}
			}
		case models.TaskOperationCancel:
			cancelUpdates := map[string]any{
				"sibling_cancellation_required": false,
				"next_action_at":                time.Now(),
			}
			if current.Status == models.InferenceTaskEndAborted {
				markCreatorCancelled := true
				if current.TaskError == models.TaskErrorRelayCreateRejected {
					var result mutationOperationResult
					if err := json.Unmarshal([]byte(current.OperationResult), &result); err != nil {
						return err
					}
					markCreatorCancelled = result.Outcome == relay.BatchOutcomeCancelled || result.Outcome == relay.BatchOutcomeAlreadyCancelled
				}
				if markCreatorCancelled {
					cancelUpdates["abort_reason"] = models.TaskAbortCreatorCancelled
				}
			}
			if err := tx.Model(&current).Updates(cancelUpdates).Error; err != nil {
				return err
			}
		case models.TaskOperationResult:
			if err := tx.Model(&current).Updates(map[string]any{
				"status":         models.InferenceTaskResultDownloaded,
				"next_action_at": time.Now(),
			}).Error; err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown operation type %q", current.OperationType)
		}

		if err := tx.Model(&models.InferenceTask{}).Where("id = ?", current.ID).Updates(map[string]any{
			"operation_type":       models.TaskOperationNone,
			"operation_status":     models.TaskOperationStatusNone,
			"operation_started_at": nil,
			"operation_result":     "",
			"operation_error":      "",
		}).Error; err != nil {
			return err
		}
		if err := e.scheduleSiblingCancellation(tx, &current); err != nil {
			return err
		}
		return e.recalculateClientTask(ctx, tx, current.ClientTaskID)
	})
	if err != nil {
		return err
	}
	var current models.InferenceTask
	if err := e.db.WithContext(ctx).First(&current, task.ID).Error; err != nil {
		return err
	}
	if err := e.RegisterTraceTasks(ctx, current.ClientTaskID); err != nil {
		return err
	}
	if current.Status != task.Status {
		tasktrace.RecordEvent(&current, "status_changed", map[string]any{
			"previous_status": task.Status,
			"operation":       task.OperationType,
		})
	}
	return nil
}

func (e *Engine) applyRelayStatus(ctx context.Context, tx *gorm.DB, task *models.InferenceTask, status relay.BatchStatusItem) error {
	if !status.Found {
		updates := map[string]any{
			"relay_checked":                 true,
			"relay_found":                   false,
			"operation_unknown":             false,
			"sibling_cancellation_required": false,
			"next_action_at":                time.Now(),
		}
		if task.Status != models.InferenceTaskPending {
			updates["status"] = models.InferenceTaskEndAborted
		}
		return tx.Model(task).Updates(updates).Error
	}

	now := time.Now()
	if task.Status == models.InferenceTaskEndAborted && task.SiblingCancellationRequired && !isChainTaskTerminal(status.Status) {
		return tx.Model(task).Updates(map[string]any{
			"relay_checked":     true,
			"relay_found":       true,
			"operation_unknown": false,
			"next_action_at":    now,
		}).Error
	}

	if status.Status == models.ChainTaskQueued {
		timedOut, err := e.heartbeatQueuedTimedOut(ctx, tx, task, now)
		if err != nil {
			return err
		}
		if timedOut {
			updates := map[string]any{
				"status":            models.InferenceTaskEndAborted,
				"abort_reason":      models.TaskAbortCreatorCancelled,
				"relay_checked":     true,
				"relay_found":       true,
				"operation_unknown": false,
				"next_action_at":    now,
			}
			if task.TaskIDCommitment != "" {
				updates["sibling_cancellation_required"] = true
			}
			if err := tx.Model(task).Updates(updates).Error; err != nil {
				return err
			}
			task.Status = models.InferenceTaskEndAborted
			task.AbortReason = models.TaskAbortCreatorCancelled
			if task.TaskIDCommitment != "" {
				task.SiblingCancellationRequired = true
			}
			return nil
		}
	}

	localStatus := relayStatusToLocal(status.Status)
	nextAction := statusSyncNextActionAt(
		now,
		localStatus,
		status.EstimatedExecutionCompletionAt,
		e.config.StatusPollInterval,
		e.config.ScanInterval,
		e.config.ExecutionPollAdvance,
		e.config.MaxExecutionPollInterval,
		e.config.ExecutionOverrunPollInterval,
	)
	updates := map[string]any{
		"status":                         localStatus,
		"abort_reason":                   status.AbortReason,
		"task_error":                     status.TaskError,
		"error_message":                  status.ErrorMessage,
		"sequence":                       status.Sequence,
		"relay_checked":                  true,
		"relay_found":                    true,
		"operation_unknown":              false,
		"selected_execution_gpu":         status.SelectedExecutionGPU,
		"selected_execution_gpu_vram":    status.SelectedExecutionGPUVram,
		"selected_execution_model_files": status.ExecutionModelFiles,
		"estimated_completion_at":        status.EstimatedExecutionCompletionAt,
		"result_available":               status.ResultAvailable,
		"next_action_at":                 nextAction,
	}
	if task.SiblingCancellationRequired && localStatus != models.InferenceTaskCreated {
		updates["sibling_cancellation_required"] = false
	}
	if err := tx.Model(task).Updates(updates).Error; err != nil {
		return err
	}
	task.Status = localStatus
	task.Sequence = status.Sequence
	task.AbortReason = status.AbortReason
	task.TaskError = status.TaskError
	task.ErrorMessage = status.ErrorMessage
	if task.SamplingSeed == "" && status.SamplingSeed != "" {
		return e.persistVRFAndMembers(ctx, tx, task, status)
	}
	return nil
}

func isChainTaskTerminal(status models.ChainTaskStatus) bool {
	switch status {
	case models.ChainTaskEndAborted,
		models.ChainTaskEndInvalidated,
		models.ChainTaskEndGroupRefund,
		models.ChainTaskEndSuccess,
		models.ChainTaskEndGroupSuccess:
		return true
	default:
		return false
	}
}

func (e *Engine) heartbeatQueuedTimedOut(ctx context.Context, tx *gorm.DB, task *models.InferenceTask, now time.Time) (bool, error) {
	if e.config.HeartbeatMaxQueuedDuration <= 0 {
		return false, nil
	}
	if now.Sub(task.CreatedAt) < e.config.HeartbeatMaxQueuedDuration {
		return false, nil
	}
	clientDBID, ok, err := e.resolveHeartbeatClientDBID(ctx, tx)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	return task.ClientID == clientDBID, nil
}

func (e *Engine) resolveHeartbeatClientDBID(ctx context.Context, db *gorm.DB) (uint, bool, error) {
	e.heartbeatClientMu.Lock()
	defer e.heartbeatClientMu.Unlock()
	if e.heartbeatClientResolved {
		return e.heartbeatClientDBID, e.heartbeatClientDBID != 0, nil
	}
	var client models.Client
	err := db.WithContext(ctx).Where("client_id = ?", HeartbeatClientID).First(&client).Error
	e.heartbeatClientResolved = true
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, nil
	}
	if err != nil {
		e.heartbeatClientResolved = false
		return 0, false, err
	}
	e.heartbeatClientDBID = client.ID
	return client.ID, true, nil
}

func (e *Engine) persistVRFAndMembers(
	ctx context.Context,
	tx *gorm.DB,
	task *models.InferenceTask,
	status relay.BatchStatusItem,
) error {
	seed, err := hexutil.Decode(status.SamplingSeed)
	if err != nil {
		return err
	}
	privateKey, err := hexutil.Decode("0x" + e.config.PrivateKey)
	if err != nil {
		return err
	}
	key := secp256k1.PrivKeyFromBytes(privateKey)
	vrfNumber, vrfProof, err := ecvrf.Secp256k1Sha256Tai.Prove(key.ToECDSA(), seed)
	if err != nil {
		return err
	}
	if utils.VrfNeedValidation(vrfNumber) && !executionAssigned(task.TaskType, status) {
		return nil
	}
	updates := map[string]any{
		"sampling_seed": status.SamplingSeed,
		"vrf_number":    hexutil.Encode(vrfNumber),
		"vrf_proof":     hexutil.Encode(vrfProof),
	}
	if err := tx.Model(task).Updates(updates).Error; err != nil {
		return err
	}
	if !utils.VrfNeedValidation(vrfNumber) {
		return nil
	}
	var count int64
	if err := tx.Model(&models.InferenceTask{}).Where("task_id = ?", task.TaskID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return nil
	}
	members, err := newVSSMembers(task, status, hexutil.Encode(vrfNumber), hexutil.Encode(vrfProof))
	if err != nil {
		return err
	}
	return tx.WithContext(ctx).Create(&members).Error
}

// executionAssigned reports whether Relay has frozen the primary task's execution
// resources that VSS members must reuse: the exact model files for every task
// type, and additionally the exact GPU for LLM tasks.
func executionAssigned(taskType models.ChainTaskType, status relay.BatchStatusItem) bool {
	if len(status.ExecutionModelFiles) == 0 {
		return false
	}
	return taskType != models.TaskTypeLLM || status.SelectedExecutionGPU != ""
}

// newVSSMembers builds the two additional validation members of a primary task.
// Members copy the primary TaskArgs with execution model revisions pinned into
// TaskArgs; LLM members also require the primary's exact GPU.
func newVSSMembers(task *models.InferenceTask, status relay.BatchStatusItem, vrfNumber, vrfProof string) ([]models.InferenceTask, error) {
	pinnedArgs, err := models.PinTaskArgsRevisions(task.TaskArgs, task.TaskType, status.ExecutionModelFiles)
	if err != nil {
		return nil, err
	}
	requiredGPU := task.RequiredGPU
	requiredGPUVram := task.RequiredGPUVram
	if task.TaskType == models.TaskTypeLLM {
		requiredGPU = status.SelectedExecutionGPU
		requiredGPUVram = status.SelectedExecutionGPUVram
	}
	now := time.Now()
	members := make([]models.InferenceTask, 2)
	for i := range members {
		members[i] = models.InferenceTask{
			ClientID:        task.ClientID,
			ClientTaskID:    task.ClientTaskID,
			TaskArgs:        pinnedArgs,
			TaskType:        task.TaskType,
			TaskModelIDs:    task.TaskModelIDs,
			TaskVersion:     task.TaskVersion,
			TaskFee:         task.TaskFee,
			MinVram:         task.MinVram,
			RequiredGPU:     requiredGPU,
			RequiredGPUVram: requiredGPUVram,
			TaskSize:        task.TaskSize,
			QuantizationKey: task.QuantizationKey,
			Timeout:         task.Timeout,
			QueueTimeout:    task.QueueTimeout,
			TaskID:          task.TaskID,
			SamplingSeed:    status.SamplingSeed,
			VRFNumber:       vrfNumber,
			VRFProof:        vrfProof,
			NextActionAt:    now,
		}
		nonce, commitment := models.GenerateTaskIDCommitment(task.TaskID)
		members[i].Nonce = nonce
		members[i].TaskIDCommitment = commitment
	}
	return members, nil
}

func (e *Engine) scheduleSiblingCancellation(tx *gorm.DB, task *models.InferenceTask) error {
	var current models.InferenceTask
	if err := tx.First(&current, task.ID).Error; err != nil {
		return err
	}
	if current.Status != models.InferenceTaskEndAborted {
		return nil
	}
	var count int64
	if err := tx.Model(&models.InferenceTask{}).Where("task_id = ?", current.TaskID).Count(&count).Error; err != nil {
		return err
	}
	if count != 3 {
		return nil
	}
	return tx.Model(&models.InferenceTask{}).
		Where("task_id = ? AND id <> ? AND status NOT IN ?", current.TaskID, current.ID, terminalStatuses()).
		Updates(map[string]any{
			"sibling_cancellation_required": true,
			"next_action_at":                time.Now(),
		}).Error
}

func relayStatusToLocal(status models.ChainTaskStatus) models.TaskStatus {
	switch status {
	case models.ChainTaskQueued:
		return models.InferenceTaskCreated
	case models.ChainTaskStarted:
		return models.InferenceTaskStarted
	case models.ChainTaskParametersUploaded:
		return models.InferenceTaskParamsUploaded
	case models.ChainTaskScoreReady:
		return models.InferenceTaskScoreReady
	case models.ChainTaskErrorReported:
		return models.InferenceTaskErrorReported
	case models.ChainTaskValidated, models.ChainTaskGroupValidated:
		return models.InferenceTaskValidated
	case models.ChainTaskEndAborted:
		return models.InferenceTaskEndAborted
	case models.ChainTaskEndInvalidated:
		return models.InferenceTaskEndInvalidated
	case models.ChainTaskEndGroupRefund:
		return models.InferenceTaskEndGroupRefund
	case models.ChainTaskEndSuccess, models.ChainTaskEndGroupSuccess:
		return models.InferenceTaskEndSuccess
	default:
		return models.InferenceTaskCreated
	}
}

func statusSyncNextActionAt(
	now time.Time,
	localStatus models.TaskStatus,
	estimatedCompletion *time.Time,
	statusPollInterval time.Duration,
	scanInterval time.Duration,
	executionPollAdvance time.Duration,
	maxExecutionPollInterval time.Duration,
	executionOverrunPollInterval time.Duration,
) time.Time {
	switch localStatus {
	case models.InferenceTaskScoreReady,
		models.InferenceTaskErrorReported,
		models.InferenceTaskEndSuccess:
		// Validation or result download is already required; do not wait another status poll.
		return now
	case models.InferenceTaskStarted, models.InferenceTaskParamsUploaded:
		if estimatedCompletion != nil {
			return executionStatusNextActionAt(
				now,
				*estimatedCompletion,
				scanInterval,
				executionPollAdvance,
				maxExecutionPollInterval,
				executionOverrunPollInterval,
			)
		}
	}
	return now.Add(statusPollInterval)
}

func executionStatusNextActionAt(
	now time.Time,
	estimatedCompletion time.Time,
	scanInterval time.Duration,
	executionPollAdvance time.Duration,
	maxExecutionPollInterval time.Duration,
	executionOverrunPollInterval time.Duration,
) time.Time {
	nextAction := estimatedCompletion.Add(-executionPollAdvance)
	maximum := now.Add(maxExecutionPollInterval)
	if nextAction.After(maximum) {
		nextAction = maximum
	}
	minimum := now.Add(scanInterval)
	if nextAction.Before(minimum) {
		return now.Add(executionOverrunPollInterval)
	}
	return nextAction
}

func terminalStatuses() []models.TaskStatus {
	return []models.TaskStatus{
		models.InferenceTaskEndAborted,
		models.InferenceTaskEndGroupRefund,
		models.InferenceTaskEndInvalidated,
		models.InferenceTaskEndSuccess,
		models.InferenceTaskResultDownloaded,
	}
}

func isReadyForValidation(status models.TaskStatus) bool {
	return status == models.InferenceTaskScoreReady || status == models.InferenceTaskErrorReported
}

func hasValidationTimeout(tasks []models.InferenceTask) bool {
	for i := range tasks {
		if tasks[i].Status == models.InferenceTaskEndAborted &&
			tasks[i].AbortReason == models.TaskAbortCreatorValidationTimeout {
			return true
		}
	}
	return false
}

func validationGroupReady(tasks []models.InferenceTask) bool {
	if len(tasks) != 3 || hasValidationTimeout(tasks) {
		return false
	}
	for i := range tasks {
		if !isReadyForValidation(tasks[i].Status) && tasks[i].Status != models.InferenceTaskEndAborted {
			return false
		}
	}
	return true
}

var errOperationNoLongerRequired = errors.New("operation no longer required")
