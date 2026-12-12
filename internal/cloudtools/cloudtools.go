// Package cloudtools talks to the vendor-hosted tool APIs that are not chat
// completions: DeepSeek's Search / Fetch / OCR endpoints and the speech
// synthesis endpoints of DeepSeek, MiniMax and the OpenAI-compatible family.
//
// Everything here is auto-detected from the endpoints the user already
// configured. A capability is a channel that can answer; the service tries the
// preferred channel first and falls back to the next one when a vendor answers
// 404/400/5xx, so a model that merely resembles a speech vendor (a local
// OpenAI-compatible gateway) never has to be ticked on by hand, and a vendor
// that is configured but cannot speak degrades instead of breaking the turn.
package cloudtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Provider ids used by the detectors. They mirror the app registry ids for the
// vendors whose speech/tool APIs we speak directly.
const (
	ProviderDeepSeek = "deepseek"
	ProviderMinimax  = "minimax"
	ProviderOpenAI   = "openai"
)

// Endpoint is one configured channel, already carrying the resolved API key
// (the caller reads the vendor env var with the same precedence the chat
// clients use). Headers are the endpoint's extra headers.
type Endpoint struct {
	ID       string
	Provider string
	BaseURL  string
	APIKey   string
	Headers  map[string]string
}

// Settings are the user's speech preferences. Every field is optional: empty
// means "let the channel decide".
type Settings struct {
	// Provider pins a channel family (deepseek|minimax|openai); empty = auto.
	Provider string
	// EndpointID pins one configured endpoint; empty = any of that family.
	EndpointID string
	// Model overrides the channel's speech model (OpenAI: gpt-4o-mini-tts,
	// MiniMax: speech-2.8-hd). Empty uses the channel default.
	Model string
	// Voice is a channel-specific voice id.
	Voice string
	// Format is "wav" | "mp3" | "pcm"; empty uses the channel default.
	Format string
	// Speed is a playback-rate multiplier (0 = channel default).
	Speed float64
	// Stream writes audio as it arrives instead of buffering the whole clip.
	Stream bool
}

// VisionOCR describes an image when no OCR API is reachable. Wired by the app
// layer (it owns the vision-helper sender); nil disables the fallback.
type VisionOCR func(ctx context.Context, mime string, data []byte) (string, error)

// Client is the per-configuration view of the cloud tool APIs. It is cheap and
// stateless apart from its endpoint list, so a caller may build one per turn
// from the current config without caching anything.
type Client struct {
	endpoints []Endpoint
	settings  Settings
	vision    VisionOCR
	http      *http.Client
}

// New builds a client. Endpoints with no base URL are ignored later by the
// detectors, not here, so callers can pass the raw config list.
func New(endpoints []Endpoint, settings Settings, vision VisionOCR) *Client {
	return &Client{
		endpoints: endpoints,
		settings:  settings,
		vision:    vision,
		http:      &http.Client{Timeout: 180 * time.Second},
	}
}

// ── Endpoint selection ──────────────────────────────────────────────────────

// normalizeBase trims the protocol path some users paste (…/v1, …/anthropic)
// so appending /v1/tools/... or /v1/audio/speech yields the vendor's own route.
func normalizeBase(raw, fallback string) string {
	base := strings.TrimSpace(raw)
	if base == "" {
		base = fallback
	}
	base = strings.TrimRight(base, "/")
	for _, suffix := range []string{"/anthropic", "/v1/chat/completions", "/v1", "/chat/completions"} {
		if strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	return strings.TrimRight(base, "/")
}

// findDeepSeek returns the endpoint to use for DeepSeek's tool APIs. A pinned
// TTS endpoint never influences this: the tool APIs need DeepSeek itself.
func (c *Client) findDeepSeek() (Endpoint, bool) {
	for _, ep := range c.endpoints {
		if ep.Provider == ProviderDeepSeek {
			return ep, true
		}
	}
	for _, ep := range c.endpoints {
		if strings.Contains(strings.ToLower(ep.BaseURL), "api.deepseek.com") {
			return ep, true
		}
	}
	return Endpoint{}, false
}

// HasDeepSeekTools reports whether the DeepSeek tool APIs are reachable.
func (c *Client) HasDeepSeekTools() bool {
	_, ok := c.findDeepSeek()
	return ok
}

// ── DeepSeek Search / Fetch / OCR ───────────────────────────────────────────

// SearchResult is one hit from DeepSeek's Search API.
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Summary string `json:"summary"`
	Content string `json:"content"`
}

// Search runs DeepSeek's web search. count is clamped to the documented 1..50.
func (c *Client) Search(ctx context.Context, query string, count int, needContent bool) ([]SearchResult, error) {
	ep, ok := c.findDeepSeek()
	if !ok {
		return nil, errors.New("no DeepSeek endpoint configured")
	}
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("search: empty query")
	}
	if count <= 0 {
		count = 10
	}
	if count > 50 {
		count = 50
	}
	body := map[string]any{"query": query, "count": count, "need_content": needContent}
	var out struct {
		Results []SearchResult `json:"results"`
	}
	if err := c.postJSON(ctx, ep, baseURLFor(ep)+"/v1/tools/search", body, &out); err != nil {
		return nil, err
	}
	return out.Results, nil
}

// Fetch retrieves one page as Markdown through DeepSeek's Fetch API.
func (c *Client) Fetch(ctx context.Context, pageURL string) (string, error) {
	ep, ok := c.findDeepSeek()
	if !ok {
		return "", errors.New("no DeepSeek endpoint configured")
	}
	u, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("fetch: only http(s) URLs are supported, got %q", pageURL)
	}
	var out struct {
		Content string `json:"content"`
	}
	if err := c.postJSON(ctx, ep, baseURLFor(ep)+"/v1/tools/fetch", map[string]any{"url": u.String()}, &out); err != nil {
		return "", err
	}
	return out.Content, nil
}

// OCRPage is one recognised page.
type OCRPage struct {
	Index        int    `json:"index"`
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason"`
}

// OCRResult is DeepSeek's OCR response.
type OCRResult struct {
	ID        string    `json:"id"`
	Purpose   string    `json:"purpose"`
	PageCount int       `json:"page_count"`
	Pages     []OCRPage `json:"pages"`
}

// OCR sends a document or image to DeepSeek's OCR API. rich selects
// rich_layout_recognition (keeps layout markers/coordinates) instead of plain
// text extraction.
func (c *Client) OCR(ctx context.Context, filename string, data []byte, rich bool) (*OCRResult, error) {
	ep, ok := c.findDeepSeek()
	if !ok {
		return nil, errors.New("no DeepSeek endpoint configured")
	}
	purpose := "text_recognition"
	if rich {
		purpose = "rich_layout_recognition"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	// purpose must precede file: the API documents this ordering.
	if err := mw.WriteField("purpose", purpose); err != nil {
		return nil, err
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(data); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURLFor(ep)+"/v1/tools/ocr", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	applyHeaders(req, ep)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError("ocr", resp.StatusCode, raw)
	}
	// The API keeps the connection alive with newlines before the JSON body;
	// leading whitespace is valid JSON padding.
	var envelope struct {
		OCRResult
		Error *struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), &envelope); err != nil {
		return nil, fmt.Errorf("ocr: decode response: %w", err)
	}
	if envelope.Error != nil {
		return nil, fmt.Errorf("ocr: %s (%s)", envelope.Error.Message, envelope.Error.Code)
	}
	res := envelope.OCRResult
	return &res, nil
}

// OCRText extracts plain text from a file, preferring DeepSeek OCR and falling
// back to the configured vision helper for images when DeepSeek is unreachable
// or the file is an image the helper can describe.
func (c *Client) OCRText(ctx context.Context, filename string, data []byte, mime string) (string, error) {
	if c.HasDeepSeekTools() {
		res, err := c.OCR(ctx, filename, data, false)
		if err == nil {
			return joinOCRPages(res), nil
		}
		if c.vision == nil || !strings.HasPrefix(mime, "image/") {
			return "", err
		}
	}
	if c.vision != nil && strings.HasPrefix(mime, "image/") {
		return c.vision(ctx, mime, data)
	}
	return "", errors.New("OCR unavailable: no DeepSeek endpoint and no vision helper configured")
}

func joinOCRPages(res *OCRResult) string {
	var b strings.Builder
	for i, p := range res.Pages {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "--- page %d ---\n", p.Index+1)
		b.WriteString(strings.TrimSpace(p.Text))
		if p.FinishReason == "length" {
			b.WriteString("\n[truncated: page hit the output limit]")
		}
	}
	return strings.TrimSpace(b.String())
}

// ── TTS ─────────────────────────────────────────────────────────────────────

// Speech is one synthesised clip.
type Speech struct {
	Audio    []byte
	MIME     string
	Provider string
	Voice    string
}

// Channel describes a detected speech channel for settings/status rendering.
type Channel struct {
	Provider   string `json:"provider"`
	EndpointID string `json:"endpoint_id"`
	Label      string `json:"label"`
	Voice      string `json:"voice"`
}

// Channels lists every speech channel the configured endpoints can host, in
// the order the fallback chain tries them. Auto-detection is the whole point:
// the user configures a model endpoint once and speech appears if that vendor
// speaks audio.
func (c *Client) Channels() []Channel {
	out := []Channel{}
	for _, ep := range c.ttsCandidates() {
		out = append(out, Channel{
			Provider:   ep.Provider,
			EndpointID: ep.ID,
			Label:      channelLabel(ep),
			Voice:      defaultVoice(ep.Provider),
		})
	}
	return out
}

// channelLabel names a speech family for the settings panel. An unknown vendor
// only appears when the user pinned it by hand, so the label carries the
// endpoint id instead of a bare provider slug.
func channelLabel(ep Endpoint) string {
	switch ep.Provider {
	case ProviderDeepSeek:
		return "DeepSeek TTS"
	case ProviderMinimax:
		return "MiniMax TTS"
	case ProviderOpenAI:
		return "OpenAI-compatible TTS"
	}
	return ep.ID + " (OpenAI-compatible)"
}

func defaultVoice(provider string) string {
	switch provider {
	case ProviderDeepSeek:
		return "stella"
	case ProviderMinimax:
		return "male-qn-qingse"
	case ProviderOpenAI:
		return "alloy"
	}
	return ""
}

// ttsCandidates resolves the ordered channel list from the pinned preference.
func (c *Client) ttsCandidates() []Endpoint {
	var pinned, auto []Endpoint
	for _, ep := range c.endpoints {
		if c.settings.EndpointID != "" && ep.ID != c.settings.EndpointID {
			continue
		}
		if !speaksAudio(ep) && ep.ID != c.settings.EndpointID {
			// An endpoint nobody flagged as audio-capable is skipped — unless the
			// user pinned it by hand, which is the escape hatch for vendors whose
			// speech API we don't know by heart (they get the OpenAI shape).
			continue
		}
		if c.settings.Provider != "" && ep.Provider != c.settings.Provider {
			// A pinned endpoint is trusted even when its provider id is Custom.
			if ep.ID != c.settings.EndpointID {
				continue
			}
		}
		if ep.ID == c.settings.EndpointID {
			pinned = append(pinned, ep)
			continue
		}
		auto = append(auto, ep)
	}
	// Preferred order: DeepSeek (cheapest Chinese voices), MiniMax, then the
	// OpenAI-compatible family. Pinned endpoint always wins.
	rank := func(p string) int {
		switch p {
		case ProviderDeepSeek:
			return 0
		case ProviderMinimax:
			return 1
		case ProviderOpenAI:
			return 2
		}
		return 3
	}
	ordered := append([]Endpoint{}, auto...)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && rank(ordered[j].Provider) < rank(ordered[j-1].Provider); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	return append(pinned, ordered...)
}

// speaksAudio reports whether a channel family has a known speech API.
func speaksAudio(ep Endpoint) bool {
	switch ep.Provider {
	case ProviderDeepSeek, ProviderMinimax, ProviderOpenAI:
		return true
	}
	return false
}

// Speak synthesises text on the first channel that answers. It buffers the clip
// (callers that want progressive playback use SpeakStream).
func (c *Client) Speak(ctx context.Context, text string) (Speech, error) {
	return c.speak(ctx, text, nil)
}

// SpeakStream synthesises text and writes audio bytes to w as they arrive
// (streaming is the default; pass w=nil to buffer). The returned Speech still
// carries the full audio for callers that save it.
func (c *Client) SpeakStream(ctx context.Context, text string, w io.Writer) (Speech, error) {
	return c.speak(ctx, text, w)
}

func (c *Client) speak(ctx context.Context, text string, w io.Writer) (Speech, error) {
	if strings.TrimSpace(text) == "" {
		return Speech{}, errors.New("tts: empty text")
	}
	candidates := c.ttsCandidates()
	if len(candidates) == 0 {
		return Speech{}, errors.New("tts: no speech channel available — configure a DeepSeek, MiniMax or OpenAI endpoint")
	}
	var errs []string
	for _, ep := range candidates {
		var sp Speech
		var err error
		switch ep.Provider {
		case ProviderDeepSeek:
			sp, err = c.speakDeepSeek(ctx, ep, text, w)
		case ProviderMinimax:
			sp, err = c.speakMinimax(ctx, ep, text, w)
		case ProviderOpenAI:
			sp, err = c.speakOpenAI(ctx, ep, text, w)
		default:
			if ep.ID == c.settings.EndpointID {
				// Hand-pinned endpoint of an unknown vendor: try the OpenAI shape.
				sp, err = c.speakOpenAI(ctx, ep, text, w)
				break
			}
			continue
		}
		if err == nil {
			return sp, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", channelLabel(ep), err))
	}
	return Speech{}, fmt.Errorf("tts: every channel failed (%s)", strings.Join(errs, "; "))
}

// speakDeepSeek calls POST /v1/tools/tts. The response body IS the audio, so
// streaming is a straight copy — no protocol glue needed.
func (c *Client) speakDeepSeek(ctx context.Context, ep Endpoint, text string, w io.Writer) (Speech, error) {
	format := "wav"
	switch strings.ToLower(c.settings.Format) {
	case "pcm":
		format = "pcm"
	case "mp3":
		// DeepSeek exposes only wav|pcm; wav is the playable equivalent.
		format = "wav"
	}
	voice := c.settings.Voice
	if voice == "" {
		voice = defaultVoice(ProviderDeepSeek)
	}
	body := map[string]any{"text": text, "voice_id": voice, "format": format, "filter_markdown": true}
	return c.postAudio(ctx, ep, baseURLFor(ep)+"/v1/tools/tts", body, mimeForFormat(format), ProviderDeepSeek, voice, w)
}

// speakMinimax calls POST /v1/t2a_v2. Non-stream answers with one hex-encoded
// clip; stream=true answers with SSE frames whose data.audio fields are hex
// chunks, which are decoded and forwarded in order.
func (c *Client) speakMinimax(ctx context.Context, ep Endpoint, text string, w io.Writer) (Speech, error) {
	format := strings.ToLower(c.settings.Format)
	if format == "" {
		format = "mp3"
	}
	voice := c.settings.Voice
	if voice == "" {
		voice = defaultVoice(ProviderMinimax)
	}
	model := c.settings.Model
	if model == "" {
		model = "speech-2.8-hd"
	}
	speed := c.settings.Speed
	if speed <= 0 {
		speed = 1
	}
	body := map[string]any{
		"model":         model,
		"text":          text,
		"stream":        c.settings.Stream && w != nil,
		"voice_setting": map[string]any{"voice_id": voice, "speed": speed, "vol": 1, "pitch": 0},
		"audio_setting": map[string]any{"format": format, "sample_rate": 32000, "bitrate": 128000, "channel": 1},
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return Speech{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURLFor(ep)+"/v1/t2a_v2", bytes.NewReader(payload))
	if err != nil {
		return Speech{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	applyHeaders(req, ep)
	resp, err := c.http.Do(req)
	if err != nil {
		return Speech{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Speech{}, statusError("minimax tts", resp.StatusCode, raw)
	}
	mime := mimeForFormat(format)
	if c.settings.Stream && w != nil {
		if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			audio, err := copyMiniMaxSSE(resp.Body, w)
			if err != nil {
				return Speech{}, err
			}
			return Speech{Audio: audio, MIME: mime, Provider: ProviderMinimax, Voice: voice}, nil
		}
	}
	var out struct {
		Data struct {
			Audio string `json:"audio"`
		} `json:"data"`
		BaseResp struct {
			StatusCode int    `json:"status_code"`
			StatusMsg  string `json:"status_msg"`
		} `json:"base_resp"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return Speech{}, fmt.Errorf("minimax tts: decode: %w", err)
	}
	if out.BaseResp.StatusCode != 0 {
		return Speech{}, fmt.Errorf("minimax tts: %d %s", out.BaseResp.StatusCode, out.BaseResp.StatusMsg)
	}
	audio, err := hex.DecodeString(strings.TrimSpace(out.Data.Audio))
	if err != nil {
		return Speech{}, fmt.Errorf("minimax tts: decode audio: %w", err)
	}
	if len(audio) == 0 {
		return Speech{}, errors.New("minimax tts: empty audio")
	}
	if w != nil {
		_, _ = w.Write(audio)
	}
	return Speech{Audio: audio, MIME: mime, Provider: ProviderMinimax, Voice: voice}, nil
}

// copyMiniMaxSSE decodes MiniMax's streaming frames, forwarding audio chunks to
// w and returning the accumulated clip.
func copyMiniMaxSSE(r io.Reader, w io.Writer) ([]byte, error) {
	var all bytes.Buffer
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var frame struct {
			Data struct {
				Audio string `json:"audio"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(payload), &frame); err != nil {
			continue // a non-JSON keepalive frame
		}
		chunk, err := hex.DecodeString(strings.TrimSpace(frame.Data.Audio))
		if err != nil || len(chunk) == 0 {
			continue
		}
		all.Write(chunk)
		if w != nil {
			if _, err := w.Write(chunk); err != nil {
				return all.Bytes(), err
			}
		}
	}
	if err := sc.Err(); err != nil {
		return all.Bytes(), err
	}
	return all.Bytes(), nil
}

// openAITTSModels is tried in order. Older endpoints (and gateways that mirror
// an older catalogue) only know tts-1; newer OpenAI only knows the gpt-4o
// family. Trying both turns "which generation is this relay" into a detail.
var openAITTSModels = []string{"gpt-4o-mini-tts", "tts-1"}

// speakOpenAI calls POST /v1/audio/speech — the de-facto standard also spoken
// by GLM and self-hosted gateways (openedai-speech, gpt-sovits relays).
func (c *Client) speakOpenAI(ctx context.Context, ep Endpoint, text string, w io.Writer) (Speech, error) {
	format := strings.ToLower(c.settings.Format)
	if format == "" {
		format = "mp3"
	}
	voice := c.settings.Voice
	if voice == "" {
		voice = defaultVoice(ProviderOpenAI)
	}
	models := openAITTSModels
	if c.settings.Model != "" {
		models = []string{c.settings.Model}
	}
	base := baseURLFor(ep)
	if base == "" {
		// Only a hand-pinned endpoint can reach this: every spoken family has a
		// default host. Saying so beats a bare "unsupported protocol scheme".
		return Speech{}, fmt.Errorf("endpoint %q has no base_url — cloud TTS needs the vendor's own speech base URL", ep.ID)
	}
	var lastErr error
	for _, model := range models {
		body := map[string]any{"model": model, "input": text, "voice": voice, "response_format": format}
		if c.settings.Speed > 0 {
			body["speed"] = c.settings.Speed
		}
		sp, err := c.postAudio(ctx, ep, base+"/v1/audio/speech", body, mimeForFormat(format), ProviderOpenAI, voice, w)
		if err == nil {
			return sp, nil
		}
		lastErr = err
		// Only a model-not-found style answer is worth retrying with the other
		// generation; auth/quota errors mean the channel itself is unusable.
		if !isUnknownModelErr(err) {
			return Speech{}, err
		}
	}
	return Speech{}, lastErr
}

// isUnknownModelErr reports whether an error looks like "this relay doesn't
// know that model", the one case the second model candidate can fix.
func isUnknownModelErr(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	if se.Code != http.StatusBadRequest && se.Code != http.StatusNotFound {
		return false
	}
	body := strings.ToLower(se.Body)
	return strings.Contains(body, "model") || strings.Contains(body, "not found") || strings.Contains(body, "unsupported")
}

// StatusError carries a non-200 answer, keeping a body snippet for the model's
// benefit (a vendor's message usually says exactly what is wrong).
type StatusError struct {
	Op   string
	Code int
	Body string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s: HTTP %d: %s", e.Op, e.Code, e.Body)
}

func statusError(op string, code int, raw []byte) error {
	return &StatusError{Op: op, Code: code, Body: snippet(raw)}
}

func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}

// ── HTTP plumbing ───────────────────────────────────────────────────────────

func baseURLFor(ep Endpoint) string {
	fallback := ""
	switch ep.Provider {
	case ProviderDeepSeek:
		fallback = "https://api.deepseek.com"
	case ProviderMinimax:
		fallback = "https://api.minimaxi.com"
	case ProviderOpenAI:
		fallback = "https://api.openai.com"
	}
	return normalizeBase(ep.BaseURL, fallback)
}

func applyHeaders(req *http.Request, ep Endpoint) {
	for k, v := range ep.Headers {
		req.Header.Set(k, v)
	}
	if req.Header.Get("Authorization") == "" && ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
}

func (c *Client) postJSON(ctx context.Context, ep Endpoint, endpoint string, in, out any) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	applyHeaders(req, ep)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return statusError("request", resp.StatusCode, raw)
	}
	if err := json.Unmarshal(bytes.TrimSpace(raw), out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// postAudio posts a JSON body and treats the response body as audio bytes,
// forwarding them to w as they arrive when w is non-nil.
func (c *Client) postAudio(ctx context.Context, ep Endpoint, endpoint string, body map[string]any, mime, provider, voice string, w io.Writer) (Speech, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return Speech{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return Speech{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	applyHeaders(req, ep)
	resp, err := c.http.Do(req)
	if err != nil {
		return Speech{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Speech{}, statusError("tts", resp.StatusCode, raw)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" && strings.HasPrefix(ct, "audio/") {
		mime = strings.SplitN(ct, ";", 2)[0]
	}
	var audio []byte
	if w != nil {
		var buf bytes.Buffer
		if _, err = io.Copy(io.MultiWriter(&buf, w), resp.Body); err != nil {
			return Speech{}, err
		}
		audio = buf.Bytes()
	} else {
		audio, err = io.ReadAll(resp.Body)
		if err != nil {
			return Speech{}, err
		}
	}
	if len(audio) == 0 {
		return Speech{}, errors.New("tts: empty audio response")
	}
	return Speech{Audio: audio, MIME: mime, Provider: provider, Voice: voice}, nil
}

func mimeForFormat(format string) string {
	switch strings.ToLower(format) {
	case "mp3":
		return "audio/mpeg"
	case "pcm":
		return "audio/L16"
	case "opus":
		return "audio/opus"
	case "flac":
		return "audio/flac"
	default:
		return "audio/wav"
	}
}
