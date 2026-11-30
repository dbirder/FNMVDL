package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

func sniffBrowser(ctx context.Context, client *http.Client, executable string, source *url.URL, report func(string, *mediaSource)) ([]mediaSource, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	proxyURL, closeProxy, err := startSourceProxy(ctx, client)
	if err != nil {
		return nil, errors.New("无法启动浏览器的网络代理。")
	}
	defer closeProxy()

	allocator, stopBrowser := chromedp.NewExecAllocator(ctx,
		chromedp.ExecPath(executable), chromedp.Headless,
		chromedp.Flag("no-sandbox", false),
		chromedp.Flag("disable-setuid-sandbox", true),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-quic", true),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		chromedp.Flag("proxy-server", proxyURL),
		chromedp.Flag("proxy-bypass-list", "<-loopback>"),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
		chromedp.Flag("window-size", "1280,800"),
	)
	defer stopBrowser()
	tab, closeTab := chromedp.NewContext(allocator)
	defer closeTab()

	capture := browserCapture{pending: make(map[network.RequestID]http.Header), seen: make(map[string]bool), report: report}
	if err := chromedp.Listen(tab, capture.handle); err != nil {
		if strings.Contains(err.Error(), "sandbox") || strings.Contains(err.Error(), "namespace") {
			return nil, errors.New("此设备无法启用 Chromium 沙箱，浏览器嗅探未启动。")
		}
		if strings.Contains(err.Error(), "shared libraries") {
			return nil, errors.New("Chromium 启动所需的系统库不可用。")
		}
		return nil, errors.New("无法启动 Chromium 浏览器。")
	}
	if _, err := chromedp.Call(tab, network.Enable, network.EnableParams{}); err != nil {
		return nil, errors.New("无法监听浏览器网络请求。")
	}
	_, _ = chromedp.CallBrowser(tab, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{
		Behavior: browser.SetDownloadBehaviorBehaviorDeny,
	})
	navigation, err := chromedp.Call(tab, page.Navigate, page.NavigateParams{URL: source.String()})
	if err != nil || navigation.ErrorText != "" {
		return nil, errors.New("浏览器无法打开网页。请检查页面可访问性和浏览器运行环境。")
	}
	capture.reportStage("playing")

	tick := time.NewTicker(900 * time.Millisecond)
	defer tick.Stop()
	observation := time.NewTimer(13 * time.Second)
	defer observation.Stop()
	clicks := 0
	playing := true
observe:
	for {
		select {
		case <-ctx.Done():
			break observe
		case <-observation.C:
			break observe
		case <-tick.C:
			if clicks >= 3 {
				continue
			}
			step, stop := context.WithTimeout(tab, 2*time.Second)
			control, err := chromedp.Run(step, chromedp.Evaluate[playControl](findPlayControl))
			if err == nil && control.Found {
				clicks++
				_ = chromedp.Do(step, chromedp.MouseClickXY(control.X, control.Y))
			}
			stop()
			if playing {
				playing = false
				capture.reportStage("capturing")
			}
		}
	}

	capture.mu.Lock()
	results := append([]mediaSource(nil), capture.results...)
	capture.report = nil
	capture.mu.Unlock()
	for i := range results {
		if tab.Err() != nil {
			break
		}
		cookieCtx, stop := context.WithTimeout(tab, 600*time.Millisecond)
		response, err := chromedp.Call(cookieCtx, network.GetCookies, network.GetCookiesParams{URLs: []string{results[i].url.String()}})
		stop()
		if err != nil {
			continue
		}
		for _, cookie := range response.Cookies {
			if cookie.PartitionKey != nil {
				continue
			}
			value := &http.Cookie{Name: cookie.Name, Value: cookie.Value, Path: cookie.Path, Secure: cookie.Secure}
			if strings.HasPrefix(cookie.Domain, ".") {
				value.Domain = cookie.Domain
			}
			if cookie.Expires > 0 {
				value.Expires = time.Unix(int64(cookie.Expires), 0)
			}
			results[i].cookies = append(results[i].cookies, value)
		}
	}
	return results, nil
}

type playControl struct {
	Found bool    `json:"found"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

type browserCapture struct {
	mu      sync.Mutex
	pending map[network.RequestID]http.Header
	seen    map[string]bool
	results []mediaSource
	report  func(string, *mediaSource)
}

func (capture *browserCapture) reportStage(stage string) {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.report != nil {
		capture.report(stage, nil)
	}
}

func (capture *browserCapture) handle(event any) {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	switch event := event.(type) {
	case *network.EventRequestWillBeSent:
		delete(capture.pending, event.RequestID)
		if event.Request.Method != http.MethodGet || len(capture.pending) >= 4096 {
			return
		}
		headers := make(http.Header)
		for key, raw := range event.Request.Headers {
			switch http.CanonicalHeaderKey(key) {
			case "Referer", "User-Agent", "Origin", "Accept-Language":
				if value, ok := raw.(string); ok && !strings.ContainsAny(value, "\r\n") {
					headers.Set(key, value)
				}
			}
		}
		capture.pending[event.RequestID] = headers
	case *network.EventResponseReceived:
		headers, wasGet := capture.pending[event.RequestID]
		delete(capture.pending, event.RequestID)
		response := event.Response
		if !wasGet || response.Status < 200 || response.Status >= 300 || len(response.URL) > 12288 || len(capture.results) >= 24 {
			return
		}
		target, err := parseSource(response.URL)
		if err != nil {
			return
		}
		kind := mediaKind(target, response.MimeType)
		if kind != "" && !capture.seen[response.URL] {
			capture.seen[response.URL] = true
			item := mediaSource{url: target, kind: kind, headers: headers}
			capture.results = append(capture.results, item)
			if capture.report != nil {
				capture.report("capturing", &item)
			}
		}
	case *network.EventLoadingFailed:
		delete(capture.pending, event.RequestID)
	}
}

const findPlayControl = `(() => {
  const tried = window[Symbol.for("fnmvdl.playAttempts")] ||= new WeakSet();
  for (const video of document.querySelectorAll("video")) {
    if (tried.has(video)) continue;
    tried.add(video);
    video.muted = true;
    video.play().catch(() => {});
  }
  const controls = document.querySelectorAll(
    "button, [role=button], .vjs-big-play-button, .plyr__control--overlaid, .jw-icon-playback, .ytp-large-play-button"
  );
  for (const control of controls) {
    if (tried.has(control) || control.disabled) continue;
    const label = [control.getAttribute("aria-label"), control.title, control.innerText]
      .filter(Boolean).join(" ").trim();
    const known = control.matches(".vjs-big-play-button, .plyr__control--overlaid, .jw-icon-playback, .ytp-large-play-button");
    if (!known && !/(^|\s)(play( video)?|播放(视频)?|点击播放|开始播放)(\s|$)/i.test(label)) continue;
    const rect = control.getBoundingClientRect();
    if (rect.width < 12 || rect.height < 12) continue;
    const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2;
    if (!control.contains(document.elementFromPoint(x, y))) continue;
    tried.add(control);
    return { found: true, x, y };
  }
  return { found: false };
})()`
