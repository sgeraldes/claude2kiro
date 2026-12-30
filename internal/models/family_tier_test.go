package models

import (
	"encoding/json"
	"testing"
)

// Claude Desktop lists a model that is not Claude only when its row names a
// family. A Claude row must not carry one: Desktop reads it from the id.
func TestRenderModelsAPINamesAFamilyForOtherModels(t *testing.T) {
	var got struct {
		Data []map[string]any `json:"data"`
	}
	out := RenderModelsAPI([]KiroModel{{ModelID: "claude-opus-4.8"}, {ModelID: "gpt-5.6-sol"}, {ModelID: "auto"}})
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	for i, want := range []any{nil, "sonnet", "sonnet"} {
		if tier := got.Data[i]["anthropic_family_tier"]; tier != want {
			t.Errorf("%v: anthropic_family_tier = %v, want %v", got.Data[i]["id"], tier, want)
		}
		if _, set := got.Data[i]["is_family_default"]; set {
			t.Errorf("%v must not be a family default", got.Data[i]["id"])
		}
	}
}
