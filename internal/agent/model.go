package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino-ext/components/model/ollama"
	"github.com/cloudwego/eino/schema"
)

func chatConfig() (*ollama.ChatModelConfig, error) {
	baseURL := os.Getenv("RK_OLLAMA_URL")
	modelName := os.Getenv("RK_MODEL")
	if baseURL == "" || modelName == "" {
		return nil, fmt.Errorf("请设置 RK_OLLAMA_URL 和 RK_MODEL")
	}
	thinking := false
	if value := os.Getenv("RK_THINK"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("RK_THINK 需要为 true 或 false: %w", err)
		}
		thinking = enabled
	}
	return &ollama.ChatModelConfig{
		BaseURL:  baseURL,
		Model:    modelName,
		Timeout:  90 * time.Second,
		Thinking: &ollama.ThinkValue{Value: thinking},
		Options:  &ollama.Options{NumPredict: 1024},
	}, nil
}

func noThinkQwen(config *ollama.ChatModelConfig) bool {
	// Instruct 版使用自己的工具模板，无需附加 /no_think。
	return config.Thinking.Value == false &&
		strings.HasPrefix(config.Model, "qwen3:") &&
		!strings.Contains(config.Model, "instruct")
}

func structuredModelResponse(ctx context.Context, format string, tokens int, instruction string, input, output any) error {
	config, err := chatConfig()
	if err != nil {
		return err
	}
	config.Format = json.RawMessage(format)
	config.Options.NumPredict = tokens
	config.Options.Temperature = 0
	model, err := ollama.NewChatModel(ctx, config)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if noThinkQwen(config) {
		instruction += "\n/no_think"
	}
	reply, err := model.Generate(ctx, []*schema.Message{schema.SystemMessage(instruction), schema.UserMessage(string(payload))})
	if err != nil {
		return err
	}
	if reply == nil || (reply.ResponseMeta != nil && reply.ResponseMeta.FinishReason == "length") {
		return errors.New("模型没有完成结构化输出")
	}
	content := reply.Content
	if _, final, found := strings.Cut(content, "</think>"); found {
		content = final
	}
	if err := json.Unmarshal([]byte(content), output); err != nil {
		return fmt.Errorf("结构化输出格式错误: %w", err)
	}
	return nil
}
