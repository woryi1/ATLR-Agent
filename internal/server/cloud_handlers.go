package server

import (
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/open-octo/octo-agent/internal/app"
	"github.com/open-octo/octo-agent/internal/cloudtools"
	"github.com/open-octo/octo-agent/internal/config"
	"github.com/open-octo/octo-agent/internal/tools"
)

// Cloud capabilities (search/fetch/OCR/TTS) are auto-detected from the model
// endpoints the user already configured: there is no per-vendor checklist to
// fill in. installCloudRuntime refreshes the process-wide tool runtime from the
// current config; every tool turn calls it so an endpoint added a second ago is
// usable on the next message.

// installCloudRuntime rebuilds the tool-side cloud client + capability resolver
// for cfg.
func installCloudRuntime(cfg config.Config) *cloudtools.Client {
	client := cloudtools.New(cloudEndpoints(cfg), cloudToolsSettings(cfg.TTS), app.NewVisionOCR(cfg))
	tools.SetCloudRuntime(client, cfg.ModelCapabilities)
	return client
}

// cloudToolsSettings maps the persisted speech preferences onto the client's
// per-call settings.
func cloudToolsSettings(t config.TTSSettings) cloudtools.Settings {
	return cloudtools.Settings{
		Provider:   strings.ToLower(strings.TrimSpace(t.Provider)),
		EndpointID: strings.TrimSpace(t.EndpointID),
		Model:      strings.TrimSpace(t.Model),
		Voice:      strings.TrimSpace(t.Voice),
		Format:     t.TTSPreferredFormat(),
		Speed:      t.Speed,
		Stream:     t.TTSStreaming(),
	}
}

// capabilitySignature renders one model's resolved capability set as a stable
// string. It joins the system-prompt freeze key: the "Cloud capabilities" block
// is baked into the frozen prompt, so a Settings toggle has to change that key
// or the block would only refresh in a brand-new session.
func capabilitySignature(cfg config.Config, model string) string {
	caps := cfg.ModelCapabilities(model)
	var b strings.Builder
	for _, name := range config.CapabilityNames() {
		b.WriteString(name)
		if caps[name] {
			b.WriteString("=1;")
		} else {
			b.WriteString("=0;")
		}
	}
	return b.String()
}

// turnManifest merges the MCP manifest with the cloud-capability block so both
// reach the system prompt through the existing mcpTools layer.
func turnManifest(mcp, model string) string {
	caps := tools.CapabilityManifestFor(model)
	switch {
	case caps == "":
		return mcp
	case mcp == "":
		return caps
	default:
		return mcp + "\n\n" + caps
	}
}

type capabilitiesResponse struct {
	Capabilities config.CapabilitySettings `json:"capabilities"`
	TTS          config.TTSSettings        `json:"tts"`
	Channels     []cloudtools.Channel      `json:"channels"`
	Models       []string                  `json:"models"`
	DeepSeek     bool                      `json:"deepseek"`
	VisionOCR    bool                      `json:"vision_ocr"`
	// Resolved is every configured model's effective capability set (model
	// override → global switch → "is there anything to run on"). The chat UI
	// reads this to answer "may THIS session's model speak/see/search?" the
	// moment the user switches model, without a second round trip per model.
	Resolved map[string]map[string]bool `json:"resolved"`
}

// resolvedCapabilities flattens every configured model's effective set.
func resolvedCapabilities(cfg config.Config, models []string) map[string]map[string]bool {
	out := make(map[string]map[string]bool, len(models))
	for _, m := range models {
		if m == "" {
			continue
		}
		out[m] = cfg.ModelCapabilities(m)
	}
	return out
}

// configuredModels lists every model id across the endpoints.
func configuredModels(cfg config.Config) []string {
	models := make([]string, 0, len(cfg.Endpoints))
	for _, ep := range cfg.Endpoints {
		for _, m := range ep.Models {
			models = append(models, m.Model)
		}
	}
	return models
}

// GET /api/capabilities — the settings panel reads this to render the global
// switches, the auto-detected speech channels, and whether OCR has a fallback.
func (s *Server) handleGetCapabilities(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadCached()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	client := installCloudRuntime(cfg)
	models := configuredModels(cfg)
	_, visionOCR := cfg.ResolveVisionHelper()
	writeJSON(w, http.StatusOK, capabilitiesResponse{
		Capabilities: cfg.Capabilities,
		TTS:          cfg.TTS,
		Channels:     client.Channels(),
		Models:       models,
		DeepSeek:     cfg.HasDeepSeekEndpoint(),
		VisionOCR:    visionOCR,
		Resolved:     resolvedCapabilities(cfg, models),
	})
}

type capabilitiesUpdate struct {
	Capabilities *config.CapabilitySettings `json:"capabilities"`
	TTS          *config.TTSSettings        `json:"tts"`
}

// PUT /api/capabilities — saves the global capability switches and TTS
// preferences. Per-model overrides ride on the existing endpoint/model PATCH
// route (models[].capabilities), so this handler only owns the global block.
func (s *Server) handlePutCapabilities(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req capabilitiesUpdate
	if err := readBodyJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Capabilities != nil {
		cfg.Capabilities = *req.Capabilities
	}
	if req.TTS != nil {
		cfg.TTS = *req.TTS
	}
	if err := cfg.Save(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	client := installCloudRuntime(cfg)
	models := configuredModels(cfg)
	writeJSON(w, http.StatusOK, capabilitiesResponse{
		Capabilities: cfg.Capabilities,
		TTS:          cfg.TTS,
		Channels:     client.Channels(),
		Models:       models,
		DeepSeek:     cfg.HasDeepSeekEndpoint(),
		Resolved:     resolvedCapabilities(cfg, models),
	})
}

type ttsSpeakRequest struct {
	Text   string `json:"text"`
	Voice  string `json:"voice"`
	Format string `json:"format"`
}

// POST /api/tts/speak — synthesises one clip and returns the audio bytes. The
// web UI plays it directly; the agent's tts_speak tool saves a file instead.
func (s *Server) handleTTSSpeak(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadCached()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req ttsSpeakRequest
	if err := readBodyJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		writeError(w, http.StatusBadRequest, "text is required")
		return
	}
	if n := len([]rune(text)); n > 10000 {
		writeError(w, http.StatusBadRequest, "text is too long (max 10000 characters)")
		return
	}
	settings := cloudToolsSettings(cfg.TTS)
	if v := strings.TrimSpace(req.Voice); v != "" {
		settings.Voice = v
	}
	if f := strings.TrimSpace(req.Format); f != "" {
		settings.Format = strings.ToLower(f)
	}
	// 同一段文字 + 同一音色/格式/通道偏好 → 直接用磁盘上已经合成好的音频。
	// 反复朗读同一条消息（切回会话、重播）不该每次都向厂商付费。
	cacheKey := ttsCacheKey(text, settings)
	if path, mime, ok := ttsCacheLookup(cacheKey); ok {
		if audio, err := os.ReadFile(path); err == nil {
			w.Header().Set("Content-Type", mime)
			w.Header().Set("Content-Length", strconv.Itoa(len(audio)))
			w.Header().Set("X-TTS-Provider", "cache")
			w.Header().Set("X-TTS-Cache", "hit")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(audio)
			return
		}
	}
	client := cloudtools.New(cloudEndpoints(cfg), settings, nil)
	speech, err := client.Speak(r.Context(), text)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	ttsCacheStore(cacheKey, speech.MIME, speech.Audio)
	w.Header().Set("Content-Type", speech.MIME)
	w.Header().Set("Content-Length", strconv.Itoa(len(speech.Audio)))
	w.Header().Set("X-TTS-Provider", speech.Provider)
	w.Header().Set("X-TTS-Voice", speech.Voice)
	w.Header().Set("X-TTS-Cache", "miss")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(speech.Audio)
}

// cloudEndpoints projects config endpoints with resolved API keys (shared with
// installCloudRuntime; split out so the TTS handler can build a throwaway client
// with request-scoped overrides).
func cloudEndpoints(cfg config.Config) []cloudtools.Endpoint {
	endpoints := make([]cloudtools.Endpoint, 0, len(cfg.Endpoints))
	for _, ep := range cfg.Endpoints {
		key := os.Getenv(app.VendorAPIKeyEnvVar(ep.Provider))
		if key == "" {
			key = ep.APIKey
		}
		endpoints = append(endpoints, cloudtools.Endpoint{
			ID:       ep.ID,
			Provider: ep.Provider,
			BaseURL:  ep.BaseURL,
			APIKey:   key,
			Headers:  ep.Headers,
		})
	}
	return endpoints
}
