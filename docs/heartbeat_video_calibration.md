# Heartbeat Video Tasks for Execution-Time Fitting

This document specifies how Bridge video heartbeat entries MUST be composed so Relay can fit the video execution-time formula. Task creation and prompt mapping MUST follow [heartbeat_tasks.md](./heartbeat_tasks.md). Relay fitting, timeout, and coefficient storage MUST follow `crynux-relay/docs/task_execution_parameters.md`.

This document applies to video heartbeat entries. SD heartbeat entries MUST follow [heartbeat_sd_calibration.md](./heartbeat_sd_calibration.md). LLM heartbeat entries MUST follow [heartbeat_llm_calibration.md](./heartbeat_llm_calibration.md).

## Formula Inputs Heartbeat Controls

Relay fits:

```
actual_execution_seconds =
    video_overhead_seconds
    + seconds_per_video_unit * VideoUnits
```

`VideoUnits` is `resolved_width * resolved_height * num_frames * steps`.

Heartbeat MUST set `task_config.steps` on every video entry. When `width` and `height` are omitted, Heartbeat MUST write `832` and `480`. When `num_frames` is omitted, Heartbeat MUST write `81`. `dtype` MUST be `float16`, `bfloat16`, or `float32`.

Prompt text and frame images MUST NOT be the fields that separate two fitting classes of the same model configuration.

## Independent Workload Axis

Each video model configuration that heartbeat emits for fitting MUST share `type` `video`, `model`, `min_vram`, `dtype`, quantization identity, `width`, `height`, and `task_version`.

That configuration MUST contain at least two entries. Those entries MUST differ by `steps` or `num_frames`, and the resulting `VideoUnits` values MUST differ for the same model, GPU name, GPU VRAM, and dtype, so they update one Relay calibration record.
