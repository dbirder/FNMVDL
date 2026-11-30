package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type extractedMedia struct {
	URL      string            `json:"url"`
	Protocol string            `json:"protocol"`
	Ext      string            `json:"ext"`
	Headers  map[string]string `json:"http_headers"`
	Entries  []*extractedMedia `json:"entries"`
}

func extractMedia(ctx context.Context, client *http.Client, ytdlp string, source *url.URL) []mediaSource {
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	proxyURL, closeProxy, err := startSourceProxy(ctx, client)
	if err != nil {
		return nil
	}
	defer closeProxy()

	command := exec.CommandContext(ctx, ytdlp,
		"--ignore-config", "--no-plugin-dirs", "--no-js-runtimes", "--no-remote-components",
		"--no-cache-dir", "--no-playlist", "--playlist-items", "1", "--skip-download",
		"--dump-single-json", "--no-check-formats", "--socket-timeout", "12",
		"--retries", "0", "--extractor-retries", "0", "--proxy", proxyURL,
		"--format", "best[ext=mp4][protocol^=http]/best[protocol^=m3u8]/bestvideo[ext=mp4][protocol^=http]/bestvideo[protocol^=m3u8]",
		"--", source.String())
	command.Env = mediaToolEnv(command.Environ())
	stdout, err := command.StdoutPipe()
	if err != nil || command.Start() != nil {
		return nil
	}
	output, err := io.ReadAll(io.LimitReader(stdout, 8<<20))
	stdout.Close()
	if waitErr := command.Wait(); err != nil || waitErr != nil {
		return nil
	}
	var result extractedMedia
	if json.Unmarshal(output, &result) != nil {
		return nil
	}

	var candidates []mediaSource
	for _, item := range append([]*extractedMedia{&result}, result.Entries...) {
		if item == nil || !item.isVideo() {
			continue
		}
		target, err := parseSource(item.URL)
		if err != nil {
			continue
		}
		kind := "mp4"
		if strings.HasPrefix(item.Protocol, "m3u8") {
			kind = "hls"
		}
		headers := make(http.Header)
		for key, value := range item.Headers {
			if (strings.EqualFold(key, "Referer") || strings.EqualFold(key, "User-Agent")) && !strings.ContainsAny(value, "\r\n") {
				headers.Set(key, value)
			}
		}
		candidates = append(candidates, mediaSource{url: target, kind: kind, headers: headers})
	}
	return candidates
}

func startSourceProxy(ctx context.Context, client *http.Client) (string, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	server := &http.Server{
		Handler:           extractorProxy{transport: client.Transport},
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	go server.Serve(listener)
	return "http://" + listener.Addr().String(), func() { _ = server.Close() }, nil
}

func (item *extractedMedia) isVideo() bool {
	return strings.HasPrefix(item.Protocol, "m3u8") ||
		(item.Ext == "mp4" && (item.Protocol == "https" || item.Protocol == "http"))
}

func mediaToolEnv(environment []string) []string {
	return slices.DeleteFunc(environment, func(setting string) bool {
		key, _, _ := strings.Cut(setting, "=")
		switch strings.ToUpper(key) {
		case "ALL_PROXY", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "PYTHONPATH", "PYTHONHOME":
			return true
		}
		return false
	})
}

// Run extractor traffic through the same address policy used for native downloads.
type extractorProxy struct{ transport http.RoundTripper }

func (proxy extractorProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		connectExtractor(w, r)
		return
	}
	if !r.URL.IsAbs() || r.URL.Scheme != "http" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if _, err := parseSource(r.URL.String()); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	request := r.Clone(r.Context())
	request.RequestURI = ""
	request.Host = r.URL.Host
	dropProxyHeaders(request.Header)
	response, err := proxy.transport.RoundTrip(request)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	dropProxyHeaders(response.Header)
	for key, values := range response.Header {
		w.Header()[key] = values
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func connectExtractor(w http.ResponseWriter, r *http.Request) {
	destination, err := dialVideoSource(r.Context(), "tcp", r.Host)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer destination.Close()
	client, stream, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	stop := context.AfterFunc(r.Context(), func() {
		client.Close()
		destination.Close()
	})
	defer stop()
	if _, err := stream.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || stream.Flush() != nil {
		return
	}
	go func() {
		_, _ = io.Copy(destination, stream)
		if tcp, ok := destination.(*net.TCPConn); ok {
			tcp.CloseWrite()
		}
	}()
	_, _ = io.Copy(client, destination)
}

func dropProxyHeaders(headers http.Header) {
	for _, name := range strings.Split(headers.Get("Connection"), ",") {
		headers.Del(strings.TrimSpace(name))
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		headers.Del(name)
	}
}
