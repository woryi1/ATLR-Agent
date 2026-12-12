package music

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 上游抢答是这个播放器不再卡在"某个节点先超时"的唯一原因，
// 三种真实形态各钉一条：慢节点、302 中转、全挂。

func newTestService() *Service {
	return &Service{urls: map[string]cachedURL{}, videoURLs: map[string]cachedVideo{}}
}

func partial(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Range", "bytes 0-"+itoa(len(body)-1)+"/4096")
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write([]byte(body))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestOpenStream_PrefersFirstAnswer(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		partial(w, strings.Repeat("s", 1024))
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		partial(w, strings.Repeat("f", 1024))
	}))
	defer fast.Close()

	s := newTestService()
	start := time.Now()
	resp, won, err := s.openStream(context.Background(), []string{slow.URL + "/slow", fast.URL + "/fast"}, "bytes=0-1023")
	if err != nil {
		t.Fatalf("openStream: %v", err)
	}
	defer resp.Body.Close()
	if won != fast.URL+"/fast" {
		t.Fatalf("winner = %s, want the fast candidate", won)
	}
	if elapsed := time.Since(start); elapsed > 350*time.Millisecond {
		t.Fatalf("took %v — it waited for the slow candidate", elapsed)
	}
	if resp.StatusCode != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", resp.StatusCode)
	}
}

func TestOpenStream_FollowsRedirectInSecondRound(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		partial(w, strings.Repeat("t", 2048))
	}))
	defer target.Close()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/real", http.StatusFound)
	}))
	defer relay.Close()

	s := newTestService()
	resp, won, err := s.openStream(context.Background(), []string{relay.URL + "/relay"}, "bytes=0-1023")
	if err != nil {
		t.Fatalf("openStream: %v", err)
	}
	defer resp.Body.Close()
	if won != target.URL+"/real" {
		t.Fatalf("winner = %s, want the redirect target", won)
	}
}

func TestOpenStream_ReportsEveryFailure(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer dead.Close()

	s := newTestService()
	_, _, err := s.openStream(context.Background(), []string{dead.URL + "/gone"}, "bytes=0-1023")
	if err == nil {
		t.Fatal("expected an error when every candidate fails")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("error = %v, want the upstream status in the message", err)
	}
}

func TestOpenStream_RejectsShortBody(t *testing.T) {
	// 206 但只有几十字节，是错误页而不是媒体，不能交给 <audio>。
	tiny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		partial(w, "too small")
	}))
	defer tiny.Close()

	s := newTestService()
	if _, _, err := s.openStream(context.Background(), []string{tiny.URL + "/tiny"}, "bytes=0-1023"); err == nil {
		t.Fatal("expected short 206 bodies to be rejected")
	}
}
