package server

import (
	"bytes"
	"os"
	"testing"

	"github.com/open-octo/octo-agent/internal/cloudtools"
)

// 朗读会被反复触发（切回会话、再点一次喇叭），缓存命中与否直接决定是否重复
// 向厂商付费合成，所以这三点必须钉住：同输入命中、换音色不命中、失败品不落盘。
func TestTTSCache_RoundTrip(t *testing.T) {
	setTestHome(t)
	settings := cloudtools.Settings{Voice: "stella", Format: "wav", Provider: "deepseek"}
	key := ttsCacheKey("你好，世界", settings)

	if _, _, ok := ttsCacheLookup(key); ok {
		t.Fatal("cache hit before anything was stored")
	}

	audio := bytes.Repeat([]byte{7}, 4096)
	ttsCacheStore(key, "audio/wav", audio)

	path, mime, ok := ttsCacheLookup(key)
	if !ok {
		t.Fatal("cache miss right after store")
	}
	defer os.Remove(path)
	if mime != "audio/wav" {
		t.Fatalf("mime = %q, want audio/wav", mime)
	}
	if st, err := os.Stat(path); err != nil || st.Size() != int64(len(audio)) {
		t.Fatalf("cached file = %v/%v, want %d bytes", st, err, len(audio))
	}

	// 换个音色必须另存：不然主人换了声音还在听上一条。
	other := ttsCacheKey("你好，世界", cloudtools.Settings{Voice: "tide", Format: "wav", Provider: "deepseek"})
	if _, _, ok := ttsCacheLookup(other); ok {
		t.Fatal("different voice hit the same cache entry")
	}

	// 几百字节的"206 错误页"式音频不参与缓存。
	tiny := ttsCacheKey("tiny", settings)
	ttsCacheStore(tiny, "audio/wav", []byte("too small"))
	if _, _, ok := ttsCacheLookup(tiny); ok {
		t.Fatal("tiny clip was cached")
	}
}

// 旧版定位只到市（ip-api），带区县后缀的才是新数据；判断错了就会一直显示省会天气。
func TestHasCounty(t *testing.T) {
	cases := map[string]bool{
		"许昌市襄城县": true,
		"郑州市":    false,
		"河南省":    false,
		"魏都区":    true,
		"":       false,
	}
	for city, want := range cases {
		if got := hasCounty(city); got != want {
			t.Fatalf("hasCounty(%q) = %v, want %v", city, got, want)
		}
	}
}

// 区县名带着行政后缀，地理编码只认去掉后缀的那个词。
func TestStripAdminSuffix(t *testing.T) {
	cases := map[string]string{
		"襄城县":   "襄城",
		"许昌市":   "许昌",
		"魏都区":   "魏都",
		"长阳土家族自治县": "长阳土家族",
		"河南":    "",
		"":      "",
	}
	for in, want := range cases {
		if got := stripAdminSuffix(in); got != want {
			t.Fatalf("stripAdminSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}
