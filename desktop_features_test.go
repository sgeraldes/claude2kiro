package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sgeraldes/claude2kiro/internal/desktopcfg"
)

// desktopDirs points both Desktop profiles at a temporary folder.
func desktopDirs(t *testing.T) (localAppData, appData string) {
	t.Helper()
	localAppData, appData = t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", localAppData)
	t.Setenv("APPDATA", appData)
	return localAppData, appData
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readObject(t *testing.T, path string) map[string]any {
	t.Helper()
	object, err := desktopcfg.ReadObject(path)
	if err != nil {
		t.Fatal(err)
	}
	return object
}

// The entry is completed: the four keys of the gateway are set, the features are
// turned on unless the entry says otherwise, and every other key stays.
func TestDesktopGatewayConfigKeepsWhatTheEntryHas(t *testing.T) {
	localAppData, _ := desktopDirs(t)
	path := filepath.Join(localAppData, "Claude-3p", "configLibrary", desktopcfg.GatewayID+".json")
	writeFile(t, path, `{"builtinBrowserEnabled":false,"deploymentDisplayName":"Mine","inferenceGatewayBaseUrl":"http://localhost:1"}`)

	if err := ensureDesktopGatewayConfig("http://localhost:8080"); err != nil {
		t.Fatal(err)
	}

	entry := readObject(t, path)
	for key, want := range map[string]any{
		"builtinBrowserEnabled": false, "deploymentDisplayName": "Mine",
		"inferenceGatewayBaseUrl": "http://localhost:8080", "inferenceProvider": "gateway",
		"isDesktopExtensionEnabled": true, "userPluginMarketplacesEnabled": true, "userPluginUploadsEnabled": true,
	} {
		if entry[key] != want {
			t.Errorf("%s = %v, want %v", key, entry[key], want)
		}
	}
}

func TestCopyDesktopMCPServers(t *testing.T) {
	localAppData, appData := desktopDirs(t)
	writeFile(t, filepath.Join(appData, "Claude", "claude_desktop_config.json"),
		`{"mcpServers":{"a":{"command":"new-a"},"b":{"command":"new-b","env":{"K":"v"}}},"preferences":{"x":1}}`)
	path := filepath.Join(localAppData, "Claude-3p", "claude_desktop_config.json")
	writeFile(t, path, `{"deploymentMode":"3p","mcpServers":{"a":{"command":"own-a"}}}`)

	for _, want := range []int{1, 0} {
		if added, err := copyDesktopMCPServers(localAppData); err != nil || added != want {
			t.Fatalf("added = %d, %v, want %d", added, err, want)
		}
	}

	config := readObject(t, path)
	servers := config["mcpServers"].(map[string]any)
	if servers["a"].(map[string]any)["command"] != "own-a" || servers["b"].(map[string]any)["command"] != "new-b" {
		t.Errorf("mcpServers = %v", servers)
	}
	if config["deploymentMode"] != "3p" || config["preferences"] != nil {
		t.Errorf("only mcpServers is copied: %v", config)
	}
}

func TestCopyDesktopMCPServersWithoutASource(t *testing.T) {
	localAppData, _ := desktopDirs(t)
	if added, err := copyDesktopMCPServers(localAppData); err != nil || added != 0 {
		t.Fatalf("added = %d, %v", added, err)
	}
	if _, err := os.Stat(filepath.Join(localAppData, "Claude-3p", "claude_desktop_config.json")); !os.IsNotExist(err) {
		t.Errorf("a file was created: %v", err)
	}
}

// Other entries of the library stay listed, and an entry that can't be parsed
// leaves _meta.json as it was.
func TestDesktopGatewayConfigKeepsTheLibrary(t *testing.T) {
	localAppData, _ := desktopDirs(t)
	dir := filepath.Join(localAppData, "Claude-3p", "configLibrary")
	meta := filepath.Join(dir, "_meta.json")
	entry := filepath.Join(dir, desktopcfg.GatewayID+".json")
	writeFile(t, meta, `{"entries":[{"id":"other"}],"extra":1}`)
	writeFile(t, entry, `{`)

	if err := ensureDesktopGatewayConfig("http://localhost:8080"); err == nil {
		t.Fatal("an entry that can't be parsed was accepted")
	}
	if data, err := os.ReadFile(meta); err != nil || string(data) != `{"entries":[{"id":"other"}],"extra":1}` {
		t.Fatalf("_meta.json changed: %s, %v", data, err)
	}

	writeFile(t, entry, `null`)
	if err := ensureDesktopGatewayConfig("http://localhost:8080"); err != nil {
		t.Fatal(err)
	}
	got := readObject(t, meta)
	if len(got["entries"].([]any)) != 2 || got["extra"] == nil || got["appliedId"] != desktopcfg.GatewayID {
		t.Errorf("_meta.json = %v", got)
	}
}

func TestCopyDesktopMCPServersTakesTheNewestSource(t *testing.T) {
	localAppData, appData := desktopDirs(t)
	old := filepath.Join(appData, "Claude", "claude_desktop_config.json")
	writeFile(t, old, `{"mcpServers":{"old":{}}}`)
	writeFile(t, filepath.Join(localAppData, "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json"), `{"mcpServers":{"new":{}}}`)
	hourAgo := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, hourAgo, hourAgo); err != nil {
		t.Fatal(err)
	}

	if _, err := copyDesktopMCPServers(localAppData); err != nil {
		t.Fatal(err)
	}
	servers := readObject(t, filepath.Join(localAppData, "Claude-3p", "claude_desktop_config.json"))["mcpServers"].(map[string]any)
	if _, ok := servers["new"]; !ok || len(servers) != 1 {
		t.Errorf("mcpServers = %v", servers)
	}
}
