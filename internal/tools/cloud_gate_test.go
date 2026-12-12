package tools

import (
	"strings"
	"testing"

	"github.com/open-octo/octo-agent/internal/cloudtools"
)

// TestCloudToolsAreGatedByModel pins the per-model advertisement: the same
// process advertises cloud tools to a model whose capabilities are on and hides
// them from a model whose switches are off, without a restart.
func TestCloudToolsAreGatedByModel(t *testing.T) {
	client := cloudtools.New([]cloudtools.Endpoint{{ID: "ds", Provider: cloudtools.ProviderDeepSeek}}, cloudtools.Settings{}, nil)
	SetCloudRuntime(client, func(model string) map[string]bool {
		if model == "local-model" {
			return map[string]bool{capSearch: false, capFetch: false, capParse: false, capOCR: false, capTTS: false}
		}
		return map[string]bool{capSearch: true, capFetch: true, capParse: true, capOCR: true, capTTS: true}
	})
	t.Cleanup(func() { SetCloudRuntime(nil, nil) })

	names := func(model string) map[string]bool {
		out := map[string]bool{}
		for _, d := range DefaultToolsFor(model, 128_000) {
			out[d.Name] = true
		}
		return out
	}

	on := names("cloud-model")
	for _, want := range []string{"cloud_search", "cloud_fetch", "file_ocr", "tts_speak"} {
		if !on[want] {
			t.Errorf("cloud model is missing %s", want)
		}
	}
	off := names("local-model")
	for _, hidden := range []string{"cloud_search", "cloud_fetch", "file_ocr", "tts_speak"} {
		if off[hidden] {
			t.Errorf("local model must not be advertised %s", hidden)
		}
	}
	// The historical free scrapers stay available either way.
	if !off["web_search"] || !off["web_fetch"] {
		t.Error("web_search/web_fetch must remain advertised regardless of cloud capabilities")
	}
}

// TestCapabilityManifestNamesEnabledTools pins the prompt block: it must list
// exactly the tools this model can call, so the model does not try a tool the
// schema array omitted.
func TestCapabilityManifestNamesEnabledTools(t *testing.T) {
	client := cloudtools.New([]cloudtools.Endpoint{{ID: "ds", Provider: cloudtools.ProviderDeepSeek}}, cloudtools.Settings{}, nil)
	SetCloudRuntime(client, func(string) map[string]bool {
		return map[string]bool{capSearch: true, capTTS: true}
	})
	t.Cleanup(func() { SetCloudRuntime(nil, nil) })

	got := CapabilityManifestFor("m")
	if got == "" {
		t.Fatal("manifest is empty with capabilities enabled")
	}
	for _, want := range []string{"cloud_search", "tts_speak"} {
		if !strings.Contains(got, want) {
			t.Errorf("manifest is missing %s: %s", want, got)
		}
	}
	for _, absent := range []string{"cloud_fetch", "file_ocr"} {
		if strings.Contains(got, absent) {
			t.Errorf("manifest lists %s although it is disabled", absent)
		}
	}
	SetCloudRuntime(nil, nil)
	if CapabilityManifestFor("m") != "" {
		t.Error("manifest must be empty with no runtime installed")
	}
}
