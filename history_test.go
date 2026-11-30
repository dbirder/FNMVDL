package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHistoryRecoveryAndRemoval(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "first.mp4")
	if err := os.WriteFile(file, []byte("saved video"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	source, _ := url.Parse("https://example.test/clip.mp4?token=transient-secret")
	first := &downloadJob{
		jobStatus: jobStatus{ID: "first", CandidateID: "temporary-candidate", CreatedAt: now, UpdatedAt: now, CanRetry: true,
			downloadStatus: downloadStatus{State: "saved", Filename: "first.mp4"}},
		source: source,
	}
	second := &downloadJob{jobStatus: jobStatus{ID: "second", CreatedAt: now.Add(time.Second), UpdatedAt: now,
		downloadStatus: downloadStatus{State: "downloading", Filename: "second.mp4"}}}

	path := filepath.Join(dir, "history.json")
	initial := &application{historyPath: path}
	if err := initial.saveHistoryLocked([]*downloadJob{first, second}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "transient-secret") || strings.Contains(string(data), "temporary-candidate") {
		t.Fatalf("history contains transient data or failed to read: %v", err)
	}
	app := &application{ctx: context.Background(), historyPath: path, dir: dir}
	if err := app.loadHistory(); err != nil {
		t.Fatal(err)
	}
	if len(app.jobs) != 2 || app.jobs[0].State != "saved" || app.jobs[1].State != "interrupted" ||
		app.jobs[1].CanRetry || !app.jobs[0].CreatedAt.Equal(now) {
		t.Fatal("history or recovery state did not persist")
	}
	app.jobs = append(app.jobs, &downloadJob{jobStatus: jobStatus{
		ID: "third", CreatedAt: now, UpdatedAt: now,
		downloadStatus: downloadStatus{State: "paused", Filename: "third.mp4"},
	}})
	out := httptest.NewRecorder()
	app.removeHistoryLocked(out, sourceInput{Action: "removeRecord", JobID: "first"})
	if out.Code != http.StatusOK || len(app.jobs) != 2 {
		t.Fatalf("single removal: %d %s", out.Code, out.Body.String())
	}
	out = httptest.NewRecorder()
	app.removeHistoryLocked(out, sourceInput{Action: "clearHistory"})
	if out.Code != http.StatusOK || len(app.jobs) != 1 || app.jobs[0].ID != "third" {
		t.Fatalf("bulk removal affected active history: %d %s", out.Code, out.Body.String())
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("history removal touched the video: %v", err)
	}
	data, err = os.ReadFile(path)
	var remaining []jobStatus
	if err != nil || json.Unmarshal(data, &remaining) != nil || len(remaining) != 1 || remaining[0].ID != "third" {
		t.Fatalf("history removal was not committed: %v", err)
	}
}

func TestSavedVideoRangeAndAttachment(t *testing.T) {
	dir := t.TempDir()
	const filename = "测试视频.mp4"
	if err := os.WriteFile(filepath.Join(dir, filename), []byte("sample video"), 0600); err != nil {
		t.Fatal(err)
	}
	handler := (&application{dir: dir}).routes(true)
	video := "http://gateway" + appPath + "/api/files/video?name=" + url.QueryEscape(filename)
	req := httptest.NewRequest("GET", video, nil)
	req.Header.Set("Range", "bytes=0-5")
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != http.StatusForbidden {
		t.Fatalf("video was available without admin auth: %d", out.Code)
	}
	req.Header.Set("X-Trim-Isadmin", "true")
	out = httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != http.StatusPartialContent || out.Body.String() != "sample" || out.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range failed: %d %s", out.Code, out.Body.String())
	}
	req = httptest.NewRequest("GET", video+"&download=1", nil)
	req.Header.Set("X-Trim-Isadmin", "true")
	out = httptest.NewRecorder()
	handler.ServeHTTP(out, req)
	if out.Code != http.StatusOK || !strings.HasPrefix(out.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("attachment failed: %d %v", out.Code, out.Header())
	}
}
