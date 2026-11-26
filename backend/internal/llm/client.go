// Package llm is a minimal OpenAI-compatible chat-completions client.
// Configure via LLM_BASE_URL / LLM_API_KEY / LLM_MODEL; without a key the
// client reports Disabled and callers fall back to scripted replies.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// Message is one chat turn. Content is a plain string for text-only turns;
// Parts makes it multimodal (text + image/PDF) and is serialised as the
// OpenAI/OpenRouter content array instead.
type Message struct {
	Role    string `json:"role"` // "user" | "assistant"
	Content string `json:"content"`
	Parts   []Part `json:"-"`
}

// Part is one item of a multimodal message.
type Part struct {
	Type     string    `json:"type"` // "text" | "image_url" | "file"
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
	File     *FileData `json:"file,omitempty"`
}

// ImageURL carries an inline data: URL (base64) or a public https image URL.
type ImageURL struct {
	URL string `json:"url"`
}

// FileData carries an inline document (OpenRouter file format). Vision models
// on the gateway read PDFs natively, so no separate file-parser plugin is
// needed.
type FileData struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"` // data:<mime>;base64,...
}

// MarshalJSON emits `content` as a string for text turns and as an array for
// multimodal turns, which is what OpenAI-compatible gateways expect.
func (m Message) MarshalJSON() ([]byte, error) {
	if len(m.Parts) == 0 {
		type plain struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		return json.Marshal(plain{Role: m.Role, Content: m.Content})
	}
	type rich struct {
		Role    string `json:"role"`
		Content []Part `json:"content"`
	}
	return json.Marshal(rich{Role: m.Role, Content: m.Parts})
}

type Client struct {
	baseURL     string
	apiKey      string
	model       string
	temperature float64
	http        *http.Client
	// sleep is overridable in tests to avoid real backoff delays.
	sleep func(time.Duration)
}

// sleepFor waits between retry attempts.
func (c *Client) sleepFor(d time.Duration) {
	if c.sleep != nil {
		c.sleep(d)
		return
	}
	time.Sleep(d)
}

// backoffFor is the pause after a failed attempt. A heavy request (a scanned
// PDF) can need longer than a plain text turn, so the second pause is longer.
func backoffFor(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 2 * time.Second
	default:
		return 6 * time.Second
	}
}

// NewFromEnv builds a client from LLM_* env vars (all optional).
// LLM_TEMPERATURE defaults to 0 (model default) — set 0.3 to match
// sadcontent's cleaning calls.
func NewFromEnv() *Client {
	base := os.Getenv("LLM_BASE_URL")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	model := os.Getenv("LLM_MODEL")
	if model == "" {
		model = "gpt-4o-mini"
	}
	temp := 0.0
	if v := os.Getenv("LLM_TEMPERATURE"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			temp = f
		}
	}
	return &Client{
		baseURL:     base,
		apiKey:      os.Getenv("LLM_API_KEY"),
		model:       model,
		temperature: temp,
		http:        &http.Client{Timeout: 45 * time.Second},
	}
}

// NewWithModel builds the env-configured client but with an explicit model
// (used by the coach to run on a stronger model than content cleaning) and a
// longer timeout, since reading a scanned PDF/photo can exceed 45s.
func NewWithModel(model string) *Client {
	c := NewFromEnv()
	if model != "" {
		c.model = model
	}
	c.http = &http.Client{Timeout: 120 * time.Second}
	return c
}

// Enabled reports whether a real LLM endpoint is configured.
func (c *Client) Enabled() bool { return c != nil && c.apiKey != "" }

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature *float64  `json:"temperature,omitempty"` // nil = provider default
}

type chatResponse struct {
	Choices []struct {
		Message Message `json:"message"`
	} `json:"choices"`
}

// Chat sends the system prompt + history and returns the assistant reply.
func (c *Client) Chat(ctx context.Context, system string, history []Message) (string, error) {
	if !c.Enabled() {
		return "", fmt.Errorf("llm not configured")
	}
	msgs := make([]Message, 0, len(history)+1)
	msgs = append(msgs, Message{Role: "system", Content: system})
	msgs = append(msgs, history...)
	reqBody := chatRequest{Model: c.model, Messages: msgs}
	if c.temperature != 0 {
		t := c.temperature
		reqBody.Temperature = &t
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}
	// Gateways occasionally return a transient 5xx — sometimes for a heavy
	// multimodal request minute. Retry those (and dropped connections) a few
	// times with a growing pause before surfacing the error.
	var raw []byte
	status := 0
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		resp, err := c.http.Do(req)
		if err != nil {
			// A dropped connection is as transient as a 5xx, unless the caller
			// cancelled or the deadline passed.
			lastErr = err
			if ctx.Err() != nil || attempt == 3 {
				return "", err
			}
			c.sleepFor(backoffFor(attempt))
			continue
		}
		raw, err = io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			if ctx.Err() != nil || attempt == 3 {
				return "", err
			}
			c.sleepFor(backoffFor(attempt))
			continue
		}
		lastErr = nil
		status = resp.StatusCode
		if status != http.StatusInternalServerError && status != http.StatusBadGateway &&
			status != http.StatusServiceUnavailable && status != http.StatusGatewayTimeout {
			break
		}
		if attempt < 3 {
			c.sleepFor(backoffFor(attempt))
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("llm http %d", status)
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("llm bad json: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("llm empty choices")
	}
	return out.Choices[0].Message.Content, nil
}
