# Task Engine

This document specifies the Bridge task-processing component used by the raw task API and heartbeat tasks.

## Responsibilities

TaskEngine is the Bridge component responsible for completing one logical task from submission through final result or final failure.

TaskEngine MUST provide:

- submission of one logical task;
- immediate return of the logical task identity for asynchronous APIs;
- reading the current task status;
- reading the final task result.

For each logical task, TaskEngine MUST:

- create and track the request-level `ClientTask`;
- expand the configured repeat attempts;
- submit every required task to Relay;
- create the additional members required by VSS;
- track Relay state for every repeat and VSS member;
- submit single-task or VSS group validation;
- download successful results;
- return the first successful result;
- determine final failure only after every possible result has failed;
- continue unfinished processing after Bridge restarts.

TaskEngine MUST also process heartbeat tasks through the same task lifecycle. API handlers MUST only authenticate requests, convert API input into a logical task submission, call TaskEngine creation and read methods, and convert TaskEngine output into the API response.

SDFT orchestration is outside TaskEngine and is specified in [sdft_tasks.md](./sdft_tasks.md). This TaskEngine implementation MUST NOT contain SDFT checkpoint inspection, continuation, retry, completion, timeout, input-upload, or result-download behavior. The existing SDFT APIs and processing code are outside this TaskEngine replacement and MUST remain unchanged.

## Component Boundary

Bridge MUST run one `TaskEngine` instance for one Bridge database. Multiple Bridge processes MUST NOT process tasks concurrently from the same database.

`TaskEngine` MUST provide task creation, task processing, task status reading, and result reading without depending on HTTP handlers or HTTP response types.

API handlers MUST own authentication, API-specific input conversion, and API-specific output conversion. They MUST NOT implement Relay polling, VSS group waiting, repeat-task waiting, result downloading, or `ClientTask` completion.

TaskEngine MUST NOT maintain in-memory completion waiters or send task-completion notifications.

All database operations for `ClientTask`, `InferenceTask`, task processing operations, and task result metadata MUST be implemented inside TaskEngine. API handlers MUST NOT read or write those records directly.

TaskEngine MUST expose methods for:

- creating one logical task;
- reading a logical task status;
- reading a logical task result.

The raw handlers and heartbeat component MUST call the same logical-task creation method. TaskEngine MUST use the same submission-creation path and MUST NOT branch on whether a submission came from an API or heartbeat. The raw status and result handlers MUST call TaskEngine read methods.

The raw task API MUST remain asynchronous:

1. `POST /v1/inference_tasks` MUST create and persist one logical `ClientTask` submission through `TaskEngine`.
2. The endpoint MUST return the persisted `ClientTask` without waiting for Relay execution.
3. Status and results MUST remain available through the raw task status and result endpoints.
4. The response MUST NOT contain an `InferenceTask` or a list of `InferenceTask` records.

`POST /v1/inference_tasks/batch` MUST create multiple logical `ClientTask` submissions in one request. Each item MUST use the same validation and `TaskEngine` creation path as `POST /v1/inference_tasks`. The response MUST contain one result per request item. One item failure MUST NOT roll back another successful item in the same batch. The batch MUST contain at least one item and at most 100 items.

`POST /v1/inference_tasks/batch/status` MUST return ClientTask status for a list of client task IDs owned by the authenticated client. The response MUST contain one result per requested ID in request order. A missing or foreign ID MUST appear as an item-level error and MUST NOT fail the whole batch. The batch MUST contain at least one ID and at most 100 IDs after request validation. Status reads MUST remain authorized after the API key's creation quota is exhausted.

`POST /v1/inference_tasks/:client_task_id/abort` MUST abort one logical `ClientTask` owned by the authenticated client through `TaskEngine.AbortClientTask`. `POST /v1/inference_tasks/batch/abort` MUST abort multiple client task IDs in one request with the same per-item semantics. Each batch MUST contain at least one ID and at most 100 IDs. Abort authorization MUST match status reads and MUST remain available after the API key's creation quota is exhausted. HTTP request cancellation MUST NOT trigger abort. Abort MUST NOT use VSS sibling cancellation in place of explicit per-commitment Relay creator cancel. The abort contract is specified in [task_lifecycle.md](./task_lifecycle.md).

Raw create and status responses MUST include a computed logical `phase` field on the `ClientTask` object. `phase` MUST be one of `queued`, `running`, `validating`, `uploading`, `finalizing`, `success`, or `failed`. When `status` is `running`, `phase` MUST be one of `queued`, `running`, `validating`, `uploading`, or `finalizing`. When `status` is `success`, `phase` MUST be `success`. When `status` is `failed`, `phase` MUST be `failed`. Create responses MUST set `phase` to `queued`. Status reads MUST derive `phase` from the current SD, LLM, and video `InferenceTask` members under the client task without returning those members. TaskEngine MUST select the furthest unfinished member by phase order `uploading` > `validating` > `running` > `queued`, with `EndSuccess` mapped to `finalizing`, and MUST treat single-task validation and the entire VSS path as `validating`. When the selected member is in `running` and has a stored estimated completion time, the response MUST include `estimated_completion_at`. When `phase` is `failed`, the response MUST include `error_message`. That field MUST be the Relay protocol `error_message` from the selected failed member when that field is non-empty. When the protocol message is empty, `error_message` MUST be the stable abort or failure reason string for that member. Relay queue expiration before node assignment returns `queue_timeout`. Expiration after assignment while waiting for a score or task error returns `execution_timeout`.

HTTP request cancellation MUST NOT stop persisted task processing or cancel the Relay task.

## Submission and Repeat Expansion

A raw or heartbeat submission MUST represent one logical task. Its caller MUST pass that submission to the common TaskEngine creation method and MUST NOT create repeat tasks itself.

TaskEngine's logical-task submission MAY contain an optional `repeat_num` for Bridge-internal callers. When `repeat_num` is present, TaskEngine MUST use that value. When it is absent, TaskEngine MUST use `task.repeat_num` from Bridge configuration. The selected value MUST be greater than `0`.

TaskEngine's task-creation method MUST execute the database transaction that creates exactly one `ClientTask` for the submission. The `ClientTask` MUST persist the normalized task specification, selected `repeat_num`, repeat-expansion state, and `next_action_at`. The method MUST NOT create an `InferenceTask`.

For a raw API submission, the API handler MUST pass the authenticated API key identity to TaskEngine. TaskEngine MUST apply the API-key usage update in the same transaction as the `ClientTask` creation.

The main loop MUST select unexpanded `ClientTask` records whose status is `running` and whose `next_action_at` is due. It MUST create the effective `repeat_num` primary `InferenceTask` rows and mark repeat expansion complete in one database transaction. If the transaction fails, no primary task or expansion-state change may remain, and the main loop MUST schedule another attempt. A `ClientTask` that is not `running` MUST NOT be expanded.

After successful repeat expansion, the main loop MUST clear the task specification stored temporarily on `ClientTask`. Every primary `InferenceTask` MUST retain the complete task specification required for Relay processing.

Each repeat primary MUST:

- have a distinct `TaskID`, nonce, and task commitment;
- contain the same submitted task arguments and execution requirements;
- reference the same `ClientTaskID`;
- enter scheduling with `next_action_at` set to the current time.

Raw handlers MUST build TaskEngine submissions without setting `repeat_num`, so TaskEngine uses `task.repeat_num`. Heartbeat task submissions MUST explicitly set `repeat_num` to `1`. SDFT round creation MUST use `repeat_num` equal to `1`.

Repeat expansion is Bridge reliability fan-out. It MUST NOT decide whether validation runs, how many validation members exist, or how scores are compared. VSS expansion is separate from repeat expansion. After Relay returns the sampling seed for a primary, TaskEngine MUST calculate the VRF result and create two additional VSS members when validation is required. Whether VSS runs and how many members it creates MUST follow the protocol and VRF result, not `repeat_num`.

The external API MUST expose only the logical task:

- raw task creation MUST return one `ClientTaskID`;
- raw status MUST return logical task state without returning internal repeat or VSS members;
- raw result APIs MUST return the first successfully downloaded result under that `ClientTaskID`;
- repeat primary IDs and VSS membership MUST remain internal processing details.

## Persisted Scheduling State

The Bridge database MUST be the only source of task scheduling state used by the main loop. API handlers and the heartbeat component MUST call TaskEngine methods, and those methods MUST commit logical task submissions without notifying the main loop. Request workers MUST persist their output without sending operation-completed notifications to the main loop.

Each unexpanded `ClientTask` MUST persist:

- the normalized task specification;
- the effective `repeat_num`;
- whether repeat expansion is complete;
- `next_action_at`;
- the latest repeat-expansion error.

Each `InferenceTask` MUST persist:

- its existing local lifecycle state;
- `next_action_at`;
- the current I/O operation type;
- the current I/O operation state;
- the I/O operation start time;
- the I/O operation result;
- the I/O operation error;
- retry information required to calculate the next action time.

The I/O operation state MUST distinguish:

- no operation;
- running;
- completed;
- failed.

A newly committed `ClientTask`, primary task, or VSS member MUST set `next_action_at` to the current time.

TaskEngine MUST use these indexes:

- `(repeat_expanded, next_action_at, id)` for logical tasks awaiting repeat expansion;
- `(operation_status, next_action_at, id)` for due tasks;
- `(operation_status, id)` for completed and failed operations;
- `(task_id, sequence, id)` for VSS groups;
- `(client_task_id, status, id)` for client-task completion.

TaskEngine MUST query due tasks with indexed limits. It MUST NOT load all unfinished tasks, use `OFFSET` pagination over a changing unfinished set, or keep one long-running goroutine per task.

## Main Loop

TaskEngine task submission and TaskEngine background processing are separate parts of the same component:

- `TaskEngine.CreateTask` MUST run synchronously for the API call. It MUST persist only the logical `ClientTask` submission before returning.
- Before persisting the submission, `TaskEngine.CreateTask` MUST rewrite Hugging Face model name fields in `TaskArgs` with `NormalizeModelName` (lowercase repository names; `http://` and `https://` values unchanged). For an Image task this MUST rewrite `base_model` (string form or `base_model.name`), `lora.model`, `controlnet.model`, `refiner.model`, `unet`, `vae`, `textual_inversion`, and every `components.*.repo`. For an LLM task this MUST rewrite `model`. For an SDFT task this MUST rewrite `model.name`. For a video task this MUST rewrite `base_model.name`, every `components.*.repo`, and every `loras[*].model`. It MUST then recompute `task_model_ids` from the normalized `TaskArgs`. API, heartbeat, and SDFT callers MAY submit mixed-case repository names; Bridge MUST NOT depend on caller or config casing for correctness.
- The main loop MUST create every repeat primary from that persisted submission.
- The main loop MUST process every repeat primary through the same lifecycle.
- The main loop MUST create VSS members later because VSS selection is known only after Relay returns the primary task's sampling seed.

TaskEngine MUST run one main processing loop. Only this loop may:

- decide the next operation for a task;
- change local task lifecycle fields;
- create every repeat primary;
- process every repeat primary and every VSS member;
- create VSS members;
- decide whether a VSS group is ready;
- decide whether to submit single-task or group validation;
- update `ClientTask.Status` and `ClientTask.FailedCount`;
- calculate retry time and `next_action_at`.

Each iteration MUST execute these steps in order:

1. Select a bounded batch of unexpanded `ClientTask` records whose `next_action_at` is due.
2. Create all repeat primaries for each selected logical task in one transaction.
3. Select a bounded batch of tasks whose operation state is completed or failed.
4. Apply those operation results to local lifecycle state.
5. Recalculate affected VSS groups and client tasks.
6. Clear the applied operation fields and persist the next action time.
7. Determine available capacity in each request worker pool.
8. Select a bounded batch of tasks whose operation state is empty and whose `next_action_at` is due.
9. Decide the next operation for each selected task.
10. Persist the operation type, running state, and start time before submitting work.
11. Submit only as many operations as the corresponding worker pool can accept.
12. Wait for `task_scan_interval` before beginning the next iteration.

The loop MUST NOT receive `TaskCommitted` or `OperationCompleted` events.

`task_scan_interval` MUST bound:

- the time before a newly committed task is discovered;
- the time before a completed I/O result is applied;
- the time before a due Relay status query is submitted.

An idle iteration MUST issue only bounded indexed queries. Its query cost MUST NOT grow linearly with the total number of unfinished tasks.

```mermaid
flowchart TD
    RawAPI[Raw task API] --> TaskEngineAPI[TaskEngine methods]
    Heartbeat[Heartbeat creation] --> TaskEngineAPI
    TaskEngineAPI --> CreateTx[Persist logical ClientTask]
    CreateTx --> DB[(Bridge database)]

    MainLoop[TaskEngine main loop] --> ExpansionQuery[Read unexpanded ClientTask]
    DB --> ExpansionQuery
    ExpansionQuery --> CreateRepeats[Create all repeat primaries]
    CreateRepeats --> DB

    MainLoop --> ResultQuery[Read completed and failed operations]
    DB --> ResultQuery
    ResultQuery --> ApplyResult[Apply lifecycle changes serially]
    ApplyResult --> Recalculate[Recalculate VSS group and ClientTask]
    Recalculate --> DB

    MainLoop --> DueQuery[Read due tasks by next_action_at]
    DB --> DueQuery
    DueQuery --> Decide[Decide next operation]
    Decide --> MarkRunning[Persist running operation]
    MarkRunning --> DB
    MarkRunning --> IOWorkers[Bounded request workers]
    IOWorkers --> WriteResult[Write operation result]
    WriteResult --> DB
    DB --> MainLoop
```

## Request Workers

TaskEngine MUST use bounded request workers for:

- Relay batch task creation;
- Relay batch status queries;
- Relay batch validation;
- Relay batch cancellation;
- whole-task result download.

One request worker MUST execute one bounded Relay request. A create, status, validation, or cancellation request MAY contain multiple independent task operations. A result-download request MUST return the single JSON result for one LLM task, all result images for one SD task, or the single MP4 result for one video task and MUST NOT contain results from another task.

A request worker MUST execute only its assigned external request. It MUST NOT change task lifecycle state, VSS group state, or client-task state. For a batch response, it MUST write a completed or failed operation result for every task or validation unit in the request and then finish. It MUST NOT notify the main loop.

Create, status, validation, cancellation, and result-download operations MUST each use an independently bounded worker pool. Capacity used by one operation type MUST NOT reduce the configured worker capacity of another operation type.

One task MUST have at most one running I/O operation. The main loop MUST NOT start another operation for that task until the current worker has written completed or failed.

Every external operation MUST use an explicit context timeout. An operation implementation MUST NOT contain an unbounded retry loop. A transient failure MUST be written as a failed operation; the main loop MUST schedule any retry.

The worker wrapper MUST recover a panic and write a failed operation. Normal return, context timeout, and recovered panic MUST all produce completed or failed operation state.

If writing the operation result fails, the worker MUST retry that database write while the Bridge process context remains active. It MUST NOT silently exit while the operation remains running.

## Process Restart

When the Bridge process exits, all of its request workers cease to exist. On startup, TaskEngine MUST treat every persisted running operation as interrupted.

Before retrying an interrupted external write, TaskEngine MUST reconcile every affected task with Relay batch status:

- interrupted task creation MUST query Relay by commitment before including the task in another create batch;
- interrupted validation MUST query every affected task before including the validation unit in another validation batch;
- interrupted sibling cancellation MUST query the sibling before including it in another cancellation batch;
- interrupted result download MUST query Relay success state before downloading again.

If Relay confirms the external operation already took effect, TaskEngine MUST continue from Relay's current state. If Relay confirms it did not take effect and the current state still requires that operation, TaskEngine MUST submit the operation again.

An LLM result download MUST write `0.json` to a temporary file and rename it only after the complete response succeeds. An SD result download with `TaskSize = 1` MUST write the streamed `0.png` under a temporary task directory and rename that directory to the final result path after the file is present and non-empty. An SD result download with `TaskSize > 1` MUST write the streamed ZIP archive and extracted images under a temporary task directory, verify every expected numeric image index and reject every unexpected archive path, then rename the temporary directory to the final result path. A video result download MUST use `TaskSize = 1`, write the streamed `0.mp4` under a temporary task directory, and rename that directory to the final result path after the file is present and non-empty. Startup MUST ignore or delete incomplete temporary files and directories.

Raw result download endpoints MUST match the downloaded artifact type: `GET /v1/inference_tasks/{client_task_id}/images/{index}` for SD PNG results, `GET /v1/inference_tasks/{client_task_id}/llm` for LLM JSON results, and `GET /v1/inference_tasks/{client_task_id}/video` for video MP4 results.

## Relay Status Synchronization

Relay task state MUST remain authoritative after Relay accepts a task.

Bridge and Relay MUST provide a signed batch status API. The request MUST contain a bounded, deduplicated list of task commitments for one creator.

The response for each commitment MUST contain only the fields required by TaskEngine:

- task status;
- abort reason;
- task error;
- sequence;
- sampling seed;
- selected execution GPU name and GPU VRAM when available;
- selected execution model file entries when available;
- estimated execution completion time when Relay has assigned the exact execution GPU;
- result availability;
- not-found state.

The response MUST NOT include task arguments. It MUST preserve request order and MUST return the same not-found representation for an absent task and a task owned by another creator.

TaskEngine MUST group due status queries by creator and split them by the Relay batch limit. A batch-status request worker MUST write one operation result for each task in the batch. The main loop MUST apply each task's result independently on the next iteration.

Relay MUST calculate the estimated execution completion time from the task start time and the exact-GPU execution estimate used as the input to Relay's execution deadline calculation. Bridge MUST NOT duplicate Relay's execution-time formula.

TaskEngine MUST use shorter status intervals while waiting for node assignment, required VSS-member creation, VSS readiness, validation, or result availability.

When a status synchronization result sets the local task to `ScoreReady`, `ErrorReported`, or `EndSuccess` (including Relay `EndGroupSuccess`, which maps to local `EndSuccess`), TaskEngine MUST set `next_action_at` to the current time. The same main-loop iteration MUST be allowed to decide validation or result download without waiting an additional `status_poll_interval`. Other non-execution statuses MUST continue to use `status_poll_interval`.

After Relay has assigned the exact execution GPU and TaskEngine has created every required VSS member, TaskEngine MUST set:

```text
target = estimated_execution_completion_time - execution_poll_advance
next_action_at = min(target, current_time + max_execution_poll_interval)
if next_action_at < current_time + task_scan_interval:
    next_action_at = current_time + execution_overrun_poll_interval
```

TaskEngine MUST NOT poll that task again before `next_action_at`. If Relay still reports an execution state at that time, TaskEngine MUST use `execution_overrun_poll_interval` until Relay reports the next state.

`execution_poll_advance`, `max_execution_poll_interval`, `execution_overrun_poll_interval`, batch size, scan interval, and the separate create, status, validation, cancellation, and result-download worker limits MUST be configurable.

## Relay Batch Mutations

TaskEngine MUST group due create, validation, and cancellation operations by creator and operation type, split them by the corresponding Relay batch limit, and submit one request job per resulting batch. Create batches MUST also stay below a 24 MiB estimated body-size limit based on each item's `task_args` length plus a fixed per-item overhead, so the Relay create request remains under Relay `http.max_body_bytes`. When one item alone exceeds 24 MiB and the current batch is empty, TaskEngine MUST send that item as a single-item create batch. It MUST NOT wait beyond the next normal main-loop iteration to fill a partially populated batch.

Relay batch mutations MUST report an independent outcome for every item. TaskEngine MUST apply:

- `created`, `already_exists`, `validated`, `already_applied`, `cancelled`, and `already_cancelled` as successful operation results;
- permanent input, ownership, commitment-conflict, invalid-proof, and invalid-state outcomes as failed operation results that are not automatically retried;
- temporary Relay or infrastructure outcomes as failed operation results with a persisted retry time.

Loss of an HTTP response, request timeout, process interruption, or a whole-request server error leaves every affected mutation outcome unknown. TaskEngine MUST use batch status to reconcile those tasks before retrying the mutation. It MUST retry only items whose current Relay state confirms that the requested mutation did not take effect and is still required.

One create batch MAY partially succeed. Each item MUST retain its own Relay transaction, task fee charge, and response outcome. TaskEngine MUST NOT roll back or locally fail successful items because another item failed.

One validation batch MAY contain independent single-task and three-member VSS validation units. Each unit MUST retain its existing atomic validation boundary. TaskEngine MUST store the batch operation on the deterministic owner of each unit and MUST apply each unit's result independently.

One cancellation batch MAY partially succeed. Sibling cancellation remains best effort; a `not_cancellable`, `not_found`, or permanent rejection outcome MUST finish that cancellation operation and MUST NOT delay client-task completion.

When TaskEngine aborts a heartbeat task for the queued wait limit in [heartbeat_tasks.md](./heartbeat_tasks.md), it MUST set local `EndAborted` with `TaskAbortCreatorCancelled` before or when scheduling Relay cancellation. Status synchronization MUST NOT overwrite that local `EndAborted` with a non-terminal Relay status while `sibling_cancellation_required` remains set. Completing the cancellation operation MUST clear `sibling_cancellation_required` and MUST keep the local task `EndAborted` with `TaskAbortCreatorCancelled` for every cancel outcome, including `not_cancellable`, `not_found`, and permanent rejection.

## Task Progression

For each due task, the main loop MUST use the following rules:

1. A local `Pending` task without confirmed Relay state MUST query Relay when it already has a commitment.
2. If Relay does not contain the commitment, the next operation MUST create the Relay task.
3. If Relay contains the task, TaskEngine MUST synchronize Relay state before taking another lifecycle action.
4. Sequence, sampling seed, VRF proof, and VRF number MUST be persisted before validation.
5. When VRF selects VSS validation for an LLM task, TaskEngine MUST wait until batch status returns the primary task's selected execution GPU name, GPU VRAM, and execution model file entries. It MUST create exactly two additional members in the same database transaction that persists the primary task's VRF data. Both members MUST set `RequiredGPU` and `RequiredGPUVram` to that exact GPU variant and MUST create with TaskArgs that pin those exact model file revisions.
6. When VRF selects VSS validation for a non-LLM task, TaskEngine MUST wait until batch status returns the primary task's execution model file entries. It MUST create exactly two additional members in the same database transaction that persists the primary task's VRF data. Both members MUST retain the primary task's submitted GPU requirements and MUST create with TaskArgs that pin those exact model file revisions.
7. A task waiting for Relay progress MUST receive a new `next_action_at`; the current iteration MUST not block on that task.
8. A single task reaching `ScoreReady` or `ErrorReported` MUST schedule single-task validation.
9. A VSS group meeting the group readiness rules MUST schedule exactly one group-validation operation.
10. A Relay success terminal state MUST schedule one whole-task result download.
11. A completed LLM JSON download, completed and verified SD image archive download, or completed and verified video `0.mp4` download MUST set local `ResultDownloaded`.
12. A Relay non-success terminal state MUST stop active processing and trigger client-task recalculation.

## VSS Groups

The three VSS members MUST execute as independent Relay tasks. Bounded workers MUST allow their create and status operations to run concurrently.

LLM generation is deterministic only within the same GPU variant. A numerical difference produced by another GPU variant can change one generated token, and that token becomes input to the remainder of the generation. Relay compares LLM validation scores by exact equality, so such a difference can cause an honest node to be invalidated. All three members of an LLM VSS group MUST therefore execute on the primary member's selected execution GPU variant. The two additional members MUST set that GPU name and GPU VRAM as their exact `RequiredGPU` and `RequiredGPUVram` requirements. TaskEngine MUST obtain that immutable task execution data from Relay batch status and MUST NOT query the mutable node record separately.

The two additional members of every VSS group MUST copy the primary task's TaskArgs and MUST write each primary execution model file's revision into the matching TaskArgs field by repository and format: LLM `revision`, or Image and video `base_model.revision` / `components.*.revision`. When matching an execution model file to a TaskArgs field, Bridge MUST compare repository names after `NormalizeModelName` on both sides and MUST compare format by exact equality. Bridge create requests to Relay MUST NOT send `task_version`, `task_model_ids`, `task_size`, or `required_model_files`. Relay derives those values from TaskArgs.

Before submitting group validation for three members, TaskEngine MUST confirm that every member that started execution recorded the same set of execution model file entries, compared independent of order. A member that reached a ready status without recorded entries MUST fail the check. An `EndAborted` member that never recorded entries MUST be ignored by the check. When the check fails, TaskEngine MUST NOT submit validation to Relay and MUST complete the validation operation with a permanent error, so the group is not reported as successful.

The main loop MUST evaluate a VSS group by loading all members with the same `TaskID`. A member worker MUST NOT query or update its siblings.

The group MUST have exactly one validation operation owner. The owner MUST be selected deterministically from persisted member order. The operation result MUST be stored on that owner; the next main-loop iteration MUST load the whole group before applying the result.

`ScoreReady`, `ErrorReported`, and eligible `EndAborted` members MUST retain their existing group-validation behavior. `TaskAbortCreatorValidationTimeout` on any member MUST prevent group validation.

Sibling cancellation MUST remain best effort and MUST be scheduled as separate task operations that MAY share one Relay batch request. Cancellation success or failure MUST NOT block client-task completion.

## Repeat Tasks and ClientTask Completion

Each repeat primary MUST remain an independent Relay task with a distinct `TaskID`. All repeat primaries and their VSS members MUST share one `ClientTaskID`.

Bounded workers MUST allow repeat primaries to create, synchronize, validate, and download concurrently.

After a task reaches a local terminal state or `ResultDownloaded`, the main loop MUST recalculate its `ClientTask` in one database transaction:

- the first `ResultDownloaded` member MUST set the client task to success;
- one failed repeat or VSS group MUST NOT fail the client task while another member remains unfinished;
- the client task MUST fail only when all members are finished and none reached `ResultDownloaded`;
- success MUST take precedence over failure.

Startup MUST recalculate every `Running` ClientTask that already has locally finished members.

## Heartbeat

Bridge MUST run a heartbeat component independently from TaskEngine. The heartbeat component MUST own its creation goroutine, creation schedule, hourly limit, total in-flight limit, batch size, weighted selection, and per-model-and-quantization pending limit. For each selected entry, it MUST convert the entry into a normalized logical task submission and call the same TaskEngine creation method used by raw submissions.

TaskEngine MUST NOT define a heartbeat task type, heartbeat creation method, heartbeat scheduling rule, or heartbeat lifecycle branch. It MUST process submissions created by the heartbeat component only as standard logical tasks.

The heartbeat component MUST set `repeat_num` to `1` and call the common creation method. The method MUST receive the same normalized submission structure used by every other caller and apply the standard `ClientTask` persistence, repeat-expansion, scheduling, and `InferenceTask` processing behavior.
