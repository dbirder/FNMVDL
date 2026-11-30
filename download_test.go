package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestSaveMP4(t *testing.T) {
	dir := t.TempDir()
	target, err := parseSource("https://example.org/clip.mp4")
	if err != nil {
		t.Fatal(err)
	}
	mp4 := "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"
	client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode:    http.StatusOK,
			Header:        http.Header{"Content-Disposition": {`attachment; filename="../../clip.mp4"`}},
			Body:          io.NopCloser(strings.NewReader(mp4)),
			ContentLength: int64(len(mp4)),
			Request:       req,
		}, nil
	})}
	fetch := func() (*http.Response, *bufio.Reader) {
		t.Helper()
		response, err := openMedia(context.Background(), client, target, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { response.Body.Close() })
		return response, bufio.NewReader(response.Body)
	}
	for _, expected := range []string{"clip.mp4", "clip (2).mp4"} {
		response, reader := fetch()
		if kind, err := mediaType(reader); err != nil || kind != "mp4" {
			t.Fatalf("mediaType = %q, %v, want mp4", kind, err)
		}
		var progress transferProgress
		name, err := saveMP4(response, reader, dir, func(value transferProgress) { progress = value })
		if err != nil || name != expected {
			t.Fatalf("saveMP4 = %q, %v, want %q", name, err, expected)
		}
		if progress.Bytes != int64(len(mp4)) || progress.TotalBytes != progress.Bytes {
			t.Fatalf("incorrect final transfer progress: %+v", progress)
		}
		result, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(result) != mp4 {
			t.Fatalf("saved bytes differ: %v", err)
		}
	}
	mp4 = "<html><p>Sign in</p></html>"
	_, reader := fetch()
	if kind, err := mediaType(reader); err != nil || kind != "" {
		t.Fatalf("unexpected HTML media type %q: %v", kind, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected files in download directory: %v, %v", entries, err)
	}
}

func TestHLSTransferPlan(t *testing.T) {
	base, _ := url.Parse("https://media.example/hls/master.m3u8")
	leaf := "#EXTM3U\n#EXTINF:5,\na.ts\n#EXTINF:5,\nb.ts\n#EXT-X-ENDLIST\n"
	for _, test := range []struct {
		name, master, leaf string
		total              int
	}{
		{"single", "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nvideo.m3u8\n", leaf, 2},
		{"multiple", "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\na.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=2\nb.m3u8\n", leaf, 0},
		{"byte-range", "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nvideo.m3u8\n", strings.Replace(leaf, "a.ts", "#EXT-X-BYTERANGE:12@0\na.ts", 1), 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			var progress transferProgress
			proxy := &hlsProxy{resources: make(map[string]hlsResource), meter: newTransferMeter(func(value transferProgress) { progress = value })}
			if _, err := proxy.rewrite("/fixture/", base, test.master); err != nil {
				t.Fatal(err)
			}
			if _, err := proxy.rewrite("/fixture/", base.ResolveReference(&url.URL{Path: "video.m3u8"}), test.leaf); err != nil {
				t.Fatal(err)
			}
			if progress.TotalSegments != test.total {
				t.Fatalf("reported total %d, want %d", progress.TotalSegments, test.total)
			}
		})
	}
}

func TestPageMedia(t *testing.T) {
	page, _ := url.Parse("https://video.example/watch/index.html?private=1")
	sources := pageMedia(page, []byte(`
		<video src="media/clip.mp4?x=1&amp;y=2"></video>
		<script>const url = "https:\/\/cdn.example\/hls\/play.m3u8";</script>
		<a href="media/clip.mp4?x=1&amp;y=2">duplicate</a>
		<a href="file:///etc/clip.mp4">invalid scheme</a>
	`))
	if len(sources) != 2 {
		t.Fatalf("found %d sources, want 2", len(sources))
	}
	if sources[0].url.String() != "https://video.example/watch/media/clip.mp4?x=1&y=2" ||
		sources[0].headers.Get("Referer") != "https://video.example/watch/index.html" ||
		sources[1].url.String() != "https://cdn.example/hls/play.m3u8" {
		t.Fatalf("unexpected sources: %+v", sources)
	}
}

func TestGatewayPermissions(t *testing.T) {
	app := &application{csrfToken: "page-session-token"}
	handler := app.routes(true)
	for _, test := range []struct {
		name  string
		admin string
		token string
		want  int
	}{
		{"visitor", "", "", http.StatusForbidden},
		{"missing-token", "true", "", http.StatusForbidden},
		{"incorrect-token", "true", "invalid", http.StatusForbidden},
		{"gateway-with-token", "true", app.csrfToken, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "http://gateway"+appPath+"/api/downloads", strings.NewReader(`{"url":"ftp://example.org/clip.mp4","csrfToken":"`+test.token+`"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Trim-Isadmin", test.admin)
			req.Header.Set("Origin", "https://nas.example")
			out := httptest.NewRecorder()
			handler.ServeHTTP(out, req)
			if out.Code != test.want {
				t.Fatalf("HTTP %d, want %d", out.Code, test.want)
			}
		})
	}
}
