package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const appPath = "/app/fnmvdl"

//go:embed web
var web embed.FS

type downloadStatus struct {
	State    string `json:"state"`
	Filename string `json:"filename,omitempty"`
	Error    string `json:"error,omitempty"`
}

type savedFile struct {
	Name     string    `json:"name"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

type application struct {
	ctx         context.Context
	dir         string
	ffmpeg      string
	ytdlp       string
	browser     string
	csrfToken   string
	historyPath string

	mu           sync.Mutex
	scanState    scanStatus
	scanCancel   context.CancelFunc
	candidates   []videoCandidate
	jobs         []*downloadJob
	activeJob    *downloadJob
	lastJob      *downloadJob
	worker       sync.WaitGroup
	historyError string
}

func main() {
	socket := flag.String("socket", "", "fnOS gateway Unix socket")
	listen := flag.String("listen", "", "loopback address for local development")
	dir := flag.String("downloads", "", "existing download directory")
	history := flag.String("history", "", "path to the download history")
	ffmpeg := flag.String("ffmpeg", "", "path to the FFmpeg executable")
	ytdlp := flag.String("yt-dlp", "", "path to the yt-dlp executable")
	browser := flag.String("browser", "", "path to the Chrome headless executable")
	flag.Parse()

	if *dir == "" || (*listen == "") == (*socket == "") {
		log.Fatal("supply a download directory and either -socket or -listen")
	}
	if *ffmpeg == "" {
		*ffmpeg, _ = exec.LookPath("ffmpeg")
	}
	if *ytdlp == "" {
		*ytdlp, _ = exec.LookPath("yt-dlp")
	}
	if *browser == "" {
		*browser, _ = exec.LookPath("chrome-headless-shell")
	}
	if *history == "" {
		*history = filepath.Join(*dir, ".fnmvdl-history.json")
	}
	if err := run(*socket, *listen, *dir, *ffmpeg, *ytdlp, *browser, *history); err != nil {
		log.Fatal(err)
	}
}

func run(socket, address, dir, ffmpeg, ytdlp, browser, history string) error {
	probe, err := os.CreateTemp(dir, ".fnmvdl-check-*")
	if err != nil {
		return errors.New("无法写入应用下载目录")
	}
	probe.Close()
	if err := os.Remove(probe.Name()); err != nil {
		return errors.New("无法清理应用下载目录中的检查文件")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	app := &application{
		ctx:         ctx,
		dir:         dir,
		ffmpeg:      ffmpeg,
		ytdlp:       ytdlp,
		browser:     browser,
		historyPath: history,
		csrfToken:   rand.Text(),
		scanState:   scanStatus{downloadStatus: downloadStatus{State: "idle"}},
	}
	if err := app.loadHistory(); err != nil {
		return errors.New("无法读取下载记录：" + err.Error())
	}
	listener, err := openListener(socket, address)
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{
		Handler:           app.routes(socket != ""),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	serverError := make(chan error, 1)
	go func() { serverError <- server.Serve(listener) }()

	select {
	case err = <-serverError:
	case <-ctx.Done():
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if shutdownError := server.Shutdown(shutdown); shutdownError != nil {
		return shutdownError
	}
	app.worker.Wait()
	return err
}

func openListener(socket, address string) (net.Listener, error) {
	if socket != "" {
		listener, err := net.Listen("unix", socket)
		if err != nil {
			return nil, err
		}
		if err := os.Chmod(socket, 0660); err != nil {
			listener.Close()
			return nil, err
		}
		return listener, nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil, errors.New("development mode requires a loopback IP address")
	}
	return net.Listen("tcp", address)
}

func (app *application) routes(requireAdmin bool) http.Handler {
	assets, err := fs.Sub(web, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET "+appPath+"/", http.StripPrefix(appPath, http.FileServerFS(assets)))
	mux.HandleFunc("GET "+appPath+"/api/status", app.getStatus)
	mux.HandleFunc("GET "+appPath+"/api/files", app.getFiles)
	mux.HandleFunc("GET "+appPath+"/api/files/video", app.serveVideo)
	mux.HandleFunc("POST "+appPath+"/api/scans", app.submitScan)
	mux.HandleFunc("POST "+appPath+"/api/scans/stop", app.stopScan)
	mux.HandleFunc("POST "+appPath+"/api/downloads", app.submit)
	mux.HandleFunc("POST "+appPath+"/api/jobs/control", app.controlJob)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")

		if requireAdmin && r.Header.Get("X-Trim-Isadmin") != "true" {
			http.Error(w, "请登录飞牛管理员账号后打开应用。", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type sourceInput struct {
	URL         string `json:"url"`
	CandidateID string `json:"candidateId"`
	CSRFToken   string `json:"csrfToken"`
	JobID       string `json:"jobId"`
	Action      string `json:"action"`
}

func (app *application) readSourceInput(w http.ResponseWriter, r *http.Request) (sourceInput, bool) {
	var input sourceInput
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, downloadStatus{Error: "请从下载页面提交链接。"})
		return input, false
	}
	body := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if body.Decode(&input) != nil || body.Decode(new(any)) != io.EOF {
		writeJSON(w, http.StatusBadRequest, downloadStatus{Error: "链接格式无效或链接过长。"})
		return input, false
	}
	// fnOS rewrites the request host and may omit Sec-Fetch-Site. Only the
	// same-origin, administrator-gated status API exposes this token.
	if subtle.ConstantTimeCompare([]byte(input.CSRFToken), []byte(app.csrfToken)) != 1 {
		writeJSON(w, http.StatusForbidden, downloadStatus{Error: "页面校验已失效，请重新提交。"})
		return input, false
	}
	return input, true
}

func (app *application) getStatus(w http.ResponseWriter, _ *http.Request) {
	app.mu.Lock()
	scan := app.scanState
	status := scan.downloadStatus
	if app.lastJob != nil {
		status = app.lastJob.jobStatus.downloadStatus
	}
	candidates := app.candidates
	historyError := app.historyError
	jobs := make([]jobStatus, 0, len(app.jobs))
	for _, job := range app.jobs {
		jobs = append(jobs, job.jobStatus)
	}
	app.mu.Unlock()
	writeJSON(w, http.StatusOK, struct {
		downloadStatus
		CSRFToken    string           `json:"csrfToken"`
		Candidates   []videoCandidate `json:"candidates,omitempty"`
		Scan         scanStatus       `json:"scan"`
		Jobs         []jobStatus      `json:"jobs"`
		HistoryError string           `json:"historyError,omitempty"`
	}{status, app.csrfToken, candidates, scan, jobs, historyError})
}

func (app *application) getFiles(w http.ResponseWriter, _ *http.Request) {
	entries, err := os.ReadDir(app.dir)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, downloadStatus{Error: "无法读取应用下载目录。"})
		return
	}

	files := make([]savedFile, 0)
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mp4") {
			continue
		}
		info, err := entry.Info()
		if err == nil {
			files = append(files, savedFile{Name: entry.Name(), Size: info.Size(), Modified: info.ModTime()})
		}
	}
	slices.SortFunc(files, func(a, b savedFile) int { return b.Modified.Compare(a.Modified) })
	writeJSON(w, http.StatusOK, files)
}

func (app *application) serveVideo(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if filepath.Base(name) != name || strings.ContainsAny(name, "\\\x00") || !strings.EqualFold(filepath.Ext(name), ".mp4") {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(app.dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
