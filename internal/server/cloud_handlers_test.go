package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-octo/octo-agent/internal/config"
)

// The cloud capability block has two writers: PUT /api/capabilities owns the
// global switches, and the existing model upsert route owns the per-model
// override. Both are tri-state, so the tests below pin the three states that
// matter — inherit (absent), explicit on, explicit off — plus the pointer rule
// that an older client cannot wipe a hand-set override.

func capBool(v bool) *bool { return &v }

func getCapabilities(t *testing.T, srv *Server) capabilitiesResponse {
	t.Helper()
	w := doJSON(t, srv, http.MethodGet, "/api/capabilities", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/capabilities = %d: %s", w.Code, w.Body.String())
	}
	var resp capabilitiesResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func getEndpoints(t *testing.T, srv *Server) endpointsResponse {
	t.Helper()
	w := doJSON(t, srv, http.MethodGet, "/api/config/endpoints", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/config/endpoints = %d: %s", w.Code, w.Body.String())
	}
	var resp endpointsResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func modelCaps(t *testing.T, srv *Server, epID, model string) config.CapabilitySettings {
	t.Helper()
	for _, ep := range getEndpoints(t, srv).Endpoints {
		if ep.ID != epID {
			continue
		}
		for _, m := range ep.Models {
			if m.Model == model {
				return m.Capabilities
			}
		}
		t.Fatalf("model %q missing from endpoint %q", model, epID)
	}
	t.Fatalf("endpoint %q missing", epID)
	return config.CapabilitySettings{}
}

func TestCapabilities_GlobalRoundTrip(t *testing.T) {
	setTestHome(t)
	seedModels(t, config.Config{
		Endpoints: []config.Endpoint{
			{ID: "ep-ds", Provider: "deepseek", APIKey: "sk-test", Models: []config.EndpointModel{{Model: "deepseek-v4-flash"}}},
		},
		Default: "ep-ds::deepseek-v4-flash",
	})
	srv := mustServer(t, Config{Addr: "127.0.0.1:0"})

	// Untouched config: every switch inherits the built-in default (on), and the
	// DeepSeek endpoint is detected as both a tool API and a speech channel.
	initial := getCapabilities(t, srv)
	if initial.Capabilities.Search != nil {
		t.Fatalf("initial search = %+v, want nil (inherit)", initial.Capabilities.Search)
	}
	if !initial.DeepSeek {
		t.Fatal("DeepSeek endpoint not detected")
	}
	if len(initial.Channels) == 0 {
		t.Fatal("no speech channel detected for a DeepSeek endpoint")
	}

	// Turning one switch off must persist and leave the rest inheriting.
	w := doJSON(t, srv, http.MethodPut, "/api/capabilities", `{"capabilities":{"ocr":false},"tts":{"voice":"tide","speed":1.2}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/capabilities = %d: %s", w.Code, w.Body.String())
	}
	after := getCapabilities(t, srv)
	if after.Capabilities.OCR == nil || *after.Capabilities.OCR {
		t.Fatalf("ocr = %+v, want false", after.Capabilities.OCR)
	}
	if after.Capabilities.Search != nil {
		t.Fatalf("search = %+v, want nil (untouched)", after.Capabilities.Search)
	}
	if after.TTS.Voice != "tide" || after.TTS.Speed != 1.2 {
		t.Fatalf("tts = %+v, want voice=tide speed=1.2", after.TTS)
	}
	// A model with no override inherits the global block.
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModelCapabilities("deepseek-v4-flash")[config.CapOCR] {
		t.Fatal("model inherited ocr=true, want the global false")
	}
	if !cfg.ModelCapabilities("deepseek-v4-flash")[config.CapSearch] {
		t.Fatal("model lost search=true")
	}

	// The same resolution must reach the chat UI: it switches model locally and
	// has no second round trip to ask "may this model speak / see / search?".
	resolved := after.Resolved["deepseek-v4-flash"]
	if resolved == nil {
		t.Fatalf("resolved is missing deepseek-v4-flash: %+v", after.Resolved)
	}
	if resolved[config.CapOCR] {
		t.Fatal("resolved ocr = true, want false")
	}
	if !resolved[config.CapSearch] || !resolved[config.CapTTS] {
		t.Fatalf("resolved = %+v, want search and tts true", resolved)
	}
}

func TestCapabilities_PerModelOverride(t *testing.T) {
	setTestHome(t)
	seedModels(t, config.Config{
		Endpoints: []config.Endpoint{
			{ID: "ep-ds", Provider: "deepseek", APIKey: "sk-test", Models: []config.EndpointModel{{Model: "deepseek-v4-flash"}}},
		},
		Default: "ep-ds::deepseek-v4-flash",
	})
	srv := mustServer(t, Config{Addr: "127.0.0.1:0"})

	// 1. An explicit override lands on the model row and is echoed by the API.
	w := doJSON(t, srv, http.MethodPost, "/api/config/endpoints/ep-ds/models",
		`{"model":"deepseek-v4-flash","vision":false,"capabilities":{"ocr":false,"tts":true}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST model = %d: %s", w.Code, w.Body.String())
	}
	// The write must reach disk, not just the response: the next turn re-reads
	// config.yml, so a projection that only echoes is a lie.
	if disk, derr := config.Load(); derr != nil {
		t.Fatal(derr)
	} else if c := disk.Endpoints[0].Models[0].Capabilities; c.OCR == nil || *c.OCR {
		t.Fatalf("on-disk ocr = %+v, want false", c.OCR)
	}
	caps := modelCaps(t, srv, "ep-ds", "deepseek-v4-flash")
	if caps.OCR == nil || *caps.OCR {
		t.Fatalf("ocr = %+v, want false", caps.OCR)
	}
	if caps.TTS == nil || !*caps.TTS {
		t.Fatalf("tts = %+v, want true", caps.TTS)
	}
	if caps.Search != nil {
		t.Fatalf("search = %+v, want nil (inherit)", caps.Search)
	}

	// 2. A client that knows nothing about capabilities (the field is omitted)
	// must preserve what the model already declared.
	w = doJSON(t, srv, http.MethodPost, "/api/config/endpoints/ep-ds/models",
		`{"model":"deepseek-v4-flash","vision":false}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST model (no caps) = %d: %s", w.Code, w.Body.String())
	}
	caps = modelCaps(t, srv, "ep-ds", "deepseek-v4-flash")
	if caps.OCR == nil || *caps.OCR {
		t.Fatalf("ocr after preserve = %+v, want false", caps.OCR)
	}

	// 3. An explicit empty object clears the override back to "inherit".
	w = doJSON(t, srv, http.MethodPost, "/api/config/endpoints/ep-ds/models",
		`{"model":"deepseek-v4-flash","vision":false,"capabilities":{}}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST model (clear) = %d: %s", w.Code, w.Body.String())
	}
	caps = modelCaps(t, srv, "ep-ds", "deepseek-v4-flash")
	if caps.OCR != nil || caps.TTS != nil {
		t.Fatalf("caps after clear = %+v, want all nil", caps)
	}

	// 4. The resolve order is model → global → built-in default, so the same
	// model and its neighbour can answer differently.
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Capabilities.OCR = capBool(true)
	cfg.Endpoints[0].Models = append(cfg.Endpoints[0].Models, config.EndpointModel{
		Model: "local-vision", Capabilities: config.CapabilitySettings{OCR: capBool(false)},
	})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.CapabilityFor("deepseek-v4-flash", config.CapOCR) {
		t.Fatal("cloud model should inherit the global ocr=true")
	}
	if loaded.CapabilityFor("local-vision", config.CapOCR) {
		t.Fatal("local model's explicit ocr=false must win over the global true")
	}
}

// TestTTSSpeak_OpenAICompatible drives POST /api/tts/speak end to end against a
// fake speech server: the handler must return the audio bytes and name the
// provider it used.
func TestTTSSpeak_OpenAICompatible(t *testing.T) {
	setTestHome(t)
	var gotPath, gotBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("ID3-fake-audio"))
	}))
	defer upstream.Close()

	seedModels(t, config.Config{
		Endpoints: []config.Endpoint{
			{ID: "ep-oa", Provider: "openai", BaseURL: upstream.URL, APIKey: "sk-test", Models: []config.EndpointModel{{Model: "gpt-4o"}}},
		},
		Default: "ep-oa::gpt-4o",
	})
	srv := mustServer(t, Config{Addr: "127.0.0.1:0"})

	w := doJSON(t, srv, http.MethodPost, "/api/tts/speak", `{"text":"hello there"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/tts/speak = %d: %s", w.Code, w.Body.String())
	}
	if gotPath != "/v1/audio/speech" {
		t.Fatalf("upstream path = %q, want /v1/audio/speech", gotPath)
	}
	if body := w.Body.String(); body != "ID3-fake-audio" {
		t.Fatalf("audio body = %q", body)
	}
	if p := w.Header().Get("X-TTS-Provider"); p != "openai" {
		t.Fatalf("X-TTS-Provider = %q, want openai", p)
	}
	if !strings.Contains(gotBody, "hello there") {
		t.Fatalf("upstream body = %q, want the text", gotBody)
	}

	// Empty text is a client error, not a 502 from the vendor.
	if w := doJSON(t, srv, http.MethodPost, "/api/tts/speak", `{"text":"  "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("empty text = %d, want 400", w.Code)
	}
}
