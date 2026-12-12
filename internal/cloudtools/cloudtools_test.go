package cloudtools

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSearchFetchShapes pins the two DeepSeek tool requests: the query fields
// the API documents (query/count/need_content) and the result fields the tool
// renders.
func TestSearchFetchShapes(t *testing.T) {
	var gotSearch map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("Authorization = %q, want Bearer k", r.Header.Get("Authorization"))
		}
		switch r.URL.Path {
		case "/v1/tools/search":
			_ = json.NewDecoder(r.Body).Decode(&gotSearch)
			_, _ = io.WriteString(w, `{"results":[{"title":"T","url":"https://e.com","summary":"S","content":"C"}]}`)
		case "/v1/tools/fetch":
			_, _ = io.WriteString(w, `{"content":"# Page"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New([]Endpoint{{ID: "ds", Provider: ProviderDeepSeek, BaseURL: srv.URL, APIKey: "k"}}, Settings{}, nil)
	hits, err := c.Search(context.Background(), "q", 5, true)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 || hits[0].URL != "https://e.com" || hits[0].Content != "C" {
		t.Errorf("hits = %+v", hits)
	}
	if gotSearch["query"] != "q" || gotSearch["count"].(float64) != 5 || gotSearch["need_content"] != true {
		t.Errorf("search body = %+v", gotSearch)
	}

	page, err := c.Fetch(context.Background(), "https://e.com/a")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if page != "# Page" {
		t.Errorf("page = %q", page)
	}
	if _, err := c.Fetch(context.Background(), "file:///etc/passwd"); err == nil {
		t.Error("Fetch must refuse non-http(s) URLs")
	}
}

// TestOCRSendsPurposeBeforeFile pins the documented multipart ordering and the
// page rendering.
func TestOCRSendsPurposeBeforeFile(t *testing.T) {
	var purposes []string
	var sawFile bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatalf("ParseMultipartForm: %v", err)
		}
		purposes = append(purposes, strings.Join(r.MultipartForm.Value["purpose"], ","))
		if _, _, err := r.FormFile("file"); err == nil {
			sawFile = true
		}
		_, _ = io.WriteString(w, "\n\n"+`{"id":"o","object":"ocr.result","purpose":"rich_layout_recognition","page_count":1,"pages":[{"index":0,"text":"hello","finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	c := New([]Endpoint{{ID: "ds", Provider: ProviderDeepSeek, BaseURL: srv.URL}}, Settings{}, nil)
	res, err := c.OCR(context.Background(), "a.pdf", []byte("%PDF-1.4"), true)
	if err != nil {
		t.Fatalf("OCR: %v", err)
	}
	if res.PageCount != 1 || res.Pages[0].Text != "hello" {
		t.Errorf("res = %+v", res)
	}
	if text, _ := c.OCRText(context.Background(), "a.pdf", []byte("%PDF-1.4"), "application/pdf"); !strings.Contains(text, "hello") {
		t.Errorf("OCRText = %q", text)
	}
	if !sawFile {
		t.Error("the file field never arrived")
	}
	if len(purposes) != 2 || purposes[0] != "rich_layout_recognition" || purposes[1] != "text_recognition" {
		t.Errorf("purposes = %v, want rich then plain", purposes)
	}
}

// TestTTSChannelFallback pins the auto-detection contract: a DeepSeek channel
// that fails falls through to the next detected channel instead of failing the
// turn.
func TestTTSChannelFallback(t *testing.T) {
	var deepSeekCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ds/v1/tools/tts":
			deepSeekCalls++
			http.Error(w, `{"error":"down"}`, http.StatusServiceUnavailable)
		case "/oa/v1/audio/speech":
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3DATA"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New([]Endpoint{
		{ID: "ds", Provider: ProviderDeepSeek, BaseURL: srv.URL + "/ds"},
		{ID: "oa", Provider: ProviderOpenAI, BaseURL: srv.URL + "/oa"},
	}, Settings{Stream: true}, nil)

	speech, err := c.Speak(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if speech.Provider != ProviderOpenAI || string(speech.Audio) != "MP3DATA" {
		t.Errorf("speech = %+v", speech)
	}
	if deepSeekCalls != 1 {
		t.Errorf("deepseek calls = %d, want the failed channel tried once", deepSeekCalls)
	}
}

// TestTTSDeepSeekStreamsAudio pins the DeepSeek stream contract: the response
// body is the audio, and a writer receives it as it arrives.
func TestTTSDeepSeekStreamsAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["format"] != "wav" || body["voice_id"] != "tide" {
			t.Errorf("body = %+v", body)
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write([]byte("RIFFxxxxWAVE"))
	}))
	defer srv.Close()

	c := New([]Endpoint{{ID: "ds", Provider: ProviderDeepSeek, BaseURL: srv.URL}}, Settings{Voice: "tide", Format: "mp3", Stream: true}, nil)
	var streamed strings.Builder
	speech, err := c.SpeakStream(context.Background(), "hi", &streamed)
	if err != nil {
		t.Fatalf("SpeakStream: %v", err)
	}
	if string(speech.Audio) != "RIFFxxxxWAVE" || streamed.String() != "RIFFxxxxWAVE" {
		t.Errorf("audio = %q streamed = %q", speech.Audio, streamed.String())
	}
	if speech.MIME != "audio/wav" {
		t.Errorf("MIME = %q, want the vendor's audio/wav", speech.MIME)
	}
}

// TestTTSMiniMaxHex pins MiniMax's private response shape (hex audio) and its
// voice/model defaults.
func TestTTSMiniMaxHex(t *testing.T) {
	audio := []byte("MP3DATA")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["model"] != "speech-2.8-hd" {
			t.Errorf("model = %v", body["model"])
		}
		_, _ = io.WriteString(w, `{"data":{"audio":"`+hex.EncodeToString(audio)+`"},"base_resp":{"status_code":0,"status_msg":"success"}}`)
	}))
	defer srv.Close()

	c := New([]Endpoint{{ID: "mm", Provider: ProviderMinimax, BaseURL: srv.URL}}, Settings{}, nil)
	speech, err := c.Speak(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if string(speech.Audio) != string(audio) || speech.Provider != ProviderMinimax {
		t.Errorf("speech = %+v", speech)
	}
}

// TestTTSOpenAIRetriesOlderModel pins the one compatibility retry: a relay that
// only knows tts-1 must still work when the first candidate is unknown.
func TestTTSOpenAIRetriesOlderModel(t *testing.T) {
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		model, _ := body["model"].(string)
		models = append(models, model)
		if model != "tts-1" {
			http.Error(w, `{"error":{"message":"The model does not exist"}}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write([]byte("OK"))
	}))
	defer srv.Close()

	c := New([]Endpoint{{ID: "oa", Provider: ProviderOpenAI, BaseURL: srv.URL}}, Settings{}, nil)
	speech, err := c.Speak(context.Background(), "hi")
	if err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if string(speech.Audio) != "OK" {
		t.Errorf("audio = %q", speech.Audio)
	}
	if len(models) != 2 || models[1] != "tts-1" {
		t.Errorf("tried models = %v, want the older one after the unknown-model error", models)
	}
}

// TestChannelsAutoDetect pins the ordering users see in settings: DeepSeek,
// MiniMax, then OpenAI-compatible, with a pinned endpoint first.
func TestChannelsAutoDetect(t *testing.T) {
	c := New([]Endpoint{
		{ID: "oa", Provider: ProviderOpenAI},
		{ID: "mm", Provider: ProviderMinimax},
		{ID: "ds", Provider: ProviderDeepSeek},
	}, Settings{}, nil)
	got := c.Channels()
	if len(got) != 3 || got[0].Provider != ProviderDeepSeek || got[1].Provider != ProviderMinimax || got[2].Provider != ProviderOpenAI {
		t.Fatalf("channels = %+v, want deepseek/minimax/openai order", got)
	}

	pinned := New([]Endpoint{
		{ID: "oa", Provider: ProviderOpenAI},
		{ID: "ds", Provider: ProviderDeepSeek},
	}, Settings{EndpointID: "oa"}, nil)
	got = pinned.Channels()
	if len(got) != 1 || got[0].Provider != ProviderOpenAI {
		t.Errorf("pinned channels = %+v, want only the pinned endpoint", got)
	}
}

// TestSpeakNoChannel pins the actionable error a user gets with no speech
// vendor configured.
func TestSpeakNoChannel(t *testing.T) {
	c := New([]Endpoint{{ID: "x", Provider: "custom"}}, Settings{}, nil)
	if _, err := c.Speak(context.Background(), "hi"); err == nil || !strings.Contains(err.Error(), "no speech channel") {
		t.Errorf("err = %v", err)
	}
}
