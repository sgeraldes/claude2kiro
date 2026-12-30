package main

import (
	"encoding/json"
	"strings"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

// rewriteDesktopIdentity fixes the host-generated identity statement in trusted
// system channels. It deliberately leaves user, assistant and tool content alone.
func rewriteDesktopIdentity(body []byte, route string, model models.KiroModel) ([]byte, bool, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, false, err
	}
	name := model.ModelName
	if name == "" {
		name = model.ModelID
	}
	identity := "The selected model for this session is " + name + " (exact Kiro gateway model ID: " + model.ModelID + "). For questions about this session's selected model, report that display name and exact gateway model ID."
	if model.ModelID == "auto" {
		identity = "The selected Kiro model is Auto (model ID: auto). Kiro selects the underlying model dynamically; the gateway does not provide its identity."
	}
	rewrite := func(text string) string {
		text = strings.ReplaceAll(text, "You are powered by the model "+route+".", identity)
		base := route
		if strings.HasSuffix(strings.ToLower(base), "[1m]") {
			base = base[:len(base)-4]
		}
		return strings.ReplaceAll(text, "You are powered by the model "+base+".", identity)
	}
	changed := false
	if system, ok := root["system"]; ok {
		updated, didChange, err := rewriteDesktopSystemContent(system, rewrite)
		if err != nil {
			return nil, false, err
		}
		if didChange {
			root["system"], changed = updated, true
		}
	}
	if raw, ok := root["messages"]; ok {
		var messages []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &messages); err != nil {
			return nil, false, err
		}
		messagesChanged := false
		for _, message := range messages {
			var role string
			if json.Unmarshal(message["role"], &role) != nil || role != "system" {
				continue
			}
			content, ok := message["content"]
			if !ok {
				continue
			}
			updated, didChange, err := rewriteDesktopSystemContent(content, rewrite)
			if err != nil {
				return nil, false, err
			}
			if didChange {
				message["content"], messagesChanged = updated, true
			}
		}
		if messagesChanged {
			root["messages"], _ = json.Marshal(messages)
			changed = true
		}
	}
	if !changed {
		return body, false, nil
	}
	updated, err := json.Marshal(root)
	return updated, true, err
}

func rewriteDesktopSystemContent(raw json.RawMessage, rewrite func(string) string) (json.RawMessage, bool, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		updated := rewrite(text)
		if updated == text {
			return raw, false, nil
		}
		result, err := json.Marshal(updated)
		return result, true, err
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, false, err
	}
	changed := false
	for _, block := range blocks {
		var kind string
		if json.Unmarshal(block["type"], &kind) != nil || kind != "text" || json.Unmarshal(block["text"], &text) != nil {
			continue
		}
		updated := rewrite(text)
		if updated != text {
			block["text"], _ = json.Marshal(updated)
			changed = true
		}
	}
	if !changed {
		return raw, false, nil
	}
	result, err := json.Marshal(blocks)
	return result, true, err
}
