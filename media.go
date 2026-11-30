package main

import (
	"bufio"
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
)

const maxPageSize = 4 << 20

type mediaSource struct {
	url     *url.URL
	kind    string
	headers http.Header
	cookies []*http.Cookie
}

func (app *application) download(ctx context.Context, source *url.URL, observer downloadObserver) (string, error) {
	ctx, cancel := context.WithTimeout(sourceContext(ctx, source), 2*time.Hour)
	defer cancel()
	client := newDownloadClient()
	defer client.CloseIdleConnections()

	origin := mediaSource{url: source, headers: http.Header{}}
	response, openErr := openMedia(ctx, client, source, origin.headers)
	var candidates []mediaSource
	if openErr == nil {
		reader := bufio.NewReader(response.Body)
		kind, err := mediaType(reader)
		if err == nil && kind != "" {
			defer response.Body.Close()
			return app.saveMedia(ctx, client, origin, response, reader, kind, observer)
		}
		if err == nil {
			page, _ := io.ReadAll(io.LimitReader(reader, maxPageSize))
			candidates = pageMedia(response.Request.URL, page)
		}
		response.Body.Close()
	}

	var mediaErr error
	try := func(candidate mediaSource) (string, error) {
		return app.saveDiscovered(ctx, client, candidate, observer)
	}

	seen := make(map[string]bool)
	for _, candidate := range candidates {
		seen[candidate.url.String()] = true
		name, err := try(candidate)
		if err == nil {
			return name, nil
		}
		mediaErr = err
	}

	if app.ytdlp != "" && ctx.Err() == nil {
		observer.phase("detecting", "", "")
		for _, candidate := range extractMedia(ctx, client, app.ytdlp, source) {
			if seen[candidate.url.String()] {
				// A site extractor may supply the Referer or User-Agent required by its CDN.
				if len(candidate.headers) == 0 {
					continue
				}
			}
			name, err := try(candidate)
			if err == nil {
				return name, nil
			}
			mediaErr = err
		}
	}

	if app.browser != "" && ctx.Err() == nil {
		observer.phase("browsing", "", "")
		found, err := sniffBrowser(ctx, client, app.browser, source, nil)
		if err != nil && mediaErr == nil {
			mediaErr = err
		}
		for _, candidate := range found {
			name, err := try(candidate)
			if err == nil {
				return name, nil
			}
			mediaErr = err
		}
	}

	if mediaErr != nil {
		return "", mediaErr
	}
	if openErr != nil {
		return "", openErr
	}
	return "", errors.New("没有发现可下载的 MP4 或 HLS 视频。请检查页面，或输入媒体直链。")
}

func (app *application) saveDiscovered(ctx context.Context, client *http.Client, candidate mediaSource, observer downloadObserver) (string, error) {
	if len(candidate.cookies) != 0 {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return "", err
		}
		jar.SetCookies(candidate.url, candidate.cookies)
		withCookies := *client
		withCookies.Jar = jar
		client = &withCookies
	}
	response, err := openMedia(ctx, client, candidate.url, candidate.headers)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	kind, err := mediaType(reader)
	if err != nil {
		return "", err
	}
	if kind == "" {
		return "", errors.New("发现的链接未返回可识别的 MP4 或 HLS 播放列表。")
	}
	return app.saveMedia(ctx, client, candidate, response, reader, kind, observer)
}

func (app *application) saveMedia(ctx context.Context, client *http.Client, source mediaSource, response *http.Response, reader *bufio.Reader, kind string, observer downloadObserver) (string, error) {
	observer.phase("downloading", filename(response.Request.URL.Path), kind)
	if kind == "mp4" {
		return saveMP4(response, reader, app.dir, observer.progress)
	}
	playlist, err := io.ReadAll(io.LimitReader(reader, maxPageSize+1))
	if err != nil || len(playlist) > maxPageSize {
		return "", errors.New("无法读取 HLS 播放列表。")
	}
	return saveHLS(ctx, client, app.ffmpeg, app.dir, response.Request.URL, source.headers, playlist, observer)
}

var (
	mediaAttribute = regexp.MustCompile(`(?i)\b(?:src|href|content|data-src|data-url|file)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	mediaString    = regexp.MustCompile(`(?i)["']([^"'<>\s]+\.(?:m3u8|mp4)(?:\?[^"'<>\s]*)?)["']`)
)

func pageMedia(base *url.URL, page []byte) []mediaSource {
	text := strings.NewReplacer(`\/`, "/", `\u002F`, "/", `\u002f`, "/", `\u0026`, "&", `\u003d`, "=").Replace(string(page))
	seen := make(map[string]bool)
	candidates := make([]mediaSource, 0)
	referer := *base
	referer.RawQuery, referer.Fragment = "", ""
	add := func(raw string) {
		reference, err := url.Parse(strings.TrimSpace(html.UnescapeString(raw)))
		if err != nil {
			return
		}
		target := base.ResolveReference(reference)
		kind := mediaKind(target, "")
		if kind == "" {
			return
		}
		target.Fragment = ""
		if !seen[target.String()] && len(candidates) < 12 {
			if _, err := parseSource(target.String()); err == nil {
				seen[target.String()] = true
				candidates = append(candidates, mediaSource{url: target, kind: kind, headers: http.Header{"Referer": {referer.String()}}})
			}
		}
	}

	for _, match := range mediaAttribute.FindAllStringSubmatch(text, -1) {
		for _, value := range match[1:] {
			if value != "" {
				add(value)
				break
			}
		}
	}
	for _, match := range mediaString.FindAllStringSubmatch(text, -1) {
		add(match[1])
	}
	return candidates
}

func mediaKind(target *url.URL, contentType string) string {
	contentType = strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	if strings.HasPrefix(contentType, "text/") && contentType != "text/mpegurl" {
		return ""
	}
	switch strings.ToLower(path.Ext(target.Path)) {
	case ".m4s", ".ts", ".aac":
		return ""
	case ".mp4":
		return "mp4"
	case ".m3u8":
		return "hls"
	}
	switch contentType {
	case "application/vnd.apple.mpegurl", "application/x-mpegurl", "application/mpegurl", "audio/mpegurl", "audio/x-mpegurl", "text/mpegurl":
		return "hls"
	case "video/mp4":
		return "mp4"
	}
	return ""
}
