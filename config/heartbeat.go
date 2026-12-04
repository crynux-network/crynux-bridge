package config

import (
	"bytes"
	"crynux_bridge/utils"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// HeartbeatRawJSONPresent reports whether raw holds a non-empty, non-null JSON value.
func HeartbeatRawJSONPresent(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false
	}
	return true
}

func heartbeatRawJSONPresent(raw json.RawMessage) bool {
	return HeartbeatRawJSONPresent(raw)
}

func heartbeatJSONArrayLen(raw json.RawMessage) (int, error) {
	if !heartbeatRawJSONPresent(raw) {
		return 0, nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return 0, fmt.Errorf("must be a JSON array")
	}
	return len(arr), nil
}

const HeartbeatRandPlaceholder = "{{hb_rand}}"

func validateHeartbeatTasksConfig(appConfig *AppConfig) error {
	if appConfig.Task.HeartbeatTasks.MaxQueuedDuration < 0 {
		return fmt.Errorf("task.heartbeat_tasks.max_queued_duration must not be negative")
	}
	for i, task := range appConfig.Task.HeartbeatTasks.Tasks {
		if task.Ratio > 0 && task.MaxPendingTasks == 0 {
			return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: max_pending_tasks must be > 0 when ratio > 0", i)
		}
		taskType := strings.ToLower(task.Type)
		switch taskType {
		case "llm":
			if task.MaxNewTokens == 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: max_new_tokens must be > 0 for llm tasks", i)
			}
			if task.Steps != 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: steps is not supported for llm tasks", i)
			}
			if strings.TrimSpace(task.Dtype) != "" {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: dtype is not supported for llm tasks; LLM heartbeat dtype is always bfloat16", i)
			}
			if err := validateHeartbeatQuantizationConfig(task.QuantizationConfig); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if heartbeatRawJSONPresent(task.Components) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: components is not supported for llm tasks", i)
			}
			if err := rejectHeartbeatVideoOnlyConfig(i, taskType, task); err != nil {
				return err
			}
			if err := validateHeartbeatToolChoice(task.ToolChoice, task.Tools); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatResponseFormat(task.ResponseFormat); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
		case "sd":
			if task.Steps == 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: steps must be > 0 for sd tasks", i)
			}
			if task.MaxNewTokens != 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: max_new_tokens is not supported for sd tasks", i)
			}
			toolsLen, err := heartbeatJSONArrayLen(task.Tools)
			if err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools %w", i, err)
			}
			if toolsLen > 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools is not supported for sd tasks", i)
			}
			if heartbeatRawJSONPresent(task.ToolChoice) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tool_choice is not supported for sd tasks", i)
			}
			if heartbeatRawJSONPresent(task.ResponseFormat) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: response_format is not supported for sd tasks", i)
			}
			if err := validateHeartbeatQuantizationConfig(task.QuantizationConfig); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatComponents(task.Components); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := rejectHeartbeatVideoOnlyConfig(i, taskType, task); err != nil {
				return err
			}
		case "video":
			if task.Steps < 1 || task.Steps > 100 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: steps must be between 1 and 100 for video tasks", i)
			}
			if task.NumFrames > 1025 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: num_frames must be between 1 and 1025 for video tasks", i)
			}
			if (task.Width == 0) != (task.Height == 0) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: width and height must both be set or both be omitted for video tasks", i)
			}
			if task.Width > 4096 || task.Height > 4096 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: width and height must be between 1 and 4096 for video tasks", i)
			}
			if err := validateHeartbeatVideoFPS(task.FPS); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatVideoGuidanceScale(task.GuidanceScale); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := normalizeHeartbeatVideoDtype(&appConfig.Task.HeartbeatTasks.Tasks[i]); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatQuantizationConfig(task.QuantizationConfig); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatVideoComponents(task.Components); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatVideoLoras(task.Loras); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if err := validateHeartbeatVideoPipelineArgs(task.PipelineArgs); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: %w", i, err)
			}
			if task.MaxNewTokens != 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: max_new_tokens is not supported for video tasks", i)
			}
			toolsLen, err := heartbeatJSONArrayLen(task.Tools)
			if err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools %w", i, err)
			}
			if toolsLen > 0 {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools is not supported for video tasks", i)
			}
			if heartbeatRawJSONPresent(task.ToolChoice) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tool_choice is not supported for video tasks", i)
			}
			if heartbeatRawJSONPresent(task.ResponseFormat) {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: response_format is not supported for video tasks", i)
			}
		default:
			return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: unsupported heartbeat task type %q", i, task.Type)
		}

		promptHasToolCalls := false
		for j := range task.Prompts {
			prompt := &appConfig.Task.HeartbeatTasks.Tasks[i].Prompts[j]
			if err := validateAndNormalizeHeartbeatPrompt(taskType, prompt); err != nil {
				return fmt.Errorf("task.heartbeat_tasks.tasks[%d].prompts[%d]: %w", i, j, err)
			}
			if taskType == "llm" && task.Ratio > 0 && !heartbeatPromptContainsRandPlaceholder(prompt) {
				return fmt.Errorf(
					"task.heartbeat_tasks.tasks[%d].prompts[%d]: llm prompts must contain %s when ratio > 0",
					i, j, HeartbeatRandPlaceholder,
				)
			}
			if heartbeatMessagesHaveAssistantToolCalls(prompt.Messages) {
				promptHasToolCalls = true
			}
		}
		toolsLen, err := heartbeatJSONArrayLen(task.Tools)
		if err != nil {
			return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools %w", i, err)
		}
		if promptHasToolCalls && toolsLen == 0 {
			return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: tools must be non-empty when prompts include assistant tool_calls", i)
		}
	}
	return nil
}

func heartbeatPromptContainsRandPlaceholder(prompt *HeartbeatPromptConfig) bool {
	if strings.Contains(prompt.Text, HeartbeatRandPlaceholder) {
		return true
	}
	for _, block := range prompt.Content {
		if block.Type == "text" && strings.Contains(block.Text, HeartbeatRandPlaceholder) {
			return true
		}
	}
	for _, message := range prompt.Messages {
		if heartbeatMessageContentContainsRandPlaceholder(message.Content) {
			return true
		}
	}
	return false
}

func heartbeatMessageContentContainsRandPlaceholder(content any) bool {
	switch typed := content.(type) {
	case string:
		return strings.Contains(typed, HeartbeatRandPlaceholder)
	case []any:
		for _, item := range typed {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if block["type"] != "text" {
				continue
			}
			text, ok := block["text"].(string)
			if ok && strings.Contains(text, HeartbeatRandPlaceholder) {
				return true
			}
		}
	}
	return false
}

func validateAndNormalizeHeartbeatPrompt(taskType string, prompt *HeartbeatPromptConfig) error {
	hasText := strings.TrimSpace(prompt.Text) != ""
	hasContent := len(prompt.Content) > 0
	hasMessages := len(prompt.Messages) > 0

	modes := 0
	if hasText {
		modes++
	}
	if hasContent {
		modes++
	}
	if hasMessages {
		modes++
	}
	if modes == 0 {
		return fmt.Errorf("exactly one of text, content, or messages is required")
	}
	if modes > 1 {
		return fmt.Errorf("text, content, and messages are mutually exclusive")
	}

	switch taskType {
	case "sd":
		if hasContent {
			return fmt.Errorf("content is not supported for sd tasks")
		}
		if hasMessages {
			return fmt.Errorf("messages is not supported for sd tasks")
		}
		return nil
	case "video":
		if hasContent {
			return fmt.Errorf("content is not supported for video tasks")
		}
		if hasMessages {
			return fmt.Errorf("messages is not supported for video tasks")
		}
		return nil
	case "llm":
		if hasContent {
			return validateAndNormalizeHeartbeatContent(prompt)
		}
		if hasMessages {
			return validateHeartbeatMessages(prompt.Messages)
		}
		return nil
	default:
		return fmt.Errorf("unsupported heartbeat task type %q", taskType)
	}
}

func validateAndNormalizeHeartbeatContent(prompt *HeartbeatPromptConfig) error {
	if len(prompt.Content) == 0 {
		return fmt.Errorf("content must be a non-empty array")
	}

	for i := range prompt.Content {
		block := &prompt.Content[i]
		switch block.Type {
		case "text":
			if strings.TrimSpace(block.Text) == "" {
				return fmt.Errorf("content[%d]: text is required when type is text", i)
			}
			if block.Base64 != "" {
				return fmt.Errorf("content[%d]: base64 is not allowed when type is text", i)
			}
			if strings.TrimSpace(block.ImagePath) != "" {
				return fmt.Errorf("content[%d]: image_path is not allowed when type is text", i)
			}
		case "image":
			if strings.TrimSpace(block.Text) != "" {
				return fmt.Errorf("content[%d]: text is not allowed when type is image", i)
			}
			if strings.TrimSpace(block.ImagePath) != "" {
				return fmt.Errorf("content[%d]: image_path must be resolved before validation", i)
			}
			normalized, err := utils.NormalizeImageBase64(block.Base64)
			if err != nil {
				return fmt.Errorf("content[%d]: %w", i, err)
			}
			block.Base64 = normalized
		default:
			return fmt.Errorf("content[%d]: unsupported type %q", i, block.Type)
		}
	}
	return nil
}

func validateHeartbeatMessages(messages []HeartbeatMessageConfig) error {
	if len(messages) == 0 {
		return fmt.Errorf("messages must be a non-empty array")
	}
	for i, message := range messages {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		switch role {
		case "system", "user":
			if err := validateHeartbeatMessageContent(i, message); err != nil {
				return err
			}
			if message.ToolCallID != "" {
				return fmt.Errorf("messages[%d]: tool_call_id is not allowed for role %q", i, message.Role)
			}
			if len(message.ToolCalls) > 0 {
				return fmt.Errorf("messages[%d]: tool_calls is not allowed for role %q", i, message.Role)
			}
		case "assistant":
			if err := validateHeartbeatAssistantMessage(i, message); err != nil {
				return err
			}
		case "tool":
			if strings.TrimSpace(message.ToolCallID) == "" {
				return fmt.Errorf("messages[%d]: tool_call_id is required for role tool", i)
			}
			if len(message.ToolCalls) > 0 {
				return fmt.Errorf("messages[%d]: tool_calls is not allowed for role tool", i)
			}
			content, ok := message.Content.(string)
			if !ok || strings.TrimSpace(content) == "" {
				return fmt.Errorf("messages[%d]: content must be a non-empty string for role tool", i)
			}
		default:
			return fmt.Errorf("messages[%d]: unsupported role %q", i, message.Role)
		}
	}
	return nil
}

func validateHeartbeatMessageContent(messageIndex int, message HeartbeatMessageConfig) error {
	switch content := message.Content.(type) {
	case string:
		if strings.TrimSpace(content) == "" {
			return fmt.Errorf("messages[%d]: content must be a non-empty string", messageIndex)
		}
		return nil
	case []any:
		if len(content) == 0 {
			return fmt.Errorf("messages[%d]: content blocks must be non-empty", messageIndex)
		}
		return nil
	default:
		if content == nil {
			return fmt.Errorf("messages[%d]: content is required", messageIndex)
		}
		return fmt.Errorf("messages[%d]: content must be a string or content block list", messageIndex)
	}
}

func validateHeartbeatAssistantMessage(messageIndex int, message HeartbeatMessageConfig) error {
	if message.ToolCallID != "" {
		return fmt.Errorf("messages[%d]: tool_call_id is not allowed for role assistant", messageIndex)
	}
	if len(message.ToolCalls) == 0 {
		return validateHeartbeatMessageContent(messageIndex, message)
	}
	for toolCallIndex, toolCall := range message.ToolCalls {
		if strings.TrimSpace(toolCall.ID) == "" {
			return fmt.Errorf("messages[%d].tool_calls[%d]: id is required", messageIndex, toolCallIndex)
		}
		if toolCall.Type != "function" {
			return fmt.Errorf("messages[%d].tool_calls[%d]: type must be function", messageIndex, toolCallIndex)
		}
		if strings.TrimSpace(toolCall.Function.Name) == "" {
			return fmt.Errorf("messages[%d].tool_calls[%d]: function.name is required", messageIndex, toolCallIndex)
		}
		if err := validateHeartbeatToolCallArguments(messageIndex, toolCallIndex, toolCall.Function.Arguments); err != nil {
			return err
		}
	}
	return nil
}

func validateHeartbeatToolCallArguments(messageIndex, toolCallIndex int, raw string) error {
	arguments := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &arguments); err != nil || arguments == nil {
		return fmt.Errorf("messages[%d].tool_calls[%d].function.arguments must be a JSON object string", messageIndex, toolCallIndex)
	}
	return nil
}

func heartbeatMessagesHaveAssistantToolCalls(messages []HeartbeatMessageConfig) bool {
	for _, message := range messages {
		if strings.EqualFold(strings.TrimSpace(message.Role), "assistant") && len(message.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

func validateHeartbeatToolChoice(toolChoice json.RawMessage, tools json.RawMessage) error {
	if !heartbeatRawJSONPresent(toolChoice) {
		return nil
	}
	toolsLen, err := heartbeatJSONArrayLen(tools)
	if err != nil {
		return fmt.Errorf("tools %w", err)
	}
	var value any
	if err := json.Unmarshal(toolChoice, &value); err != nil {
		return fmt.Errorf("tool_choice must be a string or object")
	}
	switch typed := value.(type) {
	case string:
		switch typed {
		case "none":
			return nil
		case "auto", "required":
			if toolsLen == 0 {
				return fmt.Errorf("tools must be non-empty when tool_choice is %q", typed)
			}
			return nil
		default:
			return fmt.Errorf("tool_choice string must be none, auto, or required")
		}
	case map[string]interface{}:
		typeValue, ok := typed["type"].(string)
		if !ok || typeValue != "function" {
			return fmt.Errorf("tool_choice object type must be function")
		}
		functionValue, ok := typed["function"].(map[string]interface{})
		if !ok {
			return fmt.Errorf("tool_choice.function must be an object")
		}
		name, ok := functionValue["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("tool_choice.function.name must be a non-empty string")
		}
		if toolsLen == 0 {
			return fmt.Errorf("tools must be non-empty when tool_choice is a named function")
		}
		if !heartbeatToolsContainFunctionName(tools, name) {
			return fmt.Errorf("tool_choice.function.name %q must match a tools entry", name)
		}
		return nil
	default:
		return fmt.Errorf("tool_choice must be a string or object")
	}
}

func heartbeatToolsContainFunctionName(tools json.RawMessage, name string) bool {
	var decoded []map[string]interface{}
	if err := json.Unmarshal(tools, &decoded); err != nil {
		return false
	}
	for _, tool := range decoded {
		functionValue, ok := tool["function"].(map[string]interface{})
		if !ok {
			continue
		}
		toolName, ok := functionValue["name"].(string)
		if ok && toolName == name {
			return true
		}
	}
	return false
}

func validateHeartbeatResponseFormat(responseFormat json.RawMessage) error {
	if !heartbeatRawJSONPresent(responseFormat) {
		return nil
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(responseFormat, &decoded); err != nil {
		return fmt.Errorf("response_format must be an object")
	}
	typeValue, ok := decoded["type"].(string)
	if !ok {
		return fmt.Errorf("response_format.type must be a string")
	}
	switch typeValue {
	case "json_object":
		return nil
	case "json_schema":
		schemaValue, ok := decoded["json_schema"].(map[string]interface{})
		if !ok {
			return fmt.Errorf("response_format.json_schema must be an object")
		}
		name, ok := schemaValue["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return fmt.Errorf("response_format.json_schema.name must be a non-empty string")
		}
		schema, ok := schemaValue["schema"].(map[string]interface{})
		if !ok || schema == nil {
			return fmt.Errorf("response_format.json_schema.schema must be an object")
		}
		return nil
	default:
		return fmt.Errorf("response_format.type must be json_object or json_schema")
	}
}

func validateHeartbeatQuantizationConfig(quantizationConfig json.RawMessage) error {
	if !heartbeatRawJSONPresent(quantizationConfig) {
		return nil
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(quantizationConfig, &decoded); err != nil {
		return fmt.Errorf("quantization_config must be an object")
	}
	if len(decoded) == 0 {
		return nil
	}
	quantMethod, ok := decoded["quant_method"].(string)
	if !ok || strings.TrimSpace(quantMethod) == "" {
		return fmt.Errorf("quantization_config.quant_method must be a non-empty string")
	}
	return nil
}

func rejectHeartbeatVideoOnlyConfig(index int, taskType string, task HeartbeatTaskConfig) error {
	if task.Width != 0 || task.Height != 0 || task.NumFrames != 0 ||
		heartbeatRawJSONPresent(task.FPS) || heartbeatRawJSONPresent(task.GuidanceScale) ||
		heartbeatRawJSONPresent(task.PipelineArgs) || heartbeatRawJSONPresent(task.Loras) {
		return fmt.Errorf("task.heartbeat_tasks.tasks[%d]: video fields are not supported for %s tasks", index, taskType)
	}
	for j, prompt := range task.Prompts {
		if strings.TrimSpace(prompt.ImagePath) != "" || strings.TrimSpace(prompt.LastImagePath) != "" {
			return fmt.Errorf(
				"task.heartbeat_tasks.tasks[%d].prompts[%d]: image_path and last_image_path are not supported for %s tasks",
				index, j, taskType,
			)
		}
	}
	return nil
}

func normalizeHeartbeatVideoDtype(task *HeartbeatTaskConfig) error {
	dtype := strings.ToLower(strings.TrimSpace(task.Dtype))
	if dtype == "" {
		return nil
	}
	switch dtype {
	case "float16", "bfloat16", "float32":
		task.Dtype = dtype
		return nil
	default:
		return fmt.Errorf("dtype must be float16, bfloat16, or float32")
	}
}

func validateHeartbeatVideoFPS(raw json.RawMessage) error {
	if !heartbeatRawJSONPresent(raw) {
		return nil
	}
	value, err := heartbeatJSONNumber(raw, "fps")
	if err != nil {
		return err
	}
	if value <= 0 || value > 120 {
		return fmt.Errorf("fps must be greater than 0 and less than or equal to 120")
	}
	return nil
}

func validateHeartbeatVideoGuidanceScale(raw json.RawMessage) error {
	if !heartbeatRawJSONPresent(raw) {
		return nil
	}
	value, err := heartbeatJSONNumber(raw, "guidance_scale")
	if err != nil {
		return err
	}
	if value < 0 {
		return fmt.Errorf("guidance_scale must be greater than or equal to 0")
	}
	return nil
}

func heartbeatJSONNumber(raw json.RawMessage, name string) (float64, error) {
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return 0, fmt.Errorf("%s must be a JSON number", name)
	}
	if decoder.More() {
		return 0, fmt.Errorf("%s must be a JSON number", name)
	}
	number, ok := value.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s must be a JSON number", name)
	}
	parsed, err := number.Float64()
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		return 0, fmt.Errorf("%s must be a finite JSON number", name)
	}
	return parsed, nil
}

func validateHeartbeatVideoComponents(components json.RawMessage) error {
	if !heartbeatRawJSONPresent(components) {
		return nil
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(components, &decoded); err != nil {
		return fmt.Errorf("components must be an object")
	}
	for name, raw := range decoded {
		var item map[string]any
		if err := json.Unmarshal(raw, &item); err != nil {
			return fmt.Errorf("components.%s must be an object", name)
		}
		format, _ := item["format"].(string)
		repo, _ := item["repo"].(string)
		if strings.TrimSpace(format) == "" || strings.TrimSpace(repo) == "" {
			return fmt.Errorf("components.%s must set non-empty format and repo", name)
		}
	}
	return nil
}

func validateHeartbeatVideoLoras(loras json.RawMessage) error {
	if !heartbeatRawJSONPresent(loras) {
		return nil
	}
	var decoded []map[string]any
	if err := json.Unmarshal(loras, &decoded); err != nil {
		return fmt.Errorf("loras must be a JSON array")
	}
	for i, item := range decoded {
		model, _ := item["model"].(string)
		if strings.TrimSpace(model) == "" {
			return fmt.Errorf("loras[%d].model must be a non-empty string", i)
		}
		target, ok := item["target"]
		if !ok {
			continue
		}
		targetName, ok := target.(string)
		if !ok || !heartbeatVideoLoraTargetAllowed(targetName) {
			return fmt.Errorf("loras[%d].target must be auto, transformer, transformer_2, transformer_ref, or both", i)
		}
	}
	return nil
}

func heartbeatVideoLoraTargetAllowed(target string) bool {
	switch target {
	case "auto", "transformer", "transformer_2", "transformer_ref", "both":
		return true
	default:
		return false
	}
}

func validateHeartbeatVideoPipelineArgs(pipelineArgs json.RawMessage) error {
	if !heartbeatRawJSONPresent(pipelineArgs) {
		return nil
	}
	var decoded map[string]any
	if err := json.Unmarshal(pipelineArgs, &decoded); err != nil {
		return fmt.Errorf("pipeline_args must be an object")
	}
	for key := range decoded {
		if _, reserved := heartbeatVideoReservedPipelineArgKeys[key]; reserved {
			return fmt.Errorf("pipeline_args must not contain reserved key %q", key)
		}
	}
	return nil
}

var heartbeatVideoReservedPipelineArgKeys = map[string]struct{}{
	"prompt": {}, "prompt_2": {}, "negative_prompt": {}, "negative_prompt_2": {},
	"image": {}, "last_image": {}, "video": {}, "driving_video": {}, "mask": {},
	"mask_video": {}, "pose_video": {}, "face_video": {}, "background_video": {},
	"conditions": {}, "reference_conditions": {}, "references": {}, "reference_images": {},
	"width": {}, "height": {}, "num_frames": {}, "segment_frame_length": {},
	"min_seconds": {}, "max_seconds": {}, "fps": {}, "frame_rate": {}, "driving_video_fps": {},
	"num_inference_steps": {}, "guidance_scale": {}, "true_cfg_scale": {}, "strength": {},
	"conditioning_scale": {}, "num_videos_per_prompt": {}, "generator": {}, "latents": {},
	"audio_latents": {}, "prompt_embeds": {}, "negative_prompt_embeds": {}, "prompt_embeds_2": {},
	"negative_prompt_embeds_2": {}, "pooled_prompt_embeds": {}, "negative_pooled_prompt_embeds": {},
	"prompt_attention_mask": {}, "negative_prompt_attention_mask": {}, "image_embeds": {},
	"output_type": {}, "return_dict": {}, "callback_on_step_end": {},
	"callback_on_step_end_tensor_inputs": {}, "enable_prompt_enhancement": {},
	"system_prompt": {}, "prompt_max_new_tokens": {}, "prompt_enhancement_kwargs": {},
	"prompt_enhancement_seed": {}, "attention_kwargs": {},
}

func validateHeartbeatComponents(components json.RawMessage) error {
	if !heartbeatRawJSONPresent(components) {
		return nil
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(components, &decoded); err != nil {
		return fmt.Errorf("components must be an object")
	}
	if len(decoded) == 0 {
		return nil
	}
	return nil
}
