package server

// 语音合成的磁盘缓存。
//
// 朗读一条回复会被反复触发：切回会话、再点一次喇叭、自动朗读重播。每次都向厂商
// 重新合成既慢又花钱，所以按"文字 + 音色 + 格式 + 通道偏好"算一个指纹，把合成
// 结果留在 Cache/tts 下。命中时直接读文件，两个请求都走本地磁盘。
//
// 缓存是纯 Cache 区的东西：清掉不影响任何设置，只会在下次朗读时重新合成。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/open-octo/octo-agent/internal/cloudtools"
	"github.com/open-octo/octo-agent/internal/datahome"
)

const (
	ttsCacheMaxBytes = 200 << 20 // 200 MB
	ttsCacheMaxFiles = 800
	// 小于这个长度的音频当失败品，不参与命中（错误页也会被写成 200）。
	ttsCacheMinBytes = 512
)

var (
	ttsCacheOnce sync.Once
	ttsCacheRoot string
)

func ttsCacheDir() string {
	ttsCacheOnce.Do(func() {
		dir, err := datahome.RegionPath(datahome.RegionCache, "tts")
		if err != nil {
			return
		}
		ttsCacheRoot = dir
	})
	return ttsCacheRoot
}

// ttsCacheKey fingerprints everything that changes the audio. Changing any of
// these must miss the old file rather than play yesterday's voice.
func ttsCacheKey(text string, s cloudtools.Settings) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00%s\x00%.2f\x00%s",
		s.Provider, s.EndpointID, s.Model, s.Voice, s.Format, s.Speed, text)
	return hex.EncodeToString(h.Sum(nil))
}

func ttsExtForMIME(mime string) string {
	switch {
	case strings.Contains(mime, "wav"):
		return ".wav"
	case strings.Contains(mime, "mpeg"), strings.Contains(mime, "mp3"):
		return ".mp3"
	case strings.Contains(mime, "pcm"):
		return ".pcm"
	}
	return ".bin"
}

func ttsMIMEForExt(ext string) string {
	switch ext {
	case ".wav":
		return "audio/wav"
	case ".mp3":
		return "audio/mpeg"
	case ".pcm":
		return "audio/L16"
	}
	return "application/octet-stream"
}

// ttsCacheLookup returns the cached clip for this key, if one is still usable.
func ttsCacheLookup(key string) (path, mime string, ok bool) {
	dir := ttsCacheDir()
	if dir == "" {
		return "", "", false
	}
	for _, ext := range []string{".wav", ".mp3", ".pcm", ".bin"} {
		p := filepath.Join(dir, key+ext)
		st, err := os.Stat(p)
		if err != nil || st.Size() < ttsCacheMinBytes {
			continue
		}
		// Touch so the eviction pass treats a frequently played clip as recent.
		now := time.Now()
		_ = os.Chtimes(p, now, now)
		return p, ttsMIMEForExt(ext), true
	}
	return "", "", false
}

// ttsCacheStore writes the clip atomically, then trims the cache.
func ttsCacheStore(key, mime string, audio []byte) {
	dir := ttsCacheDir()
	if dir == "" || len(audio) < ttsCacheMinBytes {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "tts-*.part")
	if err != nil {
		return
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(audio)
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(name)
		return
	}
	if err := os.Rename(name, filepath.Join(dir, key+ttsExtForMIME(mime))); err != nil {
		_ = os.Remove(name)
		return
	}
	ttsCacheEvict(dir)
}

// ttsCacheEvict keeps the folder under both caps, oldest (least recently
// played) first.
func ttsCacheEvict(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		path string
		size int64
		mod  time.Time
	}
	items := make([]item, 0, len(entries))
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		p := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			continue
		}
		if strings.HasSuffix(name, ".part") && time.Since(info.ModTime()) > 10*time.Minute {
			_ = os.Remove(p) // 上一次写坏的临时文件
			continue
		}
		total += info.Size()
		items = append(items, item{path: p, size: info.Size(), mod: info.ModTime()})
	}
	if len(items) <= ttsCacheMaxFiles && total <= ttsCacheMaxBytes {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].mod.Before(items[j].mod) })
	for _, it := range items {
		if len(items) <= ttsCacheMaxFiles && total <= ttsCacheMaxBytes {
			break
		}
		if err := os.Remove(it.path); err == nil {
			total -= it.size
			items = items[1:]
		}
	}
}
