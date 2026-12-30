package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/desktopcfg"
)

func desktopGatewayURL(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/desktop") {
		return base
	}
	return base + "/desktop"
}

// Desktop validates gateway route names separately from its discovery parser.
// The scoped adapter supplies compatible routes while these labels retain the
// real model name and Kiro ID. Never infer effort or context from a route name.
func desktopInferenceEntries(rows []desktopModel) []map[string]any {
	entries := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		entry := map[string]any{
			"name":          row.ID,
			"labelOverride": fmt.Sprintf("%s · %s", row.DisplayName, row.KiroModelID),
			"supports1m":    row.MaxInputTokens >= 1_000_000,
		}
		if row.MaxInputTokens >= 1_000_000 {
			entry["prefer1m"] = true
		}
		if row.FamilyTier != "" {
			entry["anthropicFamilyTier"] = row.FamilyTier
		}
		if strings.HasPrefix(row.KiroModelID, "claude-") && len(row.EffortLevels) > 0 {
			// This is the same Claude version, expressed in Desktop's canonical
			// spelling, not a capability stand-in for a different vendor's model.
			entry["behavesAs"] = strings.ReplaceAll(row.KiroModelID, ".", "-")
		}
		// A ceiling may narrow known Claude metadata, but cannot invent an
		// effort selector for an opaque route with no backend effort schema.
		for _, level := range []string{"max", "xhigh", "high", "medium", "low"} {
			found := false
			for _, supported := range row.EffortLevels {
				if level == supported {
					entry["maxEffort"] = level
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		entries = append(entries, entry)
	}
	return entries
}

// errDesktopRoutesMissing means the proxy on the port predates the /desktop
// routes. The caller keeps Desktop working on the plain gateway URL.
var errDesktopRoutesMissing = errors.New("the running proxy has no /desktop routes")

func ensureDesktopModelsGatewayConfig(base string) error {
	gateway := desktopGatewayURL(base)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get(gateway + "/v1/models")
	if err != nil {
		return fmt.Errorf("read Desktop model routes: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errDesktopRoutesMissing
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Desktop model routes returned HTTP %d; rebuild and restart the proxy", resp.StatusCode)
	}
	var catalog desktopModelList
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&catalog); err != nil {
		return fmt.Errorf("decode Desktop model routes: %w", err)
	}
	if len(catalog.Data) == 0 || catalog.HasMore {
		return fmt.Errorf("Desktop model route list is empty or incomplete")
	}
	seen := make(map[string]bool)
	for _, row := range catalog.Data {
		if row.ID == "" || row.KiroModelID == "" || row.DisplayName == "" || seen[row.ID] {
			return fmt.Errorf("invalid or duplicate Desktop model route")
		}
		seen[row.ID] = true
	}
	if err := ensureDesktopGatewayConfig(gateway); err != nil {
		return err
	}
	local, err := desktopLocalAppData()
	if err != nil {
		return err
	}
	path := filepath.Join(local, "Claude-3p", "configLibrary", desktopcfg.GatewayID+".json")
	entry, err := desktopcfg.ReadObject(path)
	if err != nil {
		return err
	}
	entry["inferenceModels"] = desktopInferenceEntries(catalog.Data)
	entry["modelDiscoveryEnabled"] = true
	return desktopcfg.WriteObject(path, entry)
}
