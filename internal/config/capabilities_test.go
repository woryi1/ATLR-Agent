package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestCapabilitiesYAMLRoundTrip pins that the per-model tri-state survives a
// save/load cycle. The settings panel writes it through the REST API, so a
// field that marshals but does not decode would look saved and silently reset
// to "inherit" on the next turn — the worst kind of capability bug.
func TestCapabilitiesYAMLRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("OCTO_PORTABLE_ROOT", home)

	off, on := false, true
	cfg := Config{
		Endpoints: []Endpoint{{
			ID:       "local",
			Provider: "custom",
			BaseURL:  "http://127.0.0.1:11434",
			Models: []EndpointModel{{
				Model:        "llava",
				Capabilities: CapabilitySettings{OCR: &off, TTS: &on},
			}},
		}},
		Default:      "local::llava",
		Capabilities: CapabilitySettings{Search: &off},
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	path, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("config.yml:\n%s", raw)

	loaded, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	caps := loaded.Endpoints[0].Models[0].Capabilities
	if caps.OCR == nil || *caps.OCR {
		t.Fatalf("model ocr = %+v, want false", caps.OCR)
	}
	if caps.TTS == nil || !*caps.TTS {
		t.Fatalf("model tts = %+v, want true", caps.TTS)
	}
	if loaded.Capabilities.Search == nil || *loaded.Capabilities.Search {
		t.Fatalf("global search = %+v, want false", loaded.Capabilities.Search)
	}
}

// TestCapabilityForPrecedence pins the three-level resolution: model override
// beats global, global beats the built-in default (on). This is what lets a
// local model keep OCR off while the cloud model beside it keeps it on.
func TestCapabilityForPrecedence(t *testing.T) {
	on, off := true, false
	cfg := Config{
		Endpoints: []Endpoint{
			{
				ID:       "local",
				Provider: "custom",
				BaseURL:  "http://127.0.0.1:11434",
				Models: []EndpointModel{
					{Model: "llava", Capabilities: CapabilitySettings{OCR: &off, Search: &on}},
				},
			},
			{
				ID:       "cloud",
				Provider: "deepseek",
				Models:   []EndpointModel{{Model: "deepseek-flash"}},
			},
		},
		Capabilities: CapabilitySettings{TTS: &off},
	}

	if cfg.CapabilityFor("llava", CapOCR) {
		t.Error("llava OCR override is off, got on")
	}
	if !cfg.CapabilityFor("llava", CapSearch) {
		t.Error("llava search override is on, got off")
	}
	// A model with no override inherits the global block.
	if cfg.CapabilityFor("deepseek-flash", CapTTS) {
		t.Error("global TTS is off, model without override must inherit it")
	}
	// A capability the global block leaves unset defaults to on.
	if !cfg.CapabilityFor("deepseek-flash", CapSearch) {
		t.Error("unset capability must default to on")
	}
	// An unknown model reference still sees the global switches.
	if cfg.CapabilityFor("not-a-model", CapTTS) {
		t.Error("unknown model must still honour the global TTS switch")
	}
}

// TestCapabilityAvailability pins the "is there anything to run on" half: no
// DeepSeek endpoint means the search/fetch tools must stay unavailable even
// though the switch defaults to on, and TTS follows the master switch.
func TestCapabilityAvailability(t *testing.T) {
	cfg := Config{
		Endpoints: []Endpoint{{ID: "oa", Provider: "openai", Models: []EndpointModel{{Model: "gpt-5.4"}}}},
	}
	caps := cfg.ModelCapabilities("gpt-5.4")
	if caps[CapSearch] || caps[CapFetch] || caps[CapParse] {
		t.Error("no DeepSeek endpoint: search/fetch/parse must be unavailable")
	}
	if caps[CapOCR] {
		t.Error("no DeepSeek endpoint and no vision helper: OCR must be unavailable")
	}
	if !caps[CapTTS] {
		t.Error("an OpenAI endpoint is a speech channel: TTS must be available")
	}

	// A vision helper makes OCR possible without DeepSeek.
	cfg.VisionHelper = "gpt-5.4"
	cfg.Endpoints[0].Models[0].Vision = true
	if !cfg.ModelCapabilities("gpt-5.4")[CapOCR] {
		t.Error("a vision helper must make OCR available")
	}

	// The master TTS switch turns the channel off.
	off := false
	cfg.TTS = TTSSettings{Enabled: &off}
	if cfg.ModelCapabilities("gpt-5.4")[CapTTS] {
		t.Error("TTS master switch off must hide the capability")
	}
}
