package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type hlsProxy struct {
	client  *http.Client
	headers http.Header
	base    string
	root    string
	master  string
	meter   *transferMeter

	mu          sync.Mutex
	resources   map[string]hlsResource
	completed   map[string]bool
	planned     string
	unknownPlan bool
	failure     error
}

type hlsResource struct {
	target  *url.URL
	segment bool
}

func saveHLS(ctx context.Context, client *http.Client, ffmpeg, dir string, source *url.URL, headers http.Header, body []byte, observer downloadObserver) (string, error) {
	if ffmpeg == "" {
		return "", errors.New("下载 HLS 需要 FFmpeg。")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", errors.New("无法启动 HLS 下载。")
	}
	defer listener.Close()

	prefix := "/" + rand.Text() + "/"
	proxy := &hlsProxy{
		client: client, headers: headers, base: "http://" + listener.Addr().String(),
		root: prefix + "index.m3u8", resources: make(map[string]hlsResource),
		completed: make(map[string]bool), meter: newTransferMeter(observer.progress),
	}
	proxy.master, err = proxy.rewrite(prefix, source, string(body))
	if err != nil {
		return "", err
	}
	server := &http.Server{
		Handler:           proxy,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	go server.Serve(listener)
	defer server.Close()

	partial, err := os.CreateTemp(dir, ".fnmvdl-*.part")
	if err != nil {
		return "", errors.New("无法创建下载文件，请检查应用目录权限和空间。")
	}
	defer os.Remove(partial.Name())
	if err := partial.Close(); err != nil {
		return "", errors.New("无法创建 HLS 输出文件。")
	}

	command := exec.CommandContext(ctx, ffmpeg,
		"-hide_banner", "-loglevel", "info", "-nostats", "-nostdin", "-xerror", "-y",
		"-protocol_whitelist", "http,tcp,crypto", "-rw_timeout", "20000000",
		"-allowed_extensions", "ALL", "-extension_picky", "0",
		"-i", proxy.base+proxy.root, "-map", "0:v:0", "-map", "0:a:0?",
		"-c", "copy", "-movflags", "+faststart", "-f", "mp4",
		"-fs", strconv.FormatInt(maxVideoSize, 10), partial.Name())
	command.Env = mediaToolEnv(command.Environ())
	command.Stderr = &muxOutput{finalize: func() {
		proxy.meter.flush()
		observer.phase("merging", "", "")
	}}
	runErr := command.Run()
	proxy.meter.flush()
	proxy.mu.Lock()
	fetchErr := proxy.failure
	proxy.mu.Unlock()
	if fetchErr != nil {
		return "", fetchErr
	}
	if runErr != nil {
		return "", errors.New("FFmpeg 无法将 HLS 视频合成为 MP4。")
	}
	observer.phase("merging", "", "")

	output, err := os.Open(partial.Name())
	if err != nil {
		return "", errors.New("无法读取 HLS 输出文件。")
	}
	size, statErr := output.Stat()
	kind, readErr := mediaType(bufio.NewReader(output))
	output.Close()
	if statErr != nil || readErr != nil || kind != "mp4" {
		return "", errors.New("HLS 下载没有生成有效的 MP4。")
	}
	if size.Size() >= maxVideoSize {
		return "", errors.New("文件超过单次下载上限 10 GiB。")
	}
	if err := os.Chmod(partial.Name(), 0644); err != nil {
		return "", errors.New("无法设置下载文件权限。")
	}
	return publishFile(partial.Name(), dir, filename(source.Path))
}

// FFmpeg downloads and muxes concurrently, then moves the MP4 index in a second pass.
type muxOutput struct {
	finalize func()
	tail     string
}

func (output *muxOutput) Write(data []byte) (int, error) {
	const marker = "Starting second pass: moving the moov atom"
	if output.finalize != nil {
		message := output.tail + string(data)
		if strings.Contains(message, marker) {
			output.finalize()
			output.finalize = nil
			output.tail = ""
		} else {
			output.tail = message[max(0, len(message)-len(marker)):len(message)]
		}
	}
	return len(data), nil
}

var playlistURI = regexp.MustCompile(`URI="([^"]*)"`)

func (proxy *hlsProxy) rewrite(prefix string, base *url.URL, body string) (string, error) {
	body = strings.TrimSpace(strings.TrimPrefix(body, "\uFEFF"))
	if !strings.HasPrefix(body, "#EXTM3U") {
		return "", errors.New("HLS 来源没有返回播放列表。")
	}
	if !strings.Contains(body, "#EXT-X-STREAM-INF:") && !strings.Contains(body, "#EXT-X-ENDLIST") {
		return "", errors.New("只支持下载已结束的 HLS 视频。")
	}
	lines := strings.Split(body, "\n")
	isVariant := false
	isMedia := strings.Contains(body, "#EXTINF:") && !strings.Contains(body, "#EXT-X-STREAM-INF:")
	segments := make(map[string]bool)
	duplicate := false
	for i, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "#"):
			kind := ""
			if strings.HasPrefix(line, "#EXT-X-MEDIA:") || strings.HasPrefix(line, "#EXT-X-I-FRAME-STREAM-INF:") {
				kind = ".m3u8"
			}
			var rewriteErr error
			lines[i] = playlistURI.ReplaceAllStringFunc(line, func(attribute string) string {
				local, err := proxy.register(prefix, base, attribute[5:len(attribute)-1], kind, false)
				if err != nil {
					rewriteErr = err
				}
				return `URI="` + local + `"`
			})
			if rewriteErr != nil {
				return "", rewriteErr
			}
			isVariant = isVariant || strings.HasPrefix(line, "#EXT-X-STREAM-INF:")
		default:
			kind := ""
			if isVariant {
				kind = ".m3u8"
			}
			segment := isMedia && !isVariant
			local, err := proxy.register(prefix, base, line, kind, segment)
			if err != nil {
				return "", err
			}
			lines[i] = local
			if segment {
				duplicate = duplicate || segments[local]
				segments[local] = true
			}
			isVariant = false
		}
	}
	// FFmpeg can probe multiple variants or coalesce byte ranges. In those cases
	// report the amount fetched and leave the total unspecified.
	proxy.mu.Lock()
	if duplicate || strings.Count(body, "#EXT-X-STREAM-INF:") > 1 ||
		strings.Contains(body, "#EXT-X-MEDIA:") || strings.Contains(body, "#EXT-X-BYTERANGE:") ||
		(isMedia && proxy.planned != "" && proxy.planned != base.String()) {
		proxy.unknownPlan = true
		proxy.meter.setCapacity(0, 0)
	}
	if isMedia && !proxy.unknownPlan {
		proxy.planned = base.String()
		proxy.meter.setCapacity(0, len(segments))
	}
	proxy.mu.Unlock()
	return strings.Join(lines, "\n") + "\n", nil
}

func (proxy *hlsProxy) register(prefix string, base *url.URL, raw, extension string, segment bool) (string, error) {
	reference, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("HLS 播放列表包含无效链接。")
	}
	target, err := parseSource(base.ResolveReference(reference).String())
	if err != nil {
		return "", errors.New("HLS 播放列表包含不支持的资源地址。")
	}
	if extension == "" {
		switch ext := strings.ToLower(path.Ext(target.Path)); ext {
		case ".m3u8", ".ts", ".mp4", ".m4s", ".aac", ".mp3", ".vtt", ".webvtt", ".key":
			extension = ext
		default:
			extension = ".ts"
		}
	}
	local := fmt.Sprintf("%s%x%s", prefix, sha256.Sum256([]byte(target.String())), extension)

	proxy.mu.Lock()
	defer proxy.mu.Unlock()
	existing, present := proxy.resources[local]
	if !present && len(proxy.resources) >= 30000 {
		return "", errors.New("HLS 播放列表包含太多资源。")
	}
	proxy.resources[local] = hlsResource{target: target, segment: segment || existing.segment}
	return proxy.base + local, nil
}

func (proxy *hlsProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == proxy.root {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, proxy.master)
		return
	}
	proxy.mu.Lock()
	resource, found := proxy.resources[r.URL.Path]
	proxy.mu.Unlock()
	if !found {
		http.NotFound(w, r)
		return
	}
	headers := make(http.Header)
	for key, values := range proxy.headers {
		headers[key] = values
	}
	if value := r.Header.Get("Range"); value != "" {
		headers.Set("Range", value)
	}
	response, err := openMedia(r.Context(), proxy.client, resource.target, headers)
	if err != nil {
		proxy.fail(w, err)
		return
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	kind, err := mediaType(reader)
	if err != nil {
		proxy.fail(w, err)
		return
	}
	if kind == "hls" {
		body, err := io.ReadAll(io.LimitReader(reader, maxPageSize+1))
		if err != nil || len(body) > maxPageSize {
			proxy.fail(w, errors.New("无法读取 HLS 子播放列表。"))
			return
		}
		playlist, err := proxy.rewrite(path.Dir(proxy.root)+"/", response.Request.URL, string(body))
		if err != nil {
			proxy.fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = io.WriteString(w, playlist)
		return
	}

	for _, header := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if value := response.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	if !resource.segment {
		_, _ = io.Copy(w, reader)
		return
	}
	n, err := io.Copy(io.MultiWriter(w, proxy.meter), reader)
	if err == nil && n > 0 {
		key := r.URL.Path + "|" + r.Header.Get("Range")
		proxy.mu.Lock()
		if !proxy.completed[key] {
			proxy.completed[key] = true
			proxy.meter.finishedSegment()
		}
		proxy.mu.Unlock()
	}
}

func (proxy *hlsProxy) fail(w http.ResponseWriter, err error) {
	proxy.mu.Lock()
	if proxy.failure == nil {
		proxy.failure = err
	}
	proxy.mu.Unlock()
	w.WriteHeader(http.StatusBadGateway)
}
