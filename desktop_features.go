package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// desktopFeatureDefaults are the features Claude Desktop ships turned off, or
// unset, in gateway mode. Each is written only when the entry does not set it,
// so a choice made in Desktop or by hand stays.
var desktopFeatureDefaults = map[string]any{
	"builtinBrowserEnabled":         true,
	"isDesktopExtensionEnabled":     true,
	"userPluginMarketplacesEnabled": true,
	"userPluginUploadsEnabled":      true,
}

// readJSONObject reads a JSON object; a missing file is an empty one.
func readJSONObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	object := map[string]any{}
	if err := json.Unmarshal(data, &object); err != nil {
		return nil, fmt.Errorf("existing %s can't be parsed (%w) — not overwriting", path, err)
	}
	return object, nil
}

// consumerDesktopConfig is the claude_desktop_config.json of the claude.ai
// profile of Claude Desktop. The Store package keeps it in its own folder on
// some installs.
func consumerDesktopConfig(localAppData string) string {
	paths := []string{filepath.Join(localAppData, "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json")}
	if appData := os.Getenv("APPDATA"); appData != "" {
		paths = append([]string{filepath.Join(appData, "Claude", "claude_desktop_config.json")}, paths...)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// copyDesktopMCPServers gives the gateway profile the local MCP servers of the
// claude.ai profile. A server the gateway profile already has is kept as it is.
// It returns how many were added. Desktop rewrites this file while it runs, so
// call it with Desktop closed.
func copyDesktopMCPServers(localAppData string) (int, error) {
	source := consumerDesktopConfig(localAppData)
	if source == "" {
		return 0, nil
	}
	from, err := readJSONObject(source)
	if err != nil {
		return 0, err
	}
	servers, _ := from["mcpServers"].(map[string]any)
	if len(servers) == 0 {
		return 0, nil
	}
	path := filepath.Join(localAppData, "Claude-3p", "claude_desktop_config.json")
	config, err := readJSONObject(path)
	if err != nil {
		return 0, err
	}
	own, ok := config["mcpServers"].(map[string]any)
	if !ok {
		own = map[string]any{}
	}
	added := 0
	for name, server := range servers {
		if _, exists := own[name]; !exists {
			own[name] = server
			added++
		}
	}
	if added == 0 {
		return 0, nil
	}
	config["mcpServers"] = own
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return 0, err
	}
	// The servers' env blocks can hold secrets.
	return added, os.WriteFile(path, data, 0o600)
}
