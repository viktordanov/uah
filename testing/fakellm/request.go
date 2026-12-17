package fakellm

import (
	"encoding/json"
	"strings"
)

func parseRequest(body []byte) Request {
	var raw struct {
		Model       string `json:"model"`
		ServiceTier string `json:"service_tier"`
		CacheKey    string `json:"prompt_cache_key"`
		Reasoning   struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Text struct {
			Verbosity string `json:"verbosity"`
		} `json:"text"`
		Tools []struct {
			Type       string          `json:"type"`
			Name       string          `json:"name"`
			Parameters json.RawMessage `json:"parameters"`
		} `json:"tools"`
		Input []struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
			Output  json.RawMessage `json:"output"`
			CallID  string          `json:"call_id"`
			// Reasoning is a configuration_update's.
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		} `json:"input"`
	}
	var items struct {
		Input []json.RawMessage `json:"input"`
		Tools []json.RawMessage `json:"tools"`
	}
	_ = json.Unmarshal(body, &raw)
	_ = json.Unmarshal(body, &items)
	req := Request{Model: raw.Model, ServiceTier: raw.ServiceTier, Effort: raw.Reasoning.Effort, Verbosity: raw.Text.Verbosity, Tools: map[string]string{}, Input: items.Input, ToolDefs: items.Tools, CacheKey: raw.CacheKey}
	for _, t := range raw.Tools {
		if t.Type == "tool_search" {
			t.Name = t.Type
		}
		req.Tools[t.Name] = string(t.Parameters)
		req.ToolNames = append(req.ToolNames, t.Name)
	}
	for _, in := range raw.Input {
		if in.Type == "function_call_output" || in.Type == "custom_tool_call_output" {
			req.ToolOutputs = append(req.ToolOutputs, strings.Join(texts(in.Output), ""))
			req.ToolImages = append(req.ToolImages, images(in.Output)...)

			continue
		}
		if in.Type == "configuration_update" {
			req.EffortUpdates = append(req.EffortUpdates, in.Reasoning.Effort)

			continue
		}
		if in.Type == "function_call" || in.Type == typeCustomCall {
			req.CallIDs = append(req.CallIDs, in.CallID)

			continue
		}
		switch in.Role {
		case "user":
			req.UserTexts = append(req.UserTexts, texts(in.Content)...)
		case "system":
			req.System += strings.Join(texts(in.Content), "\n")
		case "developer":
			req.DeveloperTexts = append(req.DeveloperTexts, texts(in.Content)...)
		}
	}

	return req
}

// images reads the image URLs in content parts.
func images(content json.RawMessage) []string {
	var parts []struct {
		ImageURL string `json:"image_url"`
	}
	_ = json.Unmarshal(content, &parts)
	var out []string
	for _, p := range parts {
		if p.ImageURL != "" {
			out = append(out, p.ImageURL)
		}
	}

	return out
}

// texts reads message content: a string, or parts with text.
func texts(content json.RawMessage) []string {
	var text string
	if json.Unmarshal(content, &text) == nil {
		return []string{text}
	}
	var parts []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(content, &parts)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, p.Text)
	}

	return out
}
