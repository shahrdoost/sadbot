package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChat_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if req.Model != "test-model" || len(req.Messages) != 2 || req.Messages[0].Role != "system" {
			t.Fatalf("request = %+v", req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "سلام!"}}},
		})
	}))
	defer srv.Close()

	c := &Client{baseURL: srv.URL + "/v1", apiKey: "test-key", model: "test-model", http: srv.Client()}
	got, err := c.Chat(context.Background(), "system-prompt", []Message{{Role: "user", Content: "سلام"}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got != "سلام!" {
		t.Fatalf("got = %q", got)
	}
}

func TestChat_DisabledWithoutKey(t *testing.T) {
	c := &Client{baseURL: "http://x", model: "m", http: http.DefaultClient}
	if c.Enabled() {
		t.Fatal("must be disabled without key")
	}
	if _, err := c.Chat(context.Background(), "s", nil); err == nil {
		t.Fatal("Chat must fail when disabled")
	}
	var nilClient *Client
	if nilClient.Enabled() {
		t.Fatal("nil client must be disabled")
	}
}

func TestChat_HTTPErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiKey: "k", model: "m", http: srv.Client()}
	if _, err := c.Chat(context.Background(), "s", nil); err == nil {
		t.Fatal("429 must error")
	}
}

func TestChat_RetriesTransient5xx(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "ok"}}},
		})
	}))
	defer srv.Close()
	var waits []time.Duration
	c := &Client{
		baseURL: srv.URL, apiKey: "k", model: "m", http: srv.Client(),
		sleep: func(d time.Duration) { waits = append(waits, d) },
	}
	got, err := c.Chat(context.Background(), "s", nil)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got != "ok" || calls != 3 {
		t.Fatalf("got %q after %d calls", got, calls)
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 6*time.Second {
		t.Fatalf("backoff = %v", waits)
	}
}

func TestChat_GivesUpAfterThree5xx(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiKey: "k", model: "m", http: srv.Client(),
		sleep: func(time.Duration) {}}
	_, err := c.Chat(context.Background(), "s", nil)
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("err = %v, want llm http 502", err)
	}
	if calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestChat_RetriesDroppedConnection(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			// close the connection without a response (gateway reset)
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("hijacker unavailable")
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "ok"}}},
		})
	}))
	defer srv.Close()
	c := &Client{baseURL: srv.URL, apiKey: "k", model: "m", http: srv.Client(),
		sleep: func(time.Duration) {}}
	got, err := c.Chat(context.Background(), "s", nil)
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if got != "ok" || calls != 2 {
		t.Fatalf("got %q after %d calls", got, calls)
	}
}

func TestMessageMarshalMultimodal(t *testing.T) {
	b, err := json.Marshal(Message{Role: "user", Parts: []Part{
		{Type: "text", Text: "این برنامهٔ قبلی من است."},
		{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,AA"}},
	}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got struct {
		Role    string           `json:"role"`
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, b)
	}
	if got.Role != "user" || len(got.Content) != 2 {
		t.Fatalf("got = %+v", got)
	}
	if got.Content[0]["type"] != "text" || got.Content[0]["text"] == "" {
		t.Fatalf("text part = %+v", got.Content[0])
	}
	img, _ := got.Content[1]["image_url"].(map[string]any)
	if img == nil || img["url"] != "data:image/png;base64,AA" {
		t.Fatalf("image part = %+v", got.Content[1])
	}

	plain, _ := json.Marshal(Message{Role: "user", Content: "سلام"})
	if string(plain) != `{"role":"user","content":"سلام"}` {
		t.Fatalf("text-only message = %s", plain)
	}
}
