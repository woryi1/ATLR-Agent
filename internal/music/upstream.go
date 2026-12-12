package music

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// 拉流的上游只有一个硬道理：谁先真正吐字节就用谁。
//
// B 站的 CDN 候选里混着三类节点：正常 upos CDN、会 302 到第三方慢站的中转、
// 以及在部分宽带上反而只有它通得过去的 PCDN 边缘节点。按域名排序猜先后已经
// 证明不可靠（曾经把唯一能出数据的 edge.* 排到最后，首字节等了 24 秒），所以
// 这里改成并发抢答：所有候选同时发请求，第一个返回可播放响应的赢，其余关掉。
//
// 302 单独处理：默认的 http.Client 会自动跟随并一路等下去，这是"加载很久最后
// 才失败"的来源。抢答用的 client 不跟随重定向，把 Location 留给第二轮兜底。

const streamMinBytes = 512

// streamClient answers one CDN request and never follows a redirect.
var streamClient = &http.Client{
	Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// followClient follows redirects, for the second round where a 302 target is the
// only route we were given.
var followClient = &http.Client{Timeout: 10 * time.Second}

type streamAttempt struct {
	resp     *http.Response
	url      string
	location string
	err      error
}

func (s *Service) newStreamRequest(ctx context.Context, rawURL, rangeHeader string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", referer)
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	return req, nil
}

// playable reports whether this response can be handed to <audio>/<video> as-is.
// A Range request must come back 206 — a 200 would reset the element to the
// beginning on every seek. Tiny bodies are treated as error pages even when the
// status says 206.
func playable(resp *http.Response, wantRange bool) bool {
	if wantRange {
		if resp.StatusCode != http.StatusPartialContent {
			return false
		}
	} else if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return false
	}
	return resp.ContentLength < 0 || resp.ContentLength >= streamMinBytes
}

// fetchOne performs one candidate request and reports what happened.
func (s *Service) fetchOne(ctx context.Context, client *http.Client, rawURL, rangeHeader string) streamAttempt {
	req, err := s.newStreamRequest(ctx, rawURL, rangeHeader)
	if err != nil {
		return streamAttempt{url: rawURL, err: err}
	}
	resp, err := client.Do(req)
	if err != nil {
		return streamAttempt{url: rawURL, err: err}
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		resp.Body.Close()
		return streamAttempt{url: rawURL, location: loc}
	}
	return streamAttempt{resp: resp, url: rawURL}
}

// openStream returns the first candidate that actually starts streaming.
// Callers own the returned body and must close it.
func (s *Service) openStream(ctx context.Context, keys []string, rangeHeader string) (*http.Response, string, error) {
	candidates := dedupeURLs(keys)
	if len(candidates) == 0 {
		return nil, "", errors.New("music: no stream candidates")
	}
	wantRange := rangeHeader != ""

	first, winner, locations, err := s.race(ctx, streamClient, candidates, rangeHeader, wantRange)
	if first != nil {
		return first, winner, nil
	}
	if len(locations) == 0 {
		return nil, "", err
	}
	// 第二轮：候选全是 302，跟随它们再抢一次。
	followed, winner2, _, err2 := s.race(ctx, followClient, dedupeURLs(locations), rangeHeader, wantRange)
	if followed != nil {
		return followed, winner2, nil
	}
	if err2 != nil {
		return nil, "", fmt.Errorf("%v; redirect targets also failed: %v", err, err2)
	}
	return nil, "", err
}

// race fires every URL at once and hands back the first playable response.
func (s *Service) race(ctx context.Context, client *http.Client, urls []string, rangeHeader string, wantRange bool) (*http.Response, string, []string, error) {
	ch := make(chan streamAttempt, len(urls))
	for _, u := range urls {
		go func(u string) {
			if ctx.Err() != nil {
				return
			}
			ch <- s.fetchOne(ctx, client, u, rangeHeader)
		}(u)
	}

	var errs []string
	var locations []string
	for i := 0; i < len(urls); i++ {
		a := <-ch
		switch {
		case a.resp != nil:
			if playable(a.resp, wantRange) {
				return a.resp, a.url, locations, nil
			}
			errs = append(errs, fmt.Sprintf("%s: HTTP %d", urlHost(a.url), a.resp.StatusCode))
			a.resp.Body.Close()
		case a.location != "":
			locations = append(locations, a.location)
		default:
			errs = append(errs, fmt.Sprintf("%s: %v", urlHost(a.url), a.err))
		}
	}
	if len(locations) > 0 {
		return nil, "", locations, nil
	}
	return nil, "", nil, fmt.Errorf("music: every stream candidate failed (%s)", strings.Join(errs, "; "))
}

// dedupeURLs keeps order and drops duplicates.
func dedupeURLs(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, u := range in {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}
