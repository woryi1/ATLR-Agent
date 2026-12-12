package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/open-octo/octo-agent/internal/agent"
	"github.com/open-octo/octo-agent/internal/cloudtools"
)

// The cloud tool surfaces (DeepSeek Search/Fetch/OCR and cloud TTS) are
// capability-gated: the runtime is installed once per configuration, and the
// per-model resolver decides whether this turn's model may use each one. That
// is the whole switch story — a local model can keep OCR off while the cloud
// model beside it keeps it on, without a second tool list to maintain.

// cloudClient is the process-wide cloud client (nil until the server/app wires
// one). atomic.Pointer so a config reload mid-turn is safe.
var cloudClient atomic.Pointer[cloudtools.Client]

// capabilityResolver answers "may this model use capability X" for the current
// configuration. Nil means "not configured" → cloud tools stay hidden.
var capabilityResolver atomic.Pointer[func(model string) map[string]bool]

// Capability names, matching config.CapabilityNames(). Kept as literals so the
// tools package does not need to import config for four strings.
const (
	capSearch = "search"
	capFetch  = "fetch"
	capParse  = "parse"
	capOCR    = "ocr"
	capTTS    = "tts"
)

// SetCloudRuntime installs the cloud client and the per-model capability
// resolver. Called by the server (and CLI bootstrap) after every config load or
// save; nil clears the surfaces.
func SetCloudRuntime(client *cloudtools.Client, resolver func(model string) map[string]bool) {
	if client == nil {
		cloudClient.Store(nil)
		capabilityResolver.Store(nil)
		return
	}
	cloudClient.Store(client)
	if resolver != nil {
		capabilityResolver.Store(&resolver)
	} else {
		capabilityResolver.Store(nil)
	}
}

// CapabilityManifestFor renders the short system-prompt block describing the
// cloud tools this model may actually use. Injected next to the MCP manifest so
// the model knows when to reach for them instead of rediscovering by trial.
func CapabilityManifestFor(model string) string {
	f := capabilityResolver.Load()
	if f == nil || cloudClient.Load() == nil {
		return ""
	}
	caps := (*f)(model)
	var b strings.Builder
	if caps[capSearch] {
		b.WriteString("- cloud_search: ask the live web a question (DeepSeek Search). Use it for current facts; it is paid per request, so search once per question.\n")
	}
	if caps[capFetch] {
		b.WriteString("- cloud_fetch: read one exact URL as Markdown (DeepSeek Fetch). Prefer it over raw HTTP scraping when you already have the link.\n")
	}
	if caps[capOCR] {
		b.WriteString("- file_ocr: extract text from PDF/Word/PowerPoint/images, page by page. Use it instead of read_file for scanned documents or slides.\n")
	}
	if caps[capParse] {
		b.WriteString("- file_ocr with rich_layout=true keeps layout markers and coordinates when you need to locate text on a page.\n")
	}
	if caps[capTTS] {
		b.WriteString("- tts_speak: turn text into an audio file on disk when the user wants to listen. Keep each call under ~3000 characters.\n")
	}
	if b.Len() == 0 {
		return ""
	}
	return "# Cloud capabilities\n\nThese hosted tools are enabled for this model. Prefer them over ad-hoc scraping or guessing when their job matches:\n\n" + b.String()
}

// cloudCapability reports whether this turn's model may use name. With no
// runtime installed every cloud tool is hidden, which is also what a CLI build
// without cloud config should see.
func cloudCapability(model, name string) bool {
	if cloudClient.Load() == nil {
		return false
	}
	f := capabilityResolver.Load()
	if f == nil {
		return false
	}
	return (*f)(model)[name]
}

// CloudRuntimeAvailable reports whether any cloud surface is wired (used by
// tests and doctor output).
func CloudRuntimeAvailable() bool { return cloudClient.Load() != nil }

// CloudSearchTool calls DeepSeek's Search API. It is the high-quality search
// path; the historical web_search (free scrapers) stays available beside it.
type CloudSearchTool struct{}

func (CloudSearchTool) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{
		Name: "cloud_search",
		Description: "Search the web through the configured cloud search provider (DeepSeek Search). " +
			"Returns title/url/summary for each hit, optionally with the page text. Prefer this over " +
			"web_search when it is available: results are ranked and current. Costs per successful " +
			"request, so search once per question rather than per phrasing.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{
					"type":        "string",
					"description": "The search query.",
				},
				"max_results": map[string]any{
					"type":        "integer",
					"description": "How many results to return (1-50, default 10).",
				},
				"include_content": map[string]any{
					"type":        "boolean",
					"description": "Also return the page body text for each hit. Defaults to false; enable it when you already know you will read the pages.",
				},
			},
			"required": []string{"query"},
		},
	}
}

func (CloudSearchTool) Execute(ctx context.Context, _ string, input map[string]any) (agent.ToolResult, error) {
	if !NetworkAllowed() {
		return agent.ToolResult{}, fmt.Errorf("cloud_search: network access is disabled by sandbox")
	}
	client := cloudClient.Load()
	if client == nil {
		return agent.ToolResult{}, fmt.Errorf("cloud_search: no cloud runtime configured")
	}
	query := strings.TrimSpace(stringArg(input, "query"))
	if query == "" {
		return agent.ToolResult{}, fmt.Errorf("cloud_search: query is required")
	}
	count := intArg(input, "max_results", 10)
	includeContent, _ := input["include_content"].(bool)

	hits, err := client.Search(ctx, query, count, includeContent)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("cloud_search: %w", err)
	}
	if len(hits) == 0 {
		return agent.ToolResult{Text: "No results."}, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d result(s) for %q:\n", len(hits), query)
	for i, h := range hits {
		fmt.Fprintf(&b, "\n%d. %s\n   %s\n", i+1, strings.TrimSpace(h.Title), h.URL)
		if s := strings.TrimSpace(h.Summary); s != "" {
			fmt.Fprintf(&b, "   %s\n", s)
		}
		if c := strings.TrimSpace(h.Content); c != "" {
			fmt.Fprintf(&b, "\n%s\n", truncateRunes(c, 8000))
		}
	}
	return agent.ToolResult{Text: b.String()}, nil
}

// CloudFetchTool reads one page as Markdown through DeepSeek's Fetch API.
type CloudFetchTool struct{}

func (CloudFetchTool) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{
		Name: "cloud_fetch",
		Description: "Fetch one web page as Markdown through the configured cloud fetch provider " +
			"(DeepSeek Fetch). Use it when you have an exact URL and want its readable text; it " +
			"handles pagination-free extraction so you don't need to strip HTML yourself.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "Absolute http(s) URL to fetch.",
				},
			},
			"required": []string{"url"},
		},
	}
}

func (CloudFetchTool) Execute(ctx context.Context, _ string, input map[string]any) (agent.ToolResult, error) {
	if !NetworkAllowed() {
		return agent.ToolResult{}, fmt.Errorf("cloud_fetch: network access is disabled by sandbox")
	}
	client := cloudClient.Load()
	if client == nil {
		return agent.ToolResult{}, fmt.Errorf("cloud_fetch: no cloud runtime configured")
	}
	pageURL := strings.TrimSpace(stringArg(input, "url"))
	if pageURL == "" {
		return agent.ToolResult{}, fmt.Errorf("cloud_fetch: url is required")
	}
	content, err := client.Fetch(ctx, pageURL)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("cloud_fetch: %w", err)
	}
	if strings.TrimSpace(content) == "" {
		return agent.ToolResult{Text: "The page returned no readable content."}, nil
	}
	return agent.ToolResult{Text: truncateRunes(content, 60000)}, nil
}

// FileOCRTTool extracts text from a local document or image. DeepSeek's OCR API
// answers for PDF/Word/PowerPoint/images; when it is unavailable, an image falls
// back to the configured vision helper so a local vision model still works.
type FileOCRTTool struct{}

func (FileOCRTTool) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{
		Name: "file_ocr",
		Description: "Extract text from a local file: PDF, Word (doc/docx), PowerPoint (ppt/pptx) " +
			"and images (png/jpeg/webp/gif/bmp/tiff). Use this instead of read_file for scanned " +
			"documents, slides, or screenshots whose text must be searchable. Returns the text page " +
			"by page. If the file is plain text or code, use read_file instead.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file (absolute, or relative to the session working directory).",
				},
				"rich_layout": map[string]any{
					"type":        "boolean",
					"description": "Keep layout markers and coordinates (richer, larger output). Defaults to false: plain text only.",
				},
			},
			"required": []string{"path"},
		},
	}
}

func (FileOCRTTool) Execute(ctx context.Context, _ string, input map[string]any) (agent.ToolResult, error) {
	client := cloudClient.Load()
	if client == nil {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: no cloud runtime configured")
	}
	if !NetworkAllowed() {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: network access is disabled by sandbox")
	}
	path := strings.TrimSpace(stringArg(input, "path"))
	if path == "" {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: path is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(WorkingDirOrCWD(ctx), path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: %w", err)
	}
	if info.IsDir() {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: %s is a directory", path)
	}
	if info.Size() > 100<<20 {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: file is larger than 100 MiB")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: %w", err)
	}
	mime := sniffMime(path, data)
	rich, _ := input["rich_layout"].(bool)

	if client.HasDeepSeekTools() && !(rich && !strings.Contains(mime, "image/")) {
		res, err := client.OCR(ctx, filepath.Base(path), data, rich)
		if err == nil {
			return agent.ToolResult{Text: formatOCRResult(path, res)}, nil
		}
		if !strings.HasPrefix(mime, "image/") {
			return agent.ToolResult{}, fmt.Errorf("file_ocr: %w", err)
		}
		// Fall through to the vision helper for images.
	}
	text, err := client.OCRText(ctx, filepath.Base(path), data, mime)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("file_ocr: %w", err)
	}
	return agent.ToolResult{Text: fmt.Sprintf("Text extracted from %s:\n\n%s", filepath.Base(path), text)}, nil
}

func formatOCRResult(path string, res *cloudtools.OCRResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Text extracted from %s (%d page(s)):\n", filepath.Base(path), res.PageCount)
	for _, p := range res.Pages {
		fmt.Fprintf(&b, "\n--- page %d ---\n%s\n", p.Index+1, strings.TrimSpace(p.Text))
		if p.FinishReason == "length" {
			b.WriteString("[truncated: page hit the output limit]\n")
		}
	}
	return strings.TrimSpace(b.String())
}

// TTSSpeakTool synthesises speech and saves it as a playable file. Returning a
// file (instead of an opaque blob) is deliberate: the user can replay it, copy
// it, or attach it, and the desktop shell already knows how to open a path.
type TTSSpeakTool struct{}

func (TTSSpeakTool) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{
		Name: "tts_speak",
		Description: "Turn text into speech and save it as an audio file, then return its path. Use " +
			"this when the user asks to hear something read aloud, or when an audio answer is more " +
			"useful than text. Keep the text under ~3000 characters per call; for long documents, " +
			"summarise or split first.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{
					"type":        "string",
					"description": "What to say. Markdown is stripped before synthesis.",
				},
				"voice": map[string]any{
					"type":        "string",
					"description": "Optional voice id for the active provider (DeepSeek: stella/tide; MiniMax: a voice_id). Defaults to the configured voice.",
				},
				"format": map[string]any{
					"type":        "string",
					"description": "Optional container: wav or mp3. Defaults to the configured format.",
				},
			},
			"required": []string{"text"},
		},
	}
}

func (TTSSpeakTool) Execute(ctx context.Context, _ string, input map[string]any) (agent.ToolResult, error) {
	if !NetworkAllowed() {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: network access is disabled by sandbox")
	}
	client := cloudClient.Load()
	if client == nil {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: no cloud runtime configured")
	}
	text := strings.TrimSpace(stringArg(input, "text"))
	if text == "" {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: text is required")
	}
	if n := len([]rune(text)); n > 10000 {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: text is %d characters; split it into shorter calls (max 10000)", n)
	}
	speech, err := client.Speak(ctx, text)
	if err != nil {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: %w", err)
	}
	ext := extensionForMime(speech.MIME)
	dir := filepath.Join(WorkingDirOrCWD(ctx), "tts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: create output dir: %w", err)
	}
	name := fmt.Sprintf("speech-%s.%s", time.Now().Format("20060102-150405"), ext)
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, speech.Audio, 0o644); err != nil {
		return agent.ToolResult{}, fmt.Errorf("tts_speak: write audio: %w", err)
	}
	return agent.ToolResult{
		Text: fmt.Sprintf("Speech saved to %s (%s, %s, %d bytes). Open or attach that file to play it.",
			path, speech.Provider, speech.Voice, len(speech.Audio)),
		UI: map[string]any{
			"kind":     "audio",
			"path":     path,
			"provider": speech.Provider,
			"voice":    speech.Voice,
			"mime":     speech.MIME,
		},
	}, nil
}

// extensionForMime maps the audio MIME to a file extension the desktop shell and
// the IM adapters can recognise.
func extensionForMime(mime string) string {
	switch mime {
	case "audio/mpeg":
		return "mp3"
	case "audio/ogg", "audio/opus":
		return "ogg"
	case "audio/flac":
		return "flac"
	case "audio/L16":
		return "pcm"
	default:
		return "wav"
	}
}

// sniffMime guesses a file's media type from its leading bytes, falling back to
// the extension. Enough for the OCR routing decision (image vs document).
func sniffMime(path string, data []byte) string {
	if len(data) >= 12 {
		switch {
		case data[0] == 0xFF && data[1] == 0xD8:
			return "image/jpeg"
		case string(data[:8]) == "\x89PNG\r\n\x1a\n":
			return "image/png"
		case string(data[:4]) == "GIF8":
			return "image/gif"
		case string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
			return "image/webp"
		case string(data[:2]) == "BM":
			return "image/bmp"
		case string(data[:4]) == "%PDF":
			return "application/pdf"
		}
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".pdf":
		return "application/pdf"
	case ".doc", ".docx":
		return "application/msword"
	case ".ppt", ".pptx":
		return "application/vnd.ms-powerpoint"
	}
	return "application/octet-stream"
}

// truncateRunes cuts s to at most n runes, appending a marker when it did.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…[truncated]"
}
