package main

import (
	"net/http"
	"testing"

	"github.com/chromedp/cdproto/network"
)

func TestBrowserCapture(t *testing.T) {
	capture := browserCapture{pending: make(map[network.RequestID]http.Header), seen: make(map[string]bool)}
	for _, test := range []struct {
		id     network.RequestID
		url    string
		method string
		mime   string
		status int64
	}{
		{"video", "https://media.example/watch?signature=demo", "GET", "video/mp4", 206},
		{"playlist", "https://media.example/index?signature=demo", "GET", "application/vnd.apple.mpegurl", 200},
		{"duplicate", "https://media.example/index?signature=demo", "GET", "application/vnd.apple.mpegurl", 200},
		{"segment", "https://media.example/segment.m4s", "GET", "video/mp4", 200},
		{"invalid", "https://media.example/video.mp4", "GET", "text/html", 200},
		{"post", "https://media.example/video.mp4", "POST", "video/mp4", 200},
		{"forbidden", "https://media.example/video.mp4", "GET", "video/mp4", 403},
	} {
		capture.handle(&network.EventRequestWillBeSent{
			RequestID: test.id,
			Request: &network.Request{
				Method: test.method,
				Headers: network.Headers{
					"Referer": "https://player.example/watch",
					"Cookie":  "session=not-collected-as-a-header",
				},
			},
		})
		capture.handle(&network.EventResponseReceived{
			RequestID: test.id,
			Response:  &network.Response{URL: test.url, MimeType: test.mime, Status: test.status},
		})
	}
	if len(capture.results) != 2 {
		t.Fatalf("captured %d addresses, want 2", len(capture.results))
	}
	mp4, hls := capture.results[0], capture.results[1]
	if mp4.kind != "mp4" || hls.kind != "hls" || mp4.url.RawQuery != "signature=demo" {
		t.Fatalf("unexpected captured media: %+v, %+v", mp4, hls)
	}
	if mp4.headers.Get("Referer") != "https://player.example/watch" || mp4.headers.Get("Cookie") != "" {
		t.Fatalf("unexpected captured headers: %v", mp4.headers)
	}
}
