package desktopcfg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadObjectAndWriteObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	for _, content := range []string{"", "[1]", "{", `{} {}`} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadObject(path); err == nil {
			t.Errorf("%q was accepted", content)
		}
	}
	for content, want := range map[string]string{
		"null": "{}\n",
		"\xef\xbb\xbf{\"n\":12345678901234567890,\"u\":\"a&b<c>\"}": "{\n  \"n\": 12345678901234567890,\n  \"u\": \"a&b<c>\"\n}\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		object, err := ReadObject(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteObject(path, object); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != want {
			t.Errorf("wrote %q, %v, want %q", data, err, want)
		}
	}
	left, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(left) != 1 || strings.HasSuffix(left[0].Name(), ".tmp") {
		t.Errorf("files left: %v, %v", left, err)
	}
}

func TestHasOwnSettings(t *testing.T) {
	ours := map[string]any{"inferenceProvider": "gateway", "builtinBrowserEnabled": true}
	if HasOwnSettings(ours) {
		t.Error("what claude2kiro writes counted as the user's")
	}
	for key, value := range map[string]any{"builtinBrowserEnabled": false, "deploymentDisplayName": "x"} {
		if !HasOwnSettings(map[string]any{key: value}) {
			t.Errorf("%s=%v was not counted", key, value)
		}
	}
}
