package server

// Optional display font ("好看的字体").
//
// The font is a user preference, so it lives in the personal-data area
// (Data/User/font-settings.json) while the downloaded TTF lives in the cache
// area (Data/Cache/fonts/) — deleting the cache never loses the choice.
//
// Behaviour:
//   - enabled by default; the page asks for /api/fonts/nice/status on boot,
//     which starts a background download when the font is missing;
//   - a failed download is retried a few seconds apart, then left for the next
//     launch (the requirement);
//   - disabling the preference removes a cache older than a week, so a font
//     the user turned off does not sit in Cache forever.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/open-octo/octo-agent/internal/datahome"
)

const (
	// Percent-encoded on purpose: the upstream file name is 猫啃珠圆体.ttf and
	// a raw non-ASCII URL is an avoidable portability risk.
	niceFontURL       = "https://gitee.com/woryi2/fonts-assets/raw/master/%E7%8C%AB%E5%95%83%E7%8F%A0%E5%9C%86%E4%BD%93.ttf"
	niceFontCacheName = "maoken-zhuyuan.ttf"
	niceFontSettings  = "font-settings.json"
	niceFontMinBytes  = 100 << 10 // anything smaller is an error page, not a font
	niceFontMaxBytes  = 80 << 20
	niceFontCacheTTL  = 7 * 24 * time.Hour
)

type niceFontSettingsData struct {
	Enabled bool `json:"enabled"`
}

type niceFontStatus struct {
	Enabled     bool   `json:"enabled"`
	Ready       bool   `json:"ready"`
	Downloading bool   `json:"downloading"`
	Version     string `json:"version,omitempty"`
	Error       string `json:"error,omitempty"`
}

var (
	niceFontMu          sync.Mutex
	niceFontDownloading bool
	niceFontAttempted   bool
	niceFontLastError   string
)

func defaultNiceFontSettings() niceFontSettingsData {
	return niceFontSettingsData{Enabled: true}
}

func niceFontSettingsPath() (string, error) {
	return datahome.RegionPath(datahome.RegionUser, niceFontSettings)
}

func niceFontCachePath() (string, error) {
	return datahome.RegionPath(datahome.RegionCache, "fonts", niceFontCacheName)
}

func loadNiceFontSettings() niceFontSettingsData {
	path, err := niceFontSettingsPath()
	if err != nil {
		return defaultNiceFontSettings()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("nice font: read settings", "err", err)
		}
		return defaultNiceFontSettings()
	}
	var s niceFontSettingsData
	if err := json.Unmarshal(data, &s); err != nil {
		return defaultNiceFontSettings()
	}
	return s
}

func saveNiceFontSettings(s niceFontSettingsData) error {
	path, err := niceFontSettingsPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// niceFontFileInfo reports a usable cached font: path, size, modtime.
func niceFontFileInfo() (string, int64, time.Time, bool) {
	path, err := niceFontCachePath()
	if err != nil {
		return "", 0, time.Time{}, false
	}
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() < niceFontMinBytes {
		return "", 0, time.Time{}, false
	}
	return path, st.Size(), st.ModTime(), true
}

func niceFontVersion(size int64, mod time.Time) string {
	return fmt.Sprintf("%d-%d", size, mod.Unix())
}

// ensureNiceFont starts one background download at a time. Calls while a
// download is in flight are no-ops, so the page's polling cannot stack them.
func ensureNiceFont() {
	if _, _, _, ok := niceFontFileInfo(); ok {
		return // already cached; toggling must not re-download it
	}
	niceFontMu.Lock()
	// One cycle per process: status is polled every few seconds, and a failed
	// download must wait for the next launch (or an explicit re-enable), not
	// restart forever.
	if niceFontDownloading || niceFontAttempted {
		niceFontMu.Unlock()
		return
	}
	niceFontDownloading = true
	niceFontAttempted = true
	niceFontLastError = ""
	niceFontMu.Unlock()

	go func() {
		defer func() {
			niceFontMu.Lock()
			niceFontDownloading = false
			niceFontMu.Unlock()
		}()
		for attempt := 1; attempt <= 3; attempt++ {
			if err := downloadNiceFont(); err == nil {
				slog.Info("nice font downloaded", "attempt", attempt)
				return
			} else {
				niceFontMu.Lock()
				niceFontLastError = err.Error()
				niceFontMu.Unlock()
				slog.Warn("nice font download failed", "attempt", attempt, "err", err)
			}
			if attempt < 3 {
				time.Sleep(5 * time.Second)
			}
		}
	}()
}

func downloadNiceFont() error {
	path, err := niceFontCachePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, niceFontURL, nil)
	if err != nil {
		return err
	}
	// Gitee's raw endpoint is friendlier with a real UA and a same-site referer.
	req.Header.Set("User-Agent", "ATLR-Agent/1.0 (+https://gitee.com/woryi2/fonts-assets)")
	req.Header.Set("Referer", "https://gitee.com/")

	client := &http.Client{Timeout: 3 * time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}

	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(res.Body, niceFontMaxBytes))
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if n < niceFontMinBytes {
		_ = os.Remove(tmp)
		return fmt.Errorf("file too small (%d bytes) — likely an error page", n)
	}
	if !isFontFile(tmp) {
		_ = os.Remove(tmp)
		return fmt.Errorf("downloaded content is not a TTF/OTF font")
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// isFontFile checks the sfnt magic so an HTML login/error page served with 200
// is never installed as a font.
func isFontFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	switch string(head) {
	case "true", "OTTO", "ttcf":
		return true
	}
	// 0x00010000 (TrueType outlines)
	return head[0] == 0x00 && head[1] == 0x01 && head[2] == 0x00 && head[3] == 0x00
}

// cleanupNiceFontCache removes a stale cache when the preference is off. The
// preference wins: an enabled user keeps the file no matter its age.
func cleanupNiceFontCache(force bool) {
	path, _, mod, ok := niceFontFileInfo()
	if !ok {
		return
	}
	if !force && loadNiceFontSettings().Enabled {
		return
	}
	if force || time.Since(mod) > niceFontCacheTTL {
		if err := os.Remove(path); err == nil {
			slog.Info("nice font cache removed", "age", time.Since(mod).Round(time.Hour))
		}
	}
}

func niceFontStatusNow() niceFontStatus {
	settings := loadNiceFontSettings()
	out := niceFontStatus{Enabled: settings.Enabled}
	if path, size, mod, ok := niceFontFileInfo(); ok {
		out.Ready = true
		out.Version = niceFontVersion(size, mod)
		_ = path
	}
	niceFontMu.Lock()
	out.Downloading = niceFontDownloading
	if !out.Ready {
		out.Error = niceFontLastError
	}
	niceFontMu.Unlock()

	if out.Enabled && !out.Ready && !out.Downloading {
		// The page asks on every boot; this is what turns "enabled" into a
		// background download without blocking startup.
		ensureNiceFont()
		niceFontMu.Lock()
		out.Downloading = niceFontDownloading
		niceFontMu.Unlock()
	}
	if !out.Enabled {
		cleanupNiceFontCache(false)
	}
	return out
}

// GET /api/fonts/nice/status — preference, whether the TTF is cached, and the
// cache-busting version.
func (s *Server) handleNiceFontStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, niceFontStatusNow())
}

// GET /api/fonts/nice/file — the cached TTF. Versioned by the query string, so
// a replaced file is fetched again.
func (s *Server) handleNiceFontFile(w http.ResponseWriter, r *http.Request) {
	path, _, mod, ok := niceFontFileInfo()
	if !ok {
		writeError(w, http.StatusNotFound, "font not downloaded")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "font/ttf")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, niceFontCacheName, mod, f)
}

// PUT /api/fonts/nice/enabled — toggle the preference. Enabling kicks off the
// download at once (the next-boot check is the same path), disabling leaves a
// recent cache alone and removes one older than a week.
func (s *Server) handleNiceFontEnabled(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := readBodyJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := saveNiceFontSettings(niceFontSettingsData{Enabled: req.Enabled}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.Enabled {
		// An explicit re-enable is a fresh cycle, even if this process already
		// tried and failed.
		niceFontMu.Lock()
		niceFontAttempted = false
		niceFontMu.Unlock()
		ensureNiceFont()
	} else {
		cleanupNiceFontCache(false)
	}
	writeJSON(w, http.StatusOK, niceFontStatusNow())
}
