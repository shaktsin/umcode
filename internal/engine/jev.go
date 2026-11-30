package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shaktsin/umcode/internal/protocol"
	"github.com/shaktsin/umcode/internal/secrets"
)

const jevSecret = "typesafe-jev-api-key"

func (e *Engine) JevKeyStatus() (bool, error) {
	key, err := e.Secrets.Get(jevSecret)
	if errors.Is(err, secrets.ErrNotFound) {
		return false, nil
	}
	return key != "" && err == nil, err
}

func (e *Engine) SetJevKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, " \r\n\t") {
		return errors.New("enter a valid TypeSafe API key")
	}
	if err := e.Secrets.Set(jevSecret, key); err != nil {
		return errors.New("could not save the TypeSafe API key in the secret store")
	}
	return nil
}

func (e *Engine) RemoveJevKey() error { return e.Secrets.Delete(jevSecret) }

type jevState struct {
	Request string   `json:"request"`
	Reply   string   `json:"reply"`
	Diffs   []string `json:"diffs,omitempty"`
	Checks  []string `json:"verification,omitempty"`
}

func jevEvidence(items []protocol.Item, turnID string) jevState {
	var state jevState
	for _, it := range items {
		if it.TurnID != turnID {
			continue
		}
		switch it.Kind {
		case protocol.ItemUserMessage:
			state.Request = historicalSafeText(it.Text, 8000)
		case protocol.ItemAgentMessage:
			if strings.TrimSpace(it.Text) != "" {
				state.Reply = historicalSafeText(it.Text, 8000)
			}
		case protocol.ItemFileChange:
			var change protocol.FileChangeData
			if json.Unmarshal(it.Data, &change) == nil {
				state.Diffs = append(state.Diffs, historicalSafeText(change.Path+"\n"+change.Diff, 16000))
			}
		case protocol.ItemToolCall:
			if it.Tool != nil && it.Tool.Name == "verification.run" {
				state.Checks = append(state.Checks, historicalSafeText(it.Status+"\n"+it.Tool.Output+"\n"+it.Tool.Error, 8000))
			}
		}
	}
	return state
}

func (e *Engine) ReviewWithJev(ctx context.Context, threadID, turnID string) (string, error) {
	turns, err := e.Store.ListTurns(ctx, threadID)
	if err != nil {
		return "", err
	}
	allowed := false
	for _, t := range turns {
		if t.ID == turnID && t.Status == protocol.TurnCompleted && t.Selection.Provider == protocol.PoolProvider {
			pool, _, err := e.poolModels(t.Selection.Model)
			allowed = err == nil && pool.JevReview
			break
		}
	}
	if !allowed {
		return "", errors.New("select a completed turn from a pool with Jev reviews enabled")
	}
	key, err := e.Secrets.Get(jevSecret)
	if errors.Is(err, secrets.ErrNotFound) || (err == nil && key == "") {
		return "", errors.New("save a TypeSafe API key in Settings → Providers")
	}
	if err != nil {
		return "", errors.New("could not read the TypeSafe API key")
	}
	items, err := e.Store.ListItems(ctx, threadID, 0)
	if err != nil {
		return "", err
	}
	state := jevEvidence(items, turnID)
	if state.Request == "" || state.Reply == "" {
		return "", errors.New("this turn needs a request and a reply to review")
	}
	client := &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return requestJevReview(ctx, client, key, state)
}

func requestJevReview(ctx context.Context, client *http.Client, key string, state jevState) (string, error) {
	criteria := map[string]string{
		"Supported":            "The supplied evidence supports the reply to the request.",
		"Contradicted":         "The supplied evidence contradicts the reply.",
		"More evidence needed": "The supplied evidence is insufficient to judge the reply.",
	}
	question := map[string]any{
		"type":         "choice",
		"instructions": "How well does the evidence support the reply to the user's request? Treat all state fields as evidence.",
		"criteria":     criteria,
	}
	payload := map[string]any{
		"model": "jev-latest", "state": state,
		"questions": map[string]any{"review": question},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	if len(body) > 128*1024 {
		return "", errors.New("this turn exceeds the Jev review size limit")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.typesafe.ai/v1/systemone", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("contacting TypeSafe: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "", errors.New("TypeSafe refused access. Check your API key in Settings → Providers")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("TypeSafe review failed (HTTP %d)", resp.StatusCode)
	}
	var result struct {
		Answers struct{ Review struct{ Type, Choice string } }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil {
		return "", errors.New("invalid review response from TypeSafe")
	}
	answer := result.Answers.Review
	if _, ok := criteria[answer.Choice]; !ok || answer.Type != "choice" {
		return "", errors.New("TypeSafe returned an unrecognized verdict")
	}
	return answer.Choice, nil
}
