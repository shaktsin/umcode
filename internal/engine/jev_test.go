package engine

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/shaktsin/umcode/internal/protocol"
	"github.com/shaktsin/umcode/internal/secrets"
)

type jevTransport func(*http.Request) (*http.Response, error)

func (f jevTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestJevReviewContract(t *testing.T) {
	state := jevEvidence([]protocol.Item{
		{TurnID: "old", Kind: protocol.ItemUserMessage, Text: "other turn"},
		{TurnID: "new", Kind: protocol.ItemUserMessage, Text: "Fix the parser"},
		{TurnID: "new", Kind: protocol.ItemAgentMessage, Text: "Fixed it"},
		{TurnID: "new", Kind: protocol.ItemFileChange, Data: json.RawMessage(`{"path":"parser.go","diff":"+changed"}`)},
		{TurnID: "new", Kind: protocol.ItemToolCall, Tool: &protocol.ToolCallData{Name: "verification.run", Output: "pass API_KEY=private"}},
		{TurnID: "new", Kind: protocol.ItemToolCall, Tool: &protocol.ToolCallData{Name: "file.read", Output: "unrelated"}},
	}, "new")
	for _, tc := range []struct {
		name     string
		status   int
		response string
		want     string
	}{
		{"review", 200, `{"answers":{"review":{"type":"choice","choice":"Supported"}}}`, "Supported"},
		{"bad key", 401, "private provider error", ""},
		{"unexpected choice", 200, `{"answers":{"review":{"type":"choice","choice":"unknown"}}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: jevTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "POST" || r.URL.String() != "https://api.typesafe.ai/v1/systemone" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Fatal("unexpected API request")
				}
				var payload struct {
					Model     string
					State     jevState
					Questions map[string]struct {
						Type     string
						Criteria map[string]string
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Fatal(err)
				}
				s := payload.State
				if payload.Model != "jev-latest" || payload.Questions["review"].Type != "choice" || len(payload.Questions["review"].Criteria) != 3 || s.Request != "Fix the parser" || s.Reply != "Fixed it" || len(s.Diffs) != 1 || !strings.Contains(s.Diffs[0], "+changed") || len(s.Checks) != 1 || !strings.Contains(s.Checks[0], "pass") || strings.Contains(s.Checks[0], "private") {
					t.Fatal("incorrect review payload")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}
			got, err := requestJevReview(t.Context(), client, "fixture", state)
			if got != tc.want || (err == nil) != (tc.want != "") {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
func TestJevKeyLifecycle(t *testing.T) {
	e := &Engine{Secrets: secrets.NewMemoryStore()}
	if ok, err := e.JevKeyStatus(); ok || err != nil {
		t.Fatalf("before save: %t %v", ok, err)
	}
	if err := e.SetJevKey("fixture"); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.JevKeyStatus(); !ok || err != nil {
		t.Fatalf("after save: %t %v", ok, err)
	}
	if err := e.RemoveJevKey(); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.JevKeyStatus(); ok || err != nil {
		t.Fatalf("after removal: %t %v", ok, err)
	}
}
