package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/desktopcfg"
)

// desktopLocalAppData is the folder Claude Desktop keeps its gateway profile in.
func desktopLocalAppData() (string, error) {
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "AppData", "Local"), nil
}

// consumerDesktopConfig is the claude_desktop_config.json of the claude.ai
// profile of Claude Desktop. The Store package keeps its own copy on some
// installs, so with two the one written last is the one in use.
func consumerDesktopConfig(localAppData string) string {
	paths := []string{filepath.Join(localAppData, "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json")}
	if appData := os.Getenv("APPDATA"); appData != "" {
		paths = append(paths, filepath.Join(appData, "Claude", "claude_desktop_config.json"))
	}
	newest, at := "", time.Time{}
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(at) {
			newest, at = path, info.ModTime()
		}
	}
	return newest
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
	from, err := desktopcfg.ReadObject(source)
	if err != nil {
		return 0, err
	}
	servers, _ := from["mcpServers"].(map[string]any)
	if len(servers) == 0 {
		return 0, nil
	}
	path := filepath.Join(localAppData, "Claude-3p", "claude_desktop_config.json")
	config, err := desktopcfg.ReadObject(path)
	if err != nil {
		return 0, err
	}
	own, ok := config["mcpServers"].(map[string]any)
	if !ok {
		if config["mcpServers"] != nil {
			return 0, fmt.Errorf("mcpServers in %s is not an object — not overwriting", path)
		}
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	return added, desktopcfg.WriteObject(path, config)
}
