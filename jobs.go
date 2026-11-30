package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type transferProgress struct {
	Bytes          int64 `json:"bytes"`
	TotalBytes     int64 `json:"totalBytes,omitempty"`
	Segments       int   `json:"segments,omitempty"`
	TotalSegments  int   `json:"totalSegments,omitempty"`
	BytesPerSecond int64 `json:"bytesPerSecond,omitempty"`
}

type downloadObserver struct {
	phase    func(state, name, kind string)
	progress func(transferProgress)
}

type jobStatus struct {
	downloadStatus
	ID          string           `json:"id"`
	CandidateID string           `json:"candidateId,omitempty"`
	Kind        string           `json:"kind,omitempty"`
	Progress    transferProgress `json:"progress"`
	Size        int64            `json:"size,omitempty"`
	CreatedAt   time.Time        `json:"createdAt"`
	UpdatedAt   time.Time        `json:"updatedAt"`
	CanRetry    bool             `json:"canRetry,omitempty"`
}

type downloadJob struct {
	jobStatus
	// Keep signed URLs and browser cookies in memory throughout the queue lifetime.
	source    *url.URL
	candidate videoCandidate
	cancel    context.CancelFunc
}

func (app *application) submit(w http.ResponseWriter, r *http.Request) {
	input, ok := app.readSourceInput(w, r)
	if !ok {
		return
	}
	source, err := parseSource(strings.TrimSpace(input.URL))
	if input.CandidateID == "" && err != nil {
		writeJSON(w, http.StatusBadRequest, downloadStatus{Error: err.Error()})
		return
	}

	app.mu.Lock()
	defer app.mu.Unlock()
	if app.scanCancel != nil && input.CandidateID != "" {
		writeJSON(w, http.StatusConflict, downloadStatus{Error: "请等嗅探结束后再下载。"})
		return
	}
	now := time.Now()
	job := &downloadJob{
		jobStatus: jobStatus{downloadStatus: downloadStatus{State: "queued"}, ID: rand.Text(), CreatedAt: now, UpdatedAt: now, CanRetry: true},
		source:    source,
	}
	if input.CandidateID != "" {
		for _, item := range app.candidates {
			if item.ID == input.CandidateID {
				job.candidate = item
				break
			}
		}
		if job.candidate.ID == "" {
			writeJSON(w, http.StatusNotFound, downloadStatus{Error: "这条嗅探结果已失效，请重新嗅探。"})
			return
		}
		job.CandidateID = job.candidate.ID
		job.Kind = job.candidate.Kind
		job.Filename = filename(job.candidate.source.url.Path)
	} else {
		job.Filename = filename(source.Path)
	}
	pending := 0
	for _, existing := range app.jobs {
		if existing.historical() {
			continue
		}
		if job.CandidateID != "" && job.CandidateID == existing.CandidateID {
			writeJSON(w, http.StatusAccepted, existing.jobStatus)
			return
		}
		pending++
	}
	if pending >= 100 {
		writeJSON(w, http.StatusConflict, downloadStatus{Error: "等待处理的任务过多，请先完成已有任务。"})
		return
	}
	jobs := append(app.jobs, job)
	if err := app.saveHistoryLocked(jobs); err != nil {
		writeJSON(w, http.StatusInternalServerError, downloadStatus{Error: app.historyError})
		return
	}
	app.jobs = jobs
	app.lastJob = job
	app.startNextLocked()
	writeJSON(w, http.StatusAccepted, job.jobStatus)
}

func (app *application) startNextLocked() {
	if app.activeJob != nil || app.ctx.Err() != nil {
		return
	}
	for _, job := range app.jobs {
		if job.State != "queued" {
			continue
		}
		ctx, cancel := context.WithCancel(app.ctx)
		job.cancel = cancel
		job.State, job.Error, job.Progress = "downloading", "", transferProgress{}
		job.UpdatedAt = time.Now()
		app.activeJob = job
		app.worker.Add(1)
		go app.runJob(ctx, job)
		return
	}
}

func (app *application) runJob(ctx context.Context, job *downloadJob) {
	defer app.worker.Done()
	observer := downloadObserver{
		phase: func(state, name, kind string) {
			app.mu.Lock()
			defer app.mu.Unlock()
			if job.State != "pausing" {
				job.State = state
				job.UpdatedAt = time.Now()
				if name != "" {
					job.Filename, job.Kind, job.Progress = name, kind, transferProgress{}
				}
			}
		},
		progress: func(progress transferProgress) {
			app.mu.Lock()
			defer app.mu.Unlock()
			if job.State != "pausing" {
				job.Progress = progress
			}
		},
	}
	var name string
	var err error
	if job.candidate.ID != "" {
		name, err = app.downloadSelected(ctx, job.candidate, observer)
	} else {
		name, err = app.download(ctx, job.source, observer)
	}

	app.mu.Lock()
	defer app.mu.Unlock()
	job.cancel()
	job.cancel = nil
	job.UpdatedAt = time.Now()
	switch {
	case err == nil:
		job.State, job.Filename = "saved", name
		if info, statErr := os.Stat(filepath.Join(app.dir, name)); statErr == nil {
			job.Size = info.Size()
		}
		job.clearSource()
	case job.State == "pausing":
		job.State = "paused"
	case app.ctx.Err() != nil:
		job.markInterrupted()
		job.clearSource()
	default:
		job.State, job.Error = "failed", err.Error()
	}
	app.activeJob = nil
	_ = app.saveHistoryLocked(app.jobs)
	app.startNextLocked()
}

func (job *downloadJob) clearSource() {
	job.source, job.candidate = nil, videoCandidate{}
	job.CanRetry = false
}

func (app *application) controlJob(w http.ResponseWriter, r *http.Request) {
	input, ok := app.readSourceInput(w, r)
	if !ok {
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if input.Action == "clearHistory" || input.Action == "removeRecord" {
		app.removeHistoryLocked(w, input)
		return
	}
	for _, job := range app.jobs {
		if job.ID != input.JobID {
			continue
		}
		before := job.jobStatus
		switch {
		case input.Action == "pause" && job.State == "queued":
			job.State = "paused"
		case input.Action == "pause" && job == app.activeJob && job.State != "pausing":
			job.State = "pausing"
		case input.Action == "retry" && job.CanRetry && (job.State == "paused" || job.State == "failed"):
			job.State, job.Error, job.Progress = "queued", "", transferProgress{}
		case input.Action == "cancel" && (job.State == "queued" || job.State == "paused"):
			job.State = "cancelled"
			job.CanRetry = false
		default:
			writeJSON(w, http.StatusConflict, downloadStatus{Error: "任务状态已更新，请刷新后再试。"})
			return
		}
		job.UpdatedAt = time.Now()
		if err := app.saveHistoryLocked(app.jobs); err != nil {
			job.jobStatus = before
			writeJSON(w, http.StatusInternalServerError, downloadStatus{Error: app.historyError})
			return
		}
		if job.State == "pausing" {
			job.cancel()
		} else if job.State == "cancelled" {
			job.clearSource()
		} else if job.State == "queued" {
			app.startNextLocked()
		}
		app.lastJob = job
		writeJSON(w, http.StatusOK, job.jobStatus)
		return
	}
	writeJSON(w, http.StatusNotFound, downloadStatus{Error: "找不到这条下载任务。"})
}

func (app *application) removeHistoryLocked(w http.ResponseWriter, input sourceInput) {
	remaining := make([]*downloadJob, 0, len(app.jobs))
	last := app.lastJob
	removed := 0
	for _, job := range app.jobs {
		if job.historical() && (input.Action == "clearHistory" || input.JobID == job.ID) {
			removed++
			if job == last {
				last = nil
			}
		} else {
			remaining = append(remaining, job)
		}
	}
	if input.Action == "removeRecord" && removed == 0 {
		writeJSON(w, http.StatusNotFound, downloadStatus{Error: "找不到可移除的历史记录。"})
		return
	}
	if removed > 0 {
		if err := app.saveHistoryLocked(remaining); err != nil {
			writeJSON(w, http.StatusInternalServerError, downloadStatus{Error: app.historyError})
			return
		}
		app.jobs, app.lastJob = remaining, last
	}
	writeJSON(w, http.StatusOK, struct {
		Removed int `json:"removed"`
	}{removed})
}
