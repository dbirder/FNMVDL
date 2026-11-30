package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type videoCandidate struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Kind   string `json:"kind"`
	Method string `json:"method"`

	source mediaSource
	page   *url.URL
}

type scanStatus struct {
	downloadStatus
	URL   string `json:"url,omitempty"`
	Stage string `json:"stage,omitempty"`
}

func (app *application) submitScan(w http.ResponseWriter, r *http.Request) {
	input, ok := app.readSourceInput(w, r)
	if !ok {
		return
	}
	source, err := parseSource(strings.TrimSpace(input.URL))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, downloadStatus{Error: err.Error()})
		return
	}

	app.mu.Lock()
	if app.scanCancel != nil {
		app.mu.Unlock()
		writeJSON(w, http.StatusConflict, downloadStatus{Error: "已有任务正在进行，请等待完成。"})
		return
	}
	status := scanStatus{downloadStatus: downloadStatus{State: "detecting"}, URL: source.String(), Stage: "opening"}
	ctx, cancel := context.WithCancel(app.ctx)
	app.scanState, app.candidates, app.lastJob, app.scanCancel = status, nil, nil, cancel
	app.worker.Add(1)
	app.mu.Unlock()

	go func() {
		defer app.worker.Done()
		found, err := app.scan(ctx, source, func(stage string, preview []videoCandidate) {
			app.mu.Lock()
			defer app.mu.Unlock()
			if app.scanState.State == "stopping" {
				return
			}
			app.scanState.State, app.scanState.Stage = "browsing", stage
			app.candidates = preview
		})
		result := downloadStatus{State: "ready"}
		if ctx.Err() != nil {
			result, found = downloadStatus{State: "stopped"}, nil
		} else if err != nil {
			result = downloadStatus{State: "failed", Error: err.Error()}
		}
		cancel()
		app.mu.Lock()
		// A stop may arrive between the scan returning and acquiring the lock.
		if app.scanState.State == "stopping" {
			result, found = downloadStatus{State: "stopped"}, nil
		}
		app.scanState.downloadStatus, app.candidates, app.scanCancel = result, found, nil
		app.mu.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, status)
}

func (app *application) stopScan(w http.ResponseWriter, r *http.Request) {
	if _, ok := app.readSourceInput(w, r); !ok {
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.scanCancel == nil {
		writeJSON(w, http.StatusConflict, downloadStatus{Error: "这次嗅探已经结束。"})
		return
	}
	app.scanState.State = "stopping"
	app.scanCancel()
	writeJSON(w, http.StatusAccepted, app.scanState)
}

func (app *application) scan(ctx context.Context, pageURL *url.URL, report func(string, []videoCandidate)) ([]videoCandidate, error) {
	ctx, cancel := context.WithTimeout(sourceContext(ctx, pageURL), 55*time.Second)
	defer cancel()
	client := newDownloadClient()
	defer client.CloseIdleConnections()

	var declared []mediaSource
	probe, stopProbe := context.WithTimeout(ctx, 7*time.Second)
	response, openErr := openMedia(probe, client, pageURL, nil)
	if openErr == nil {
		reader := bufio.NewReader(response.Body)
		kind, err := mediaType(reader)
		if kind != "" {
			response.Body.Close()
			stopProbe()
			return []videoCandidate{newCandidate(pageURL, mediaSource{url: response.Request.URL, kind: kind}, "direct")}, nil
		}
		if err == nil {
			data, _ := io.ReadAll(io.LimitReader(reader, maxPageSize))
			declared = pageMedia(response.Request.URL, data)
		}
		response.Body.Close()
	}
	stopProbe()

	var browserErr error
	var candidates []videoCandidate
	seen := make(map[string]int)
	add := func(sources []mediaSource, method string) {
		for _, source := range sources {
			raw := source.url.String()
			if index, exists := seen[raw]; exists {
				if candidates[index].Method == method {
					candidates[index].source = source
				}
			} else if len(candidates) < 30 {
				seen[raw] = len(candidates)
				candidates = append(candidates, newCandidate(pageURL, source, method))
			}
		}
	}

	if app.browser != "" {
		report("opening", nil)
		var found []mediaSource
		found, browserErr = sniffBrowser(ctx, client, app.browser, pageURL, func(stage string, source *mediaSource) {
			if source != nil {
				add([]mediaSource{*source}, "browser")
			}
			if stage == "playing" && len(candidates) > 0 {
				stage = "capturing"
			}
			report(stage, append([]videoCandidate(nil), candidates...))
		})
		// Only completed browser results carry the cookies needed for replay.
		if browserErr != nil && len(candidates) > 0 {
			candidates = nil
			clear(seen)
		}
		add(found, "browser")
	}
	add(declared, "page")

	if len(candidates) == 0 && app.ytdlp != "" {
		report("extracting", nil)
		add(extractMedia(ctx, client, app.ytdlp, pageURL), "extractor")
	}
	if len(candidates) != 0 {
		return candidates, nil
	}
	if openErr != nil {
		return nil, openErr
	}
	if browserErr != nil {
		return nil, browserErr
	}
	return nil, errors.New("没有捕获到 MP4 或 m3u8。请确认页面无需登录且能播放。")
}

func newCandidate(page *url.URL, source mediaSource, method string) videoCandidate {
	return videoCandidate{ID: rand.Text(), URL: source.url.String(), Kind: source.kind, Method: method, source: source, page: page}
}

func (app *application) downloadSelected(ctx context.Context, item videoCandidate, observer downloadObserver) (string, error) {
	ctx, cancel := context.WithTimeout(sourceContext(ctx, item.page), 2*time.Hour)
	defer cancel()
	client := newDownloadClient()
	defer client.CloseIdleConnections()
	return app.saveDiscovered(ctx, client, item.source, observer)
}
