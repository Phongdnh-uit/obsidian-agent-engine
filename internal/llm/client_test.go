package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClipAndStripThink(t *testing.T) {
	if got := Clip("abcdef", 10); got != "abcdef" {
		t.Fatalf("Clip short: got %q", got)
	}
	long := Clip(strings.Repeat("x", 100)+"END", 50)
	if len([]rune(long)) >= 100 || !strings.HasPrefix(long, "xxx") || !strings.HasSuffix(long, "END") {
		t.Fatalf("Clip long unexpected: %q", long)
	}
	if got := StripThink("<think>reasoning</think>\nResult"); got != "Result" {
		t.Fatalf("StripThink: got %q", got)
	}
	if got := StripThink("no think"); got != "no think" {
		t.Fatalf("StripThink plain: got %q", got)
	}
}

func TestOpenAIClientNonStreamingAndStreaming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if strings.Contains(r.URL.Path, "stream") {
			w.Header().Set("Content-Type", "text/event-stream")
			chunks := []string{
				"<thi", "nk>hidden", "</th", "ink>\n\n", "Hello ", "world!",
			}
			for _, ch := range chunks {
				fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", ch)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"<think>abc</think>\nFinal answer"}}]}`)
	}))
	defer srv.Close()

	client := NewOpenAIClient(srv.URL+"/chat", "qwen3:4b", "secret", 5*time.Second)
	ans, err := client.Ask(context.Background(), Request{Prompt: "hi", Think: false})
	if err != nil {
		t.Fatalf("Ask failed: %v", err)
	}
	if ans != "Final answer" {
		t.Fatalf("got %q, want %q", ans, "Final answer")
	}

	streamClient := NewOpenAIClient(srv.URL+"/stream", "qwen3:4b", "secret", 5*time.Second)
	var streamed strings.Builder
	ans, err = streamClient.Ask(context.Background(), Request{
		Prompt:  "hi",
		Think:   true,
		OnToken: func(tok string) { streamed.WriteString(tok) },
	})
	if err != nil {
		t.Fatalf("streaming Ask failed: %v", err)
	}
	if ans != "Hello world!" {
		t.Fatalf("stream full: got %q, want %q", ans, "Hello world!")
	}
	if streamed.String() != "Hello world!" {
		t.Fatalf("stream emitted: got %q, want %q", streamed.String(), "Hello world!")
	}
}
