// Package desktopcfg holds what the commands that write and remove the Claude
// Desktop gateway configuration share.
package desktopcfg

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// GatewayID names the entry claude2kiro owns in Desktop's configLibrary.
const GatewayID = "c14211b2-08e2-4c99-9c7b-e3d5e2b442fa"

// FeatureDefaults are the features Claude Desktop ships turned off, or unset, in
// gateway mode.
var FeatureDefaults = map[string]any{
	"builtinBrowserEnabled":         true,
	"isDesktopExtensionEnabled":     true,
	"userPluginMarketplacesEnabled": true,
	"userPluginUploadsEnabled":      true,
}

var gatewayKeys = map[string]bool{
	"inferenceProvider":       true,
	"inferenceGatewayBaseUrl": true,
	"inferenceCredentialKind": true,
	"inferenceGatewayApiKey":  true,
}

// HasOwnSettings reports whether a gateway entry holds anything claude2kiro did
// not write itself.
func HasOwnSettings(entry map[string]any) bool {
	for key, value := range entry {
		if gatewayKeys[key] {
			continue
		}
		if standard, ok := FeatureDefaults[key]; !ok || value != standard {
			return true
		}
	}
	return false
}

// ReadObject reads a JSON object. A missing file and a file holding null are
// empty objects. Numbers keep their digits, so writing it back changes none.
func ReadObject(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Windows editors save JSON with a byte order mark.
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	decoder.UseNumber()
	var object map[string]any
	err = decoder.Decode(&object)
	if err == nil {
		if _, extra := decoder.Token(); extra != io.EOF {
			err = errors.New("content after the JSON object")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("existing %s can't be parsed (%w) — not overwriting", path, err)
	}
	if object == nil {
		object = map[string]any{}
	}
	return object, nil
}

// WriteObject replaces path with object in one step, so an interrupted write
// leaves the previous file.
func WriteObject(path string, object map[string]any) error {
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(object); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = temp.Write(data.Bytes())
	if err == nil {
		err = temp.Sync()
	}
	err = errors.Join(err, temp.Close())
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temp.Name()))
	}
	return nil
}
