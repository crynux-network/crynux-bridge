package tasks

import (
	"crynux_bridge/config"
	"crynux_bridge/models"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func mustHeartbeatJSONRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal heartbeat json: %v", err)
	}
	return raw
}

func TestSelectHeartbeatPromptEmptyUsesDefault(t *testing.T) {
	_, useDefault, err := selectHeartbeatPrompt(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !useDefault {
		t.Fatalf("expected useDefault=true for empty prompts")
	}
}

func TestSelectHeartbeatPromptReturnsConfigured(t *testing.T) {
	prompts := []config.HeartbeatPromptConfig{
		{Text: "a"},
		{Text: "b"},
	}
	prompt, useDefault, err := selectHeartbeatPrompt(prompts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if useDefault {
		t.Fatalf("expected useDefault=false")
	}
	if prompt.Text != "a" && prompt.Text != "b" {
		t.Fatalf("unexpected selected prompt %#v", prompt)
	}
}

func TestBuildLLMHeartbeatTaskArgsDefault(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(config.HeartbeatTaskConfig{
		Model:        "Qwen/Qwen2.5-7B",
		MaxNewTokens: 64,
	}, config.HeartbeatPromptConfig{}, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	messages := parsed["messages"].([]interface{})
	msg := messages[0].(map[string]interface{})
	if msg["content"] != defaultLLMHeartbeatPromptText() {
		t.Fatalf("unexpected default content: %#v", msg["content"])
	}
	if _, ok := parsed["tools"]; ok {
		t.Fatalf("expected tools to be omitted when unset, got %#v", parsed["tools"])
	}
	generationConfig := parsed["generation_config"].(map[string]interface{})
	if generationConfig["max_new_tokens"] != float64(64) {
		t.Fatalf("unexpected max_new_tokens: %#v", generationConfig["max_new_tokens"])
	}
	templateArgs, ok := parsed["template_args"].(map[string]interface{})
	if !ok || templateArgs["enable_thinking"] != false {
		t.Fatalf("unexpected template_args %#v", parsed["template_args"])
	}
}

func TestBuildLLMHeartbeatTaskArgsText(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Model:        "Qwen/Qwen2.5-7B",
			MaxNewTokens: 128,
		},
		config.HeartbeatPromptConfig{Text: "hello heartbeat"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed models.GPTTaskArgs
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if len(parsed.Messages) != 1 {
		t.Fatalf("expected 1 message, got %d", len(parsed.Messages))
	}
	content, ok := parsed.Messages[0].Content.(string)
	if !ok || content != "hello heartbeat" {
		t.Fatalf("unexpected content %#v", parsed.Messages[0].Content)
	}
	if parsed.GenerationConfig == nil || parsed.GenerationConfig.MaxNewTokens != 128 {
		t.Fatalf("unexpected max_new_tokens %#v", parsed.GenerationConfig)
	}
	if parsed.TemplateArgs == nil || parsed.TemplateArgs["enable_thinking"] != false {
		t.Fatalf("unexpected template_args %#v", parsed.TemplateArgs)
	}
}

func TestBuildLLMHeartbeatTaskArgsContentBlocks(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Model:        "Qwen/Qwen2.5-VL-7B-Instruct",
			MaxNewTokens: 250,
		},
		config.HeartbeatPromptConfig{
			Content: []config.HeartbeatContentBlock{
				{Type: "text", Text: "What is in this image?"},
				{Type: "image", Base64: "aGVsbG8="},
			},
		},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	messages := parsed["messages"].([]interface{})
	msg := messages[0].(map[string]interface{})
	blocks := msg["content"].([]interface{})
	if len(blocks) != 2 {
		t.Fatalf("expected 2 content blocks, got %d", len(blocks))
	}
	textBlock := blocks[0].(map[string]interface{})
	imageBlock := blocks[1].(map[string]interface{})
	if textBlock["type"] != "text" || textBlock["text"] != "What is in this image?" {
		t.Fatalf("unexpected text block %#v", textBlock)
	}
	if imageBlock["type"] != "image" || imageBlock["base64"] != "aGVsbG8=" {
		t.Fatalf("unexpected image block %#v", imageBlock)
	}
}

func TestBuildLLMHeartbeatTaskArgsToolsAndMessages(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Model:        "Qwen/Qwen3-8B",
			MaxNewTokens: 128,
			Tools: mustHeartbeatJSONRaw(t, []map[string]interface{}{
				{
					"type": "function",
					"function": map[string]interface{}{
						"name": "search_docs",
						"parameters": map[string]interface{}{
							"type": "object",
							"properties": map[string]interface{}{
								"query": map[string]interface{}{"type": "string"},
							},
						},
					},
				},
			}),
		},
		config.HeartbeatPromptConfig{
			Messages: []config.HeartbeatMessageConfig{
				{Role: "user", Content: "Find the GPU scheduling docs."},
				{
					Role: "assistant",
					ToolCalls: []config.HeartbeatMessageToolCall{
						{
							ID:   "call_1",
							Type: "function",
							Function: config.HeartbeatMessageToolCallFunction{
								Name:      "search_docs",
								Arguments: `{"query":"gpu scheduling"}`,
							},
						},
					},
				},
				{Role: "tool", ToolCallID: "call_1", Content: "GPU scheduling uses VRAM demand and QoS."},
				{Role: "user", Content: "Summarize that result in one sentence."},
			},
		},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := parsed["tools"]; !ok {
		t.Fatal("expected tools in task args")
	}
	messages := parsed["messages"].([]interface{})
	if len(messages) != 4 {
		t.Fatalf("expected 4 messages, got %d", len(messages))
	}
	assistant := messages[1].(map[string]interface{})
	toolCalls := assistant["tool_calls"].([]interface{})
	function := toolCalls[0].(map[string]interface{})["function"].(map[string]interface{})
	arguments, ok := function["arguments"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected adapted arguments object, got %#v", function["arguments"])
	}
	if arguments["query"] != "gpu scheduling" {
		t.Fatalf("unexpected arguments %#v", arguments)
	}
}

func TestBuildLLMHeartbeatTaskArgsToolChoiceAndResponseFormat(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Model:        "Qwen/Qwen3-8B",
			MaxNewTokens: 128,
			Tools: mustHeartbeatJSONRaw(t, []map[string]interface{}{
				{
					"type": "function",
					"function": map[string]interface{}{
						"name": "search_docs",
					},
				},
			}),
			ToolChoice: json.RawMessage(`"required"`),
			ResponseFormat: mustHeartbeatJSONRaw(t, map[string]interface{}{
				"type": "json_object",
			}),
		},
		config.HeartbeatPromptConfig{},
		true,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["tool_choice"] != "required" {
		t.Fatalf("unexpected tool_choice %#v", parsed["tool_choice"])
	}
	responseFormat, ok := parsed["response_format"].(map[string]interface{})
	if !ok || responseFormat["type"] != "json_object" {
		t.Fatalf("unexpected response_format %#v", parsed["response_format"])
	}
}

func TestBuildLLMHeartbeatTaskArgsOmitsUnsetToolChoiceAndResponseFormat(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Model:        "Qwen/Qwen3-8B",
			MaxNewTokens: 128,
		},
		config.HeartbeatPromptConfig{},
		true,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if _, ok := parsed["tool_choice"]; ok {
		t.Fatal("expected tool_choice to be omitted")
	}
	if _, ok := parsed["response_format"]; ok {
		t.Fatal("expected response_format to be omitted")
	}
}

func TestBuildSDHeartbeatTaskArgsConfiguredPrompt(t *testing.T) {
	taskArgs, err := buildSDHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:        "sd",
			Model:       "crynux-network/sdxl-turbo",
			Steps:       4,
			TaskVersion: "3.7.1",
		},
		config.HeartbeatPromptConfig{
			Text:           "custom sd prompt",
			NegativePrompt: "blurry",
		},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["prompt"] != "custom sd prompt" {
		t.Fatalf("unexpected prompt %#v", parsed["prompt"])
	}
	if parsed["negative_prompt"] != "blurry" {
		t.Fatalf("unexpected negative_prompt %#v", parsed["negative_prompt"])
	}
	taskConfig := parsed["task_config"].(map[string]interface{})
	if taskConfig["steps"] != float64(4) {
		t.Fatalf("unexpected steps %#v", taskConfig["steps"])
	}
	if parsed["version"] != "3.7.1" {
		t.Fatalf("unexpected version %#v", parsed["version"])
	}
	baseModel := parsed["base_model"].(map[string]interface{})
	if baseModel["name"] != "crynux-network/sdxl-turbo" || len(baseModel) != 1 {
		t.Fatalf("unexpected base_model %#v", baseModel)
	}
	for key, want := range map[string]float64{
		"image_width":           512,
		"image_height":          512,
		"num_images_per_prompt": 1,
		"guidance_scale":        0,
	} {
		if taskConfig[key] != want {
			t.Fatalf("unexpected task_config.%s %#v", key, taskConfig[key])
		}
	}
	for _, removed := range []string{"scheduler", "controlnet"} {
		if _, ok := parsed[removed]; ok {
			t.Fatalf("unexpected legacy field %s", removed)
		}
	}
	for _, removed := range []string{"num_images", "cfg", "safety_checker"} {
		if _, ok := taskConfig[removed]; ok {
			t.Fatalf("unexpected legacy task_config field %s", removed)
		}
	}
}

func TestBuildSDHeartbeatTaskArgsQuantizationConfig(t *testing.T) {
	quantization := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method":           "bitsandbytes",
		"components_to_quantize": []interface{}{"transformer", "text_encoder"},
		"quant_kwargs": map[string]interface{}{
			"load_in_4bit":              true,
			"bnb_4bit_quant_type":       "nf4",
			"bnb_4bit_compute_dtype":    "bfloat16",
			"bnb_4bit_use_double_quant": false,
		},
	})
	taskArgs, err := buildSDHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:               "sd",
			Model:              "Qwen/Qwen-Image-2.1",
			Steps:              8,
			TaskVersion:        "3.7.1",
			QuantizationConfig: quantization,
		},
		config.HeartbeatPromptConfig{Text: "a cup on a table"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["dtype"] != "bfloat16" {
		t.Fatalf("unexpected dtype %#v", parsed["dtype"])
	}
	gotQuant, ok := parsed["quantization_config"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing quantization_config %#v", parsed["quantization_config"])
	}
	if gotQuant["quant_method"] != "bitsandbytes" {
		t.Fatalf("unexpected quant_method %#v", gotQuant["quant_method"])
	}
}

func TestBuildSDHeartbeatTaskArgsComponents(t *testing.T) {
	components := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"transformer": map[string]interface{}{
			"format": "gguf",
			"repo":   "unsloth/Qwen-Image-2.1-GGUF",
			"format_kwargs": map[string]interface{}{
				"filename": "qwen-image-2.1-Q4_K_M.gguf",
			},
		},
	})
	quantization := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method":           "bitsandbytes",
		"components_to_quantize": []interface{}{"text_encoder"},
		"quant_kwargs": map[string]interface{}{
			"load_in_4bit":           true,
			"bnb_4bit_quant_type":    "nf4",
			"bnb_4bit_compute_dtype": "bfloat16",
		},
	})
	taskArgs, err := buildSDHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:               "sd",
			Model:              "qwen/qwen-image-2.1",
			Steps:              8,
			TaskVersion:        "3.7.0",
			QuantizationConfig: quantization,
			Components:         components,
		},
		config.HeartbeatPromptConfig{Text: "a cup on a table"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["dtype"] != "bfloat16" {
		t.Fatalf("unexpected dtype %#v", parsed["dtype"])
	}
	gotComponents, ok := parsed["components"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing components %#v", parsed["components"])
	}
	transformer, ok := gotComponents["transformer"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing transformer %#v", gotComponents)
	}
	if transformer["format"] != "gguf" {
		t.Fatalf("unexpected format %#v", transformer["format"])
	}
	if transformer["repo"] != "unsloth/Qwen-Image-2.1-GGUF" {
		t.Fatalf("unexpected repo %#v", transformer["repo"])
	}
}

func TestHeartbeatQuantizationKeyIncludesComponents(t *testing.T) {
	quantization := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method": "bitsandbytes",
	})
	componentsA := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"transformer": map[string]interface{}{
			"format": "gguf",
			"repo":   "unsloth/Qwen-Image-2.1-GGUF",
			"format_kwargs": map[string]interface{}{
				"filename": "qwen-image-2.1-Q4_K_M.gguf",
			},
		},
	})
	componentsB := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"transformer": map[string]interface{}{
			"format": "gguf",
			"repo":   "unsloth/Qwen-Image-2.1-GGUF",
			"format_kwargs": map[string]interface{}{
				"filename": "qwen-image-2.1-Q5_K_M.gguf",
			},
		},
	})
	keyQuantOnly, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{
		QuantizationConfig: quantization,
	})
	if err != nil {
		t.Fatalf("quant-only key: %v", err)
	}
	keyA, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{
		QuantizationConfig: quantization,
		Components:         componentsA,
	})
	if err != nil {
		t.Fatalf("components A key: %v", err)
	}
	keyB, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{
		QuantizationConfig: quantization,
		Components:         componentsB,
	})
	if err != nil {
		t.Fatalf("components B key: %v", err)
	}
	if keyA == keyQuantOnly {
		t.Fatalf("components must change identity from quant-only")
	}
	if keyA == keyB {
		t.Fatalf("different components must use different identities")
	}
}

func TestBuildLLMHeartbeatTaskArgsQuantizationConfig(t *testing.T) {
	quantization := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method": "bitsandbytes",
		"quant_kwargs": map[string]interface{}{
			"load_in_4bit":              true,
			"bnb_4bit_quant_type":       "nf4",
			"bnb_4bit_compute_dtype":    "bfloat16",
			"bnb_4bit_use_double_quant": false,
		},
	})
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:               "llm",
			Model:              "Qwen/Qwen3.5-27B",
			MaxNewTokens:       64,
			TaskVersion:        "3.7.1",
			QuantizationConfig: quantization,
		},
		config.HeartbeatPromptConfig{Text: "ticket {{hb_rand}} needs triage"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["dtype"] != "bfloat16" {
		t.Fatalf("unexpected dtype %#v", parsed["dtype"])
	}
	gotQuant, ok := parsed["quantization_config"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing quantization_config %#v", parsed["quantization_config"])
	}
	if gotQuant["quant_method"] != "bitsandbytes" {
		t.Fatalf("unexpected quant_method %#v", gotQuant["quant_method"])
	}
}

func TestBuildHeartbeatTaskArgsWithPrompts(t *testing.T) {
	taskArgs, taskType, err := buildHeartbeatTaskArgs(config.HeartbeatTaskConfig{
		Type:         "llm",
		Model:        "Qwen/Qwen2.5-7B",
		MaxNewTokens: 64,
		Prompts: []config.HeartbeatPromptConfig{
			{Text: "ticket {{hb_rand}} is acknowledged"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if taskType != models.TaskTypeLLM {
		t.Fatalf("unexpected task type %v", taskType)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	messages := parsed["messages"].([]interface{})
	msg := messages[0].(map[string]interface{})
	content, ok := msg["content"].(string)
	if !ok {
		t.Fatalf("unexpected content %#v", msg["content"])
	}
	if content == "ticket {{hb_rand}} is acknowledged" {
		t.Fatalf("expected placeholder replacement, got %#v", content)
	}
	if !strings.HasPrefix(content, "ticket ") || !strings.HasSuffix(content, " is acknowledged") {
		t.Fatalf("unexpected content %#v", content)
	}
	generationConfig := parsed["generation_config"].(map[string]interface{})
	if generationConfig["max_new_tokens"] != float64(64) {
		t.Fatalf("unexpected max_new_tokens: %#v", generationConfig["max_new_tokens"])
	}
	templateArgs, ok := parsed["template_args"].(map[string]interface{})
	if !ok || templateArgs["enable_thinking"] != false {
		t.Fatalf("unexpected template_args %#v", parsed["template_args"])
	}
}

func nullQuantSlotKey(taskType string, model string) string {
	hash, err := models.QuantizationConfigHashHex(nil)
	if err != nil {
		panic(err)
	}
	return heartbeatSlotKey(taskType, model, hash)
}

func TestSumHeartbeatPendingCounts(t *testing.T) {
	if got := sumHeartbeatPendingCounts(nil); got != 0 {
		t.Fatalf("sum of nil map = %d, want 0", got)
	}
	if got := sumHeartbeatPendingCounts(map[string]uint64{}); got != 0 {
		t.Fatalf("sum of empty map = %d, want 0", got)
	}
	got := sumHeartbeatPendingCounts(map[string]uint64{
		"a": 1,
		"b": 2,
		"c": 4,
	})
	if got != 7 {
		t.Fatalf("sumHeartbeatPendingCounts = %d, want 7", got)
	}
}

func TestHeartbeatBatchSizeForTotalPending(t *testing.T) {
	batchSize, ok := heartbeatBatchSizeForTotalPending(5, 3, 0)
	if !ok || batchSize != 5 {
		t.Fatalf("disabled limit: batchSize=%d ok=%v, want 5 true", batchSize, ok)
	}

	batchSize, ok = heartbeatBatchSizeForTotalPending(5, 3, 3)
	if ok || batchSize != 0 {
		t.Fatalf("at limit: batchSize=%d ok=%v, want 0 false", batchSize, ok)
	}

	batchSize, ok = heartbeatBatchSizeForTotalPending(5, 4, 3)
	if ok || batchSize != 0 {
		t.Fatalf("over limit: batchSize=%d ok=%v, want 0 false", batchSize, ok)
	}

	batchSize, ok = heartbeatBatchSizeForTotalPending(5, 1, 4)
	if !ok || batchSize != 3 {
		t.Fatalf("shrink to remaining: batchSize=%d ok=%v, want 3 true", batchSize, ok)
	}

	batchSize, ok = heartbeatBatchSizeForTotalPending(2, 1, 4)
	if !ok || batchSize != 2 {
		t.Fatalf("batch under remaining: batchSize=%d ok=%v, want 2 true", batchSize, ok)
	}
}

func TestSelectHeartbeatTaskConfigExcludesOverPendingLimit(t *testing.T) {
	configs := []config.HeartbeatTaskConfig{
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-7B",
			Ratio:           1.0,
			MaxPendingTasks: 2,
		},
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-14B",
			Ratio:           1.0,
			MaxPendingTasks: 2,
		},
	}
	pendingCounts := map[string]uint64{
		nullQuantSlotKey("llm", "Qwen/Qwen2.5-7B"):  3,
		nullQuantSlotKey("llm", "Qwen/Qwen2.5-14B"): 1,
	}
	batchIncrements := map[string]uint64{}

	for i := 0; i < 20; i++ {
		selected, err := selectHeartbeatTaskConfig(configs, pendingCounts, batchIncrements)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if selected.Model != "Qwen/Qwen2.5-14B" {
			t.Fatalf("expected only 14B to remain eligible, got %q", selected.Model)
		}
	}
}

func TestSelectHeartbeatTaskConfigSharedModelUsesOwnLimit(t *testing.T) {
	configs := []config.HeartbeatTaskConfig{
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-7B",
			Ratio:           1.0,
			MaxPendingTasks: 1,
		},
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-7B",
			Ratio:           1.0,
			MaxPendingTasks: 5,
			MinVram:         24,
		},
	}
	pendingCounts := map[string]uint64{
		nullQuantSlotKey("llm", "Qwen/Qwen2.5-7B"): 2,
	}
	batchIncrements := map[string]uint64{}

	for i := 0; i < 20; i++ {
		selected, err := selectHeartbeatTaskConfig(configs, pendingCounts, batchIncrements)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if selected.MaxPendingTasks != 5 {
			t.Fatalf("expected only the looser limit item to remain eligible, got %#v", selected)
		}
	}
}

func TestSelectHeartbeatTaskConfigNoEligible(t *testing.T) {
	configs := []config.HeartbeatTaskConfig{
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-7B",
			Ratio:           1.0,
			MaxPendingTasks: 1,
		},
		{
			Type:            "sd",
			Model:           "crynux-network/sdxl-turbo",
			Ratio:           1.0,
			MaxPendingTasks: 1,
		},
	}
	pendingCounts := map[string]uint64{
		nullQuantSlotKey("llm", "Qwen/Qwen2.5-7B"):          2,
		nullQuantSlotKey("sd", "crynux-network/sdxl-turbo"): 2,
	}
	_, err := selectHeartbeatTaskConfig(configs, pendingCounts, map[string]uint64{})
	if err == nil {
		t.Fatalf("expected no eligible heartbeat task config error")
	}
}

func TestSelectHeartbeatTaskConfigBatchIncrementsBlockFurtherSamples(t *testing.T) {
	configs := []config.HeartbeatTaskConfig{
		{
			Type:            "llm",
			Model:           "Qwen/Qwen2.5-7B",
			Ratio:           1.0,
			MaxPendingTasks: 1,
		},
	}
	pendingCounts := map[string]uint64{
		nullQuantSlotKey("llm", "Qwen/Qwen2.5-7B"): 1,
	}
	batchIncrements := map[string]uint64{}

	selected, err := selectHeartbeatTaskConfig(configs, pendingCounts, batchIncrements)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if selected.Model != "Qwen/Qwen2.5-7B" {
		t.Fatalf("unexpected model %q", selected.Model)
	}
	quantKey, err := heartbeatQuantizationKey(selected)
	if err != nil {
		t.Fatal(err)
	}
	batchIncrements[heartbeatSlotKey(selected.Type, selected.Model, quantKey)]++

	_, err = selectHeartbeatTaskConfig(configs, pendingCounts, batchIncrements)
	if err == nil {
		t.Fatalf("expected no eligible heartbeat task config after batch increment")
	}
}

func TestSelectHeartbeatTaskConfigSeparateQuantPools(t *testing.T) {
	fourBit := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method":           "bitsandbytes",
		"components_to_quantize": []interface{}{"transformer"},
		"quant_kwargs":           map[string]interface{}{"load_in_4bit": true},
	})
	eightBit := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method":           "bitsandbytes",
		"components_to_quantize": []interface{}{"transformer"},
		"quant_kwargs":           map[string]interface{}{"load_in_8bit": true},
	})
	configs := []config.HeartbeatTaskConfig{
		{
			Type:               "sd",
			Model:              "qwen/qwen-image-2.1",
			Ratio:              1.0,
			MaxPendingTasks:    1,
			QuantizationConfig: fourBit,
		},
		{
			Type:               "sd",
			Model:              "qwen/qwen-image-2.1",
			Ratio:              1.0,
			MaxPendingTasks:    1,
			QuantizationConfig: eightBit,
		},
	}
	fourBitKey, err := heartbeatQuantizationKey(configs[0])
	if err != nil {
		t.Fatal(err)
	}
	eightBitKey, err := heartbeatQuantizationKey(configs[1])
	if err != nil {
		t.Fatal(err)
	}
	pendingCounts := map[string]uint64{
		heartbeatSlotKey("sd", "qwen/qwen-image-2.1", fourBitKey):  2,
		heartbeatSlotKey("sd", "qwen/qwen-image-2.1", eightBitKey): 0,
	}

	for i := 0; i < 20; i++ {
		selected, err := selectHeartbeatTaskConfig(configs, pendingCounts, map[string]uint64{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		got, err := heartbeatQuantizationKey(selected)
		if err != nil {
			t.Fatal(err)
		}
		if got != eightBitKey {
			t.Fatalf("expected only 8bit pool to remain eligible")
		}
	}
}

func TestSelectHeartbeatTaskConfigSameQuantDifferentStepsSharePool(t *testing.T) {
	quant := mustHeartbeatJSONRaw(t, map[string]interface{}{
		"quant_method":           "bitsandbytes",
		"components_to_quantize": []interface{}{"transformer"},
		"quant_kwargs":           map[string]interface{}{"load_in_4bit": true},
	})
	configs := []config.HeartbeatTaskConfig{
		{
			Type:               "sd",
			Model:              "qwen/qwen-image-2.1",
			Ratio:              1.0,
			MaxPendingTasks:    1,
			Steps:              8,
			QuantizationConfig: quant,
		},
		{
			Type:               "sd",
			Model:              "qwen/qwen-image-2.1",
			Ratio:              1.0,
			MaxPendingTasks:    1,
			Steps:              20,
			QuantizationConfig: quant,
		},
	}
	quantKey, err := heartbeatQuantizationKey(configs[0])
	if err != nil {
		t.Fatal(err)
	}
	pendingCounts := map[string]uint64{
		heartbeatSlotKey("sd", "qwen/qwen-image-2.1", quantKey): 2,
	}
	_, err = selectHeartbeatTaskConfig(configs, pendingCounts, map[string]uint64{})
	if err == nil {
		t.Fatalf("expected shared quantization pool to exclude both step variants")
	}
}

func TestBuildHeartbeatTaskArgsReplacesLLMPlaceholder(t *testing.T) {
	cfg := config.HeartbeatTaskConfig{
		Type:         "llm",
		Model:        "Qwen/Qwen2.5-7B",
		MaxNewTokens: 64,
		Prompts: []config.HeartbeatPromptConfig{
			{Text: "Ticket {{hb_rand}} needs a one-sentence triage note."},
		},
	}
	hexRe := regexp.MustCompile(`^[0-9a-f]{16}$`)
	first := heartbeatLLMUserText(t, cfg)
	second := heartbeatLLMUserText(t, cfg)
	if first == second {
		t.Fatalf("expected different replacements, both %q", first)
	}
	if strings.Contains(first, config.HeartbeatRandPlaceholder) || strings.Contains(second, config.HeartbeatRandPlaceholder) {
		t.Fatalf("placeholder still present: %q %q", first, second)
	}
	firstVal := strings.TrimPrefix(first, "Ticket ")
	firstVal = strings.TrimSuffix(firstVal, " needs a one-sentence triage note.")
	secondVal := strings.TrimPrefix(second, "Ticket ")
	secondVal = strings.TrimSuffix(secondVal, " needs a one-sentence triage note.")
	if !hexRe.MatchString(firstVal) || !hexRe.MatchString(secondVal) {
		t.Fatalf("expected 16 hex replacements, got %q and %q", firstVal, secondVal)
	}
	if cfg.Prompts[0].Text != "Ticket {{hb_rand}} needs a one-sentence triage note." {
		t.Fatalf("config prompt was mutated: %#v", cfg.Prompts[0].Text)
	}
}

func TestBuildHeartbeatTaskArgsReplacesLLMMessagePlaceholder(t *testing.T) {
	cfg := config.HeartbeatTaskConfig{
		Type:         "llm",
		Model:        "Qwen/Qwen2.5-7B",
		MaxNewTokens: 64,
		Prompts: []config.HeartbeatPromptConfig{
			{
				Messages: []config.HeartbeatMessageConfig{
					{Role: "user", Content: "Follow up ticket {{hb_rand}}"},
				},
			},
		},
	}
	first := heartbeatLLMUserText(t, cfg)
	second := heartbeatLLMUserText(t, cfg)
	if first == second {
		t.Fatalf("expected different replacements, both %q", first)
	}
	if strings.Contains(first, config.HeartbeatRandPlaceholder) {
		t.Fatalf("placeholder still present: %q", first)
	}
}

func TestBuildHeartbeatTaskArgsRejectsLLMPromptWithoutPlaceholder(t *testing.T) {
	_, _, err := buildHeartbeatTaskArgs(config.HeartbeatTaskConfig{
		Type:         "llm",
		Model:        "Qwen/Qwen2.5-7B",
		MaxNewTokens: 64,
		Prompts: []config.HeartbeatPromptConfig{
			{Text: "no placeholder"},
		},
	})
	if err == nil {
		t.Fatal("expected missing placeholder error")
	}
}

func TestBuildHeartbeatTaskArgsDoesNotReplaceSDPlaceholder(t *testing.T) {
	taskArgs, taskType, err := buildHeartbeatTaskArgs(config.HeartbeatTaskConfig{
		Type:  "sd",
		Model: "crynux-network/sdxl-turbo",
		Steps: 4,
		Prompts: []config.HeartbeatPromptConfig{
			{Text: "keep {{hb_rand}} literal"},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if taskType != models.TaskTypeSD {
		t.Fatalf("unexpected task type %v", taskType)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if parsed["prompt"] != "keep {{hb_rand}} literal" {
		t.Fatalf("sd prompt was changed: %#v", parsed["prompt"])
	}
}

func heartbeatLLMUserText(t *testing.T, cfg config.HeartbeatTaskConfig) string {
	t.Helper()
	taskArgs, _, err := buildHeartbeatTaskArgs(cfg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	messages := parsed["messages"].([]interface{})
	msg := messages[0].(map[string]interface{})
	content, ok := msg["content"].(string)
	if !ok {
		t.Fatalf("unexpected content %#v", msg["content"])
	}
	return content
}

func TestHeartbeatTaskTypeAndModelID(t *testing.T) {
	llmType, llmModelID, err := heartbeatTaskTypeAndModelID(config.HeartbeatTaskConfig{
		Type:  "llm",
		Model: "Qwen/Qwen2.5-7B",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if llmType != models.TaskTypeLLM || llmModelID != "base:qwen/qwen2.5-7b" {
		t.Fatalf("unexpected llm identity: type=%v modelID=%q", llmType, llmModelID)
	}

	videoType, videoModelID, err := heartbeatTaskTypeAndModelID(config.HeartbeatTaskConfig{
		Type:  "video",
		Model: "Wan-AI/Wan2.2-TI2V-5B-Diffusers",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if videoType != models.TaskTypeVideo || videoModelID != "base:wan-ai/wan2.2-ti2v-5b-diffusers" {
		t.Fatalf("unexpected video identity: type=%v modelID=%q", videoType, videoModelID)
	}

	sdType, sdModelID, err := heartbeatTaskTypeAndModelID(config.HeartbeatTaskConfig{
		Type:  "sd",
		Model: "crynux-network/sdxl-turbo",
		Steps: 1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sdType != models.TaskTypeSD || sdModelID != "base:crynux-network/sdxl-turbo" {
		t.Fatalf("unexpected sd identity: type=%v modelID=%q", sdType, sdModelID)
	}
}

func TestBuildSDHeartbeatTaskArgsPreservesQuantizationNumberLiterals(t *testing.T) {
	quantization := json.RawMessage(`{
		"quant_method": "bitsandbytes",
		"components_to_quantize": ["transformer"],
		"quant_kwargs": {
			"load_in_8bit": true,
			"llm_int8_threshold": 6.0,
			"other_metric": 3.0
		}
	}`)
	taskArgs, err := buildSDHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:               "sd",
			Model:              "Qwen/Qwen-Image-2.1",
			Steps:              8,
			TaskVersion:        "3.7.1",
			QuantizationConfig: quantization,
		},
		config.HeartbeatPromptConfig{Text: "a cup on a table"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(taskArgs, `"llm_int8_threshold":6.0`) {
		t.Fatalf("expected llm_int8_threshold literal 6.0 in task args, got %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"other_metric":3.0`) {
		t.Fatalf("expected other_metric literal 3.0 in task args, got %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"steps":8`) {
		t.Fatalf("expected integer steps literal in task args, got %s", taskArgs)
	}
	if strings.Contains(taskArgs, `"steps":8.0`) {
		t.Fatalf("steps must remain a JSON integer, got %s", taskArgs)
	}
}

func TestBuildLLMHeartbeatTaskArgsPreservesFreeFormNumberLiterals(t *testing.T) {
	taskArgs, err := buildLLMHeartbeatTaskArgs(
		config.HeartbeatTaskConfig{
			Type:         "llm",
			Model:        "Qwen/Qwen3-8B",
			MaxNewTokens: 64,
			TaskVersion:  "3.7.1",
			QuantizationConfig: json.RawMessage(`{
				"quant_method": "bitsandbytes",
				"quant_kwargs": {"load_in_8bit": true, "llm_int8_threshold": 6.0}
			}`),
			Tools: json.RawMessage(`[
				{
					"type": "function",
					"function": {
						"name": "search_docs",
						"parameters": {
							"type": "object",
							"properties": {"limit": {"default": 2.0}}
						}
					}
				}
			]`),
			ToolChoice:     json.RawMessage(`"required"`),
			ResponseFormat: json.RawMessage(`{"type":"json_object","score":1.0}`),
		},
		config.HeartbeatPromptConfig{Text: "ticket {{hb_rand}} needs triage"},
		false,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(taskArgs, `"llm_int8_threshold":6.0`) {
		t.Fatalf("expected llm_int8_threshold literal 6.0 in task args, got %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"default":2.0`) {
		t.Fatalf("expected tools number literal 2.0 in task args, got %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"score":1.0`) {
		t.Fatalf("expected response_format number literal 1.0 in task args, got %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"max_new_tokens":64`) {
		t.Fatalf("expected integer max_new_tokens literal in task args, got %s", taskArgs)
	}
}

func TestLoadHeartbeatTasksFilePreservesQuantizationNumberLiterals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "heartbeat_tasks.json")
	body := `{
		"tasks": [
			{
				"task_version": "3.7.1",
				"type": "sd",
				"ratio": 1.0,
				"model": "Qwen/Qwen-Image-2.1",
				"min_vram": 16,
				"fee_cnx": "0.0001",
				"max_pending_tasks": 1,
				"steps": 8,
				"quantization_config": {
					"quant_method": "bitsandbytes",
					"components_to_quantize": ["transformer"],
					"quant_kwargs": {
						"load_in_8bit": true,
						"llm_int8_threshold": 6.0
					}
				},
				"prompts": [{"text": "a cup"}]
			}
		]
	}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	var file struct {
		Tasks []config.HeartbeatTaskConfig `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(body), &file); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	if len(file.Tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(file.Tasks))
	}
	if !strings.Contains(string(file.Tasks[0].QuantizationConfig), `"llm_int8_threshold": 6.0`) &&
		!strings.Contains(string(file.Tasks[0].QuantizationConfig), `"llm_int8_threshold":6.0`) {
		t.Fatalf("config load lost number literal: %s", string(file.Tasks[0].QuantizationConfig))
	}
	taskArgs, err := buildSDHeartbeatTaskArgs(file.Tasks[0], file.Tasks[0].Prompts[0], false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(taskArgs, `"llm_int8_threshold":6.0`) {
		t.Fatalf("expected preserved 6.0 after build, got %s", taskArgs)
	}
}

func TestBuildVideoHeartbeatTaskArgs(t *testing.T) {
	taskArgs, err := buildVideoHeartbeatTaskArgs(config.HeartbeatTaskConfig{
		Type:               "video",
		Model:              "Wan-AI/Wan2.2-TI2V-5B-Diffusers",
		TaskVersion:        "3.8.0",
		Steps:              20,
		FPS:                json.RawMessage("16.0"),
		GuidanceScale:      json.RawMessage("6.0"),
		QuantizationConfig: json.RawMessage(`{"quant_method":"bitsandbytes","quant_kwargs":{"llm_int8_threshold":6.0}}`),
	}, config.HeartbeatPromptConfig{
		Text:           "a boat",
		NegativePrompt: "blur",
		ImagePath:      "data:image/png;base64,aaaa",
		LastImagePath:  "data:image/jpeg;base64,bbbb",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(taskArgs, `"llm_int8_threshold":6.0`) {
		t.Fatalf("lost number literal: %s", taskArgs)
	}
	if !strings.Contains(taskArgs, `"guidance_scale":6.0`) || !strings.Contains(taskArgs, `"fps":16.0`) {
		t.Fatalf("lost fps or guidance_scale literal: %s", taskArgs)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(taskArgs), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["image"] != "data:image/png;base64,aaaa" || parsed["last_image"] != "data:image/jpeg;base64,bbbb" {
		t.Fatalf("images = %#v %#v", parsed["image"], parsed["last_image"])
	}
	if parsed["dtype"] != "bfloat16" || parsed["negative_prompt"] != "blur" {
		t.Fatalf("unexpected args %#v", parsed)
	}
	taskConfig := parsed["task_config"].(map[string]any)
	if taskConfig["width"] != float64(832) || taskConfig["height"] != float64(480) || taskConfig["num_frames"] != float64(81) {
		t.Fatalf("unexpected task_config %#v", taskConfig)
	}
}

func TestHeartbeatQuantizationKeyIncludesLoras(t *testing.T) {
	quantization := json.RawMessage(`{"quant_method":"bitsandbytes"}`)
	lorasA := json.RawMessage(`[{"model":"org/lora-a"}]`)
	lorasB := json.RawMessage(`[{"model":"org/lora-b"}]`)
	without, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{QuantizationConfig: quantization})
	if err != nil {
		t.Fatal(err)
	}
	withA, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{QuantizationConfig: quantization, Loras: lorasA})
	if err != nil {
		t.Fatal(err)
	}
	withB, err := heartbeatQuantizationKey(config.HeartbeatTaskConfig{QuantizationConfig: quantization, Loras: lorasB})
	if err != nil {
		t.Fatal(err)
	}
	if withA == without || withA == withB {
		t.Fatalf("lora identity did not split pools: %s %s %s", without, withA, withB)
	}
}
