package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
)

func (app *application) loadHistory() error {
	payload, err := os.ReadFile(app.historyPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var records []jobStatus
	if err := json.Unmarshal(payload, &records); err != nil {
		return err
	}
	seen := make(map[string]bool, len(records))
	recovered := false
	for _, record := range records {
		if record.ID == "" || record.CreatedAt.IsZero() || seen[record.ID] {
			return errors.New("invalid download history record")
		}
		seen[record.ID] = true
		record.CandidateID, record.CanRetry = "", false
		if !record.historical() {
			record.markInterrupted()
			recovered = true
		}
		app.jobs = append(app.jobs, &downloadJob{jobStatus: record})
	}
	if recovered {
		return app.saveHistoryLocked(app.jobs)
	}
	return nil
}

// Store only the user-visible record. Signed links, headers and session cookies
// belong to the in-memory job and are never needed to recover the history.
func (app *application) saveHistoryLocked(jobs []*downloadJob) error {
	if app.historyPath == "" {
		return nil
	}
	records := make([]jobStatus, 0, len(jobs))
	for _, job := range jobs {
		record := job.jobStatus
		record.CandidateID, record.CanRetry = "", false
		record.Progress.BytesPerSecond = 0
		records = append(records, record)
	}
	if err := writeHistory(app.historyPath, records); err != nil {
		log.Printf("save download history: %v", err)
		app.historyError = "下载记录暂时无法写入，请检查应用存储空间和权限。"
		return err
	}
	app.historyError = ""
	return nil
}

func writeHistory(path string, records []jobStatus) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".fnmvdl-history-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := json.NewEncoder(file).Encode(records); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (record jobStatus) historical() bool {
	switch record.State {
	case "saved", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func (record *jobStatus) markInterrupted() {
	record.State = "interrupted"
	record.Error = "应用已重启，请重新嗅探后下载。"
	record.UpdatedAt = time.Now()
	record.CanRetry = false
	record.Progress.BytesPerSecond = 0
}
