package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var reThinkBlock = regexp.MustCompile(`(?s)<think>.*?</think>\s*`)

// Request describes a single chat completion call.
type Request struct {
	System      string
	Prompt      string
	Think       bool
	Temperature float64
	Images      []string
	// OnToken, when non-nil, enables SSE streaming and is called with each
	// visible text chunk (with <think>...</think> blocks stripped).
	OnToken func(token string)
}

// Client is the minimal LLM interface used by the wiki engine.
type Client interface {
	Ask(ctx context.Context, req Request) (string, error)
	Model() string
}

// OpenAIClient calls any OpenAI-compatible /chat/completions endpoint
// (Ollama, llama-server, OpenAI, OpenRouter, DeepSeek, Groq, etc.).
type OpenAIClient struct {
	URL        string
	ModelName  string
	APIKey     string
	HTTPClient *http.Client
	OnRetry    func(statusCode int, wait time.Duration)
}

// NewOpenAIClient creates an OpenAIClient with the given timeout.
func NewOpenAIClient(url, model, apiKey string, timeout time.Duration) *OpenAIClient {
	return &OpenAIClient{
		URL:       url,
		ModelName: model,
		APIKey:    apiKey,
		HTTPClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// Model returns the configured model name.
func (c *OpenAIClient) Model() string {
	return c.ModelName
}

// Clip trims the middle of text while preserving head (60%) and tail (40%)
// using rune counts so multi-byte UTF-8 text is never corrupted.
func Clip(text string, maxChars int) string {
	runes := []rune(text)
	if maxChars <= 0 || len(runes) <= maxChars {
		return text
	}
	head := int(float64(maxChars) * 0.6)
	tail := maxChars - head
	return string(runes[:head]) + "\n\n[...truncated...]\n\n" + string(runes[len(runes)-tail:])
}

// StripThink removes <think>...</think> reasoning blocks from model output.
func StripThink(text string) string {
	return strings.TrimSpace(reThinkBlock.ReplaceAllString(text, ""))
}

type chatMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type chatPayload struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	Stream      bool          `json:"stream"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
}

func buildContent(prompt string, images []string) (any, error) {
	if len(images) == 0 {
		return prompt, nil
	}
	parts := make([]contentPart, 0, len(images)+1)
	parts = append(parts, contentPart{Type: "text", Text: prompt})
	for _, imgPath := range images {
		data, err := os.ReadFile(imgPath)
		if err != nil {
			return nil, fmt.Errorf("read image %s: %w", imgPath, err)
		}
		mimeType := mime.TypeByExtension(filepath.Ext(imgPath))
		if mimeType == "" {
			mimeType = "image/png"
		}
		encoded := base64.StdEncoding.EncodeToString(data)
		parts = append(parts, contentPart{
			Type:     "image_url",
			ImageURL: &imageURL{URL: fmt.Sprintf("data:%s;base64,%s", mimeType, encoded)},
		})
	}
	return parts, nil
}

// Ask sends a prompt to the OpenAI-compatible endpoint with exponential backoff
// on transient HTTP errors (408, 429, 500, 502, 503, 504).
func (c *OpenAIClient) Ask(ctx context.Context, req Request) (string, error) {
	prompt := req.Prompt
	if !req.Think && strings.Contains(strings.ToLower(c.ModelName), "qwen3") {
		prompt += "\n\n/no_think"
	}

	content, err := buildContent(prompt, req.Images)
	if err != nil {
		return "", err
	}

	messages := make([]chatMessage, 0, 2)
	if req.System != "" {
		messages = append(messages, chatMessage{Role: "system", Content: req.System})
	}
	messages = append(messages, chatMessage{Role: "user", Content: content})

	streaming := req.OnToken != nil
	bodyBytes, err := json.Marshal(chatPayload{
		Model:       c.ModelName,
		Messages:    messages,
		Temperature: req.Temperature,
		Stream:      streaming,
	})
	if err != nil {
		return "", fmt.Errorf("marshal request: %w", err)
	}

	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}

	const maxAttempts = 5
	for attempt := range maxAttempts {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", fmt.Errorf("create request: %w", err)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if c.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", err
			}
			return "", fmt.Errorf("failed to reach LLM at %s: %w\nLocal: run 'ollama serve'. Cloud: verify LLM_URL and LLM_API_KEY in .env", c.URL, err)
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var result string
			if streaming {
				result, err = readSSEStream(resp.Body, req.OnToken)
			} else {
				result, err = readJSONResponse(resp.Body)
			}
			_ = resp.Body.Close()
			if err != nil {
				return "", err
			}
			return result, nil
		}

		detailBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		_ = resp.Body.Close()
		detail := string(detailBytes)

		if isRetryableStatus(resp.StatusCode) && attempt < maxAttempts-1 {
			// 1/2/4/8s: 15s total, short enough that a dead endpoint
			// reports back instead of looking hung.
			wait := time.Duration(1<<attempt) * time.Second
			if c.OnRetry != nil {
				c.OnRetry(resp.StatusCode, wait)
			}
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		return "", fmt.Errorf("LLM HTTP %d at %s:\n%s", resp.StatusCode, c.URL, detail)
	}

	return "", fmt.Errorf("LLM request failed after %d attempts", maxAttempts)
}

func isRetryableStatus(code int) bool {
	switch code {
	case 408, 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}

func readJSONResponse(r io.Reader) (string, error) {
	var parsed chatResponse
	if err := json.NewDecoder(r).Decode(&parsed); err != nil {
		return "", fmt.Errorf("decode LLM response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", nil
	}
	return StripThink(parsed.Choices[0].Message.Content), nil
}

func readSSEStream(r io.Reader, onToken func(string)) (string, error) {
	scanner := bufio.NewScanner(r)
	// Allow large SSE lines (up to 1MB).
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var full strings.Builder
	filter := newThinkFilter(onToken)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk chatResponse
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta.Content
		if delta == "" {
			continue
		}
		full.WriteString(delta)
		filter.Write(delta)
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read LLM stream: %w", err)
	}
	filter.Flush()
	return StripThink(full.String()), nil
}

// thinkFilter suppresses <think>...</think> blocks from streamed tokens while
// forwarding normal content immediately.
type thinkFilter struct {
	emit       func(string)
	inThink    bool
	buf        string
	trimLeadWS bool
}

func newThinkFilter(emit func(string)) *thinkFilter {
	return &thinkFilter{emit: emit}
}

func (f *thinkFilter) Write(s string) {
	f.buf += s
	for len(f.buf) > 0 {
		if f.inThink {
			if idx := strings.Index(f.buf, "</think>"); idx != -1 {
				f.buf = f.buf[idx+len("</think>"):]
				f.inThink = false
				f.trimLeadWS = true
				continue
			}
			// Keep at most len("</think>")-1 trailing bytes in case the tag is split across chunks.
			const keep = len("</think>") - 1
			if len(f.buf) > keep {
				f.buf = f.buf[len(f.buf)-keep:]
			}
			return
		}

		if f.trimLeadWS {
			f.buf = strings.TrimLeft(f.buf, " \t\r\n")
			if f.buf == "" {
				return
			}
			f.trimLeadWS = false
		}

		if idx := strings.Index(f.buf, "<think>"); idx != -1 {
			if idx > 0 {
				f.emit(f.buf[:idx])
			}
			f.buf = f.buf[idx+len("<think>"):]
			f.inThink = true
			continue
		}

		// Hold back a potential partial "<think>" prefix at the tail.
		hold := partialPrefixLen(f.buf, "<think>")
		safe := len(f.buf) - hold
		if safe > 0 {
			f.emit(f.buf[:safe])
			f.buf = f.buf[safe:]
		}
		return
	}
}

func (f *thinkFilter) Flush() {
	if !f.inThink && f.buf != "" {
		f.emit(f.buf)
	}
	f.buf = ""
}

func partialPrefixLen(s, tag string) int {
	maxCheck := len(tag) - 1
	if len(s) < maxCheck {
		maxCheck = len(s)
	}
	for n := maxCheck; n > 0; n-- {
		if strings.HasSuffix(s, tag[:n]) {
			return n
		}
	}
	return 0
}
