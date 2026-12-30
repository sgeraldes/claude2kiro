package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/sgeraldes/claude2kiro/internal/models"
)

const desktopModelPrefix = "claude-kiro-"

type desktopModel struct {
	Type           string   `json:"type"`
	ID             string   `json:"id"`
	DisplayName    string   `json:"display_name"`
	Description    string   `json:"description"`
	KiroModelID    string   `json:"kiro_model_id"`
	EffortLevels   []string `json:"kiro_effort_levels"`
	MaxInputTokens int      `json:"max_input_tokens,omitempty"`
	MaxTokens      int      `json:"max_tokens,omitempty"`
	FamilyTier     string   `json:"anthropic_family_tier,omitempty"`
}

type desktopModelList struct {
	Data    []desktopModel `json:"data"`
	HasMore bool           `json:"has_more"`
	FirstID *string        `json:"first_id"`
	LastID  *string        `json:"last_id"`
}

func desktopModels(catalog []models.KiroModel) desktopModelList {
	// Keep all Kiro IDs reserved, including actual Claude IDs. Assign aliases
	// in sorted order so collision resolution is independent of discovery order.
	used := make(map[string]bool, len(catalog))
	var nonClaude []string
	for _, model := range catalog {
		if model.ModelID == "" || used[model.ModelID] {
			continue
		}
		used[model.ModelID] = true
		if !strings.HasPrefix(strings.ToLower(model.ModelID), "claude-") {
			nonClaude = append(nonClaude, model.ModelID)
		}
	}
	sort.Strings(nonClaude)
	aliases := make(map[string]string, len(nonClaude))
	for _, id := range nonClaude {
		digest := sha256.Sum256([]byte(id))
		base := fmt.Sprintf("%s%x", desktopModelPrefix, digest[:8])
		alias := base
		for suffix := 1; used[alias]; suffix++ {
			alias = base + "-" + strconv.Itoa(suffix)
		}
		used[alias] = true
		aliases[id] = alias
	}

	list := desktopModelList{Data: make([]desktopModel, 0, len(catalog))}
	for _, model := range catalog {
		if model.ModelID == "" || !used[model.ModelID] {
			continue
		}
		delete(used, model.ModelID)
		row := desktopModel{
			Type:           "model",
			ID:             model.ModelID,
			DisplayName:    model.ModelName,
			KiroModelID:    model.ModelID,
			EffortLevels:   append([]string{}, model.EffortLevels()...),
			MaxInputTokens: model.TokenLimits.MaxInputTokens,
			MaxTokens:      model.TokenLimits.MaxOutputTokens,
		}
		if row.DisplayName == "" {
			row.DisplayName = row.KiroModelID
		}
		if alias := aliases[model.ModelID]; alias != "" {
			row.ID = alias
			// The explicit route passes Desktop's identifier check without
			// claiming an Anthropic family. A tier here would also redirect
			// Claude Code's short-name aliases (such as sonnet) to this model.
		}
		effort := "none"
		if len(row.EffortLevels) > 0 {
			effort = strings.Join(row.EffortLevels, ", ")
		}
		row.Description = fmt.Sprintf("Kiro: %s. Effort: %s.", row.KiroModelID, effort)
		list.Data = append(list.Data, row)
	}
	if len(list.Data) > 0 {
		list.FirstID = &list.Data[0].ID
		list.LastID = &list.Data[len(list.Data)-1].ID
	}
	return list
}

// desktopModelHandler mounts the Desktop-specific Anthropic routes under
// /desktop. The regular routes receive the original Kiro ID and stream their
// response directly to the client.
func desktopModelHandler(next http.Handler, catalog func() []models.KiroModel) http.Handler {
	return http.StripPrefix("/desktop", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			allowOrigin(w, r)
			if r.Method == http.MethodOptions {
				answerPreflight(w, r, "GET, OPTIONS")
				return
			}
			if r.Method != http.MethodGet {
				writeNonStreamError(w, nil, http.StatusMethodNotAllowed, "invalid_request_error", "Only GET is supported")
				return
			}
			list := catalog()
			if len(list) == 0 {
				// Same fallback as /v1/models: offline or a cold catalog still
				// lists the curated Claude models instead of an empty picker.
				list = staticModelList()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(desktopModels(list))
		case "/v1/messages", countTokensPath:
			if r.Method != http.MethodPost || rewriteDesktopModel(w, r, catalog) {
				next.ServeHTTP(w, r)
			}
		default:
			http.NotFound(w, r)
		}
	}))
}

// discardDesktopJSON lets the decoder advance over another top-level field
// without copying it into a second request-sized value.
type discardDesktopJSON struct{}

func (*discardDesktopJSON) UnmarshalJSON([]byte) error { return nil }

func desktopModelValue(body []byte) (id string, start, end int, err error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return "", 0, 0, fmt.Errorf("expected a JSON object")
	}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return "", 0, 0, err
		}
		if key, ok := key.(string); !ok || !strings.EqualFold(key, "model") {
			if err := decoder.Decode(new(discardDesktopJSON)); err != nil {
				return "", 0, 0, err
			}
			continue
		}
		if end != 0 {
			return "", 0, 0, fmt.Errorf("duplicate model field")
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return "", 0, 0, err
		}
		if err := json.Unmarshal(value, &id); err != nil {
			return "", 0, 0, err
		}
		end = int(decoder.InputOffset())
		start = end - len(value)
	}
	if _, err := decoder.Token(); err != nil {
		return "", 0, 0, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "", 0, 0, fmt.Errorf("unexpected data after the JSON object")
	}
	return id, start, end, nil
}

func rewriteDesktopModel(w http.ResponseWriter, r *http.Request, catalog func() []models.KiroModel) bool {
	body, err := readRequestBody(w, r)
	_ = r.Body.Close()
	if err != nil {
		allowOrigin(w, r)
		if isTooLarge(err) {
			writeNonStreamError(w, nil, http.StatusRequestEntityTooLarge, "request_too_large", tooLargeMessage())
		} else {
			writeNonStreamError(w, nil, http.StatusBadRequest, "invalid_request_error", "Failed to read request body")
		}
		return false
	}
	id, start, end, err := desktopModelValue(body)
	if err != nil {
		allowOrigin(w, r)
		writeNonStreamError(w, nil, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("Failed to parse request body: %v", err))
		return false
	}

	var replacement []byte
	if strings.HasPrefix(strings.ToLower(id), desktopModelPrefix) {
		list := catalog()
		modelID, ok := resolveDesktopAlias(id, list)
		if !ok {
			allowOrigin(w, r)
			writeNonStreamError(w, nil, http.StatusBadRequest, "invalid_request_error", fmt.Sprintf("The Desktop model %q is unavailable. Refresh the model list and choose a Kiro model.", id))
			return false
		}
		w.Header().Set("X-Claude2Kiro-Model-ID", modelID)
		if modelID != id {
			replacement, _ = json.Marshal(modelID)
		}
		// Desktop also embeds its transport ID in a generated system sentence.
		// Rewrite that sentence only: never edit user text, tool results or prior
		// assistant replies merely because they contain a model route.
		for _, model := range list {
			if model.ModelID != modelID {
				continue
			}
			updated, changed, identityErr := rewriteDesktopIdentity(body, id, model)
			if identityErr != nil {
				allowOrigin(w, r)
				writeNonStreamError(w, nil, http.StatusBadRequest, "invalid_request_error", "Invalid Desktop system identity content")
				return false
			}
			if changed {
				body = updated
				_, start, end, err = desktopModelValue(body)
				if err != nil {
					allowOrigin(w, r)
					writeNonStreamError(w, nil, http.StatusInternalServerError, "api_error", fmt.Sprintf("Failed to locate the model field after the identity rewrite: %v", err))
					return false
				}
			}
			break
		}
	}

	r.GetBody = func() (io.ReadCloser, error) {
		if replacement == nil {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
		return io.NopCloser(io.MultiReader(bytes.NewReader(body[:start]), bytes.NewReader(replacement), bytes.NewReader(body[end:]))), nil
	}
	r.Body, _ = r.GetBody()
	// The identity rewrite can change the body even when the model id stays,
	// so the length is always recomputed from what the next handler reads.
	r.ContentLength = int64(len(body))
	if replacement != nil {
		r.ContentLength = int64(len(body) - (end - start) + len(replacement))
	}
	if r.Header.Get("Content-Length") != "" {
		r.Header = r.Header.Clone()
		r.Header.Set("Content-Length", strconv.FormatInt(r.ContentLength, 10))
	}
	return true
}

func resolveDesktopAlias(id string, catalog []models.KiroModel) (string, bool) {
	baseID := id
	var oneMillion bool
	if strings.HasSuffix(strings.ToLower(id), "[1m]") {
		baseID = id[:len(id)-len("[1m]")]
		oneMillion = true
	}
	for _, model := range desktopModels(catalog).Data {
		if model.ID == id || (oneMillion && model.ID == baseID && model.MaxInputTokens >= 1_000_000) {
			return model.KiroModelID, true
		}
	}
	return "", false
}
