package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxVideoSize = 10 << 30

type requestedLANAddress struct{}

func sourceContext(ctx context.Context, source *url.URL) context.Context {
	if addr, err := netip.ParseAddr(source.Hostname()); err == nil && addr.Unmap().IsPrivate() {
		return context.WithValue(ctx, requestedLANAddress{}, addr.Unmap())
	}
	return ctx
}

func parseSource(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || target.Hostname() == "" || target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, errors.New("请输入有效的 HTTP 或 HTTPS 网页或视频地址。")
	}
	return target, nil
}

func newDownloadClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Hour,
		Transport: &http.Transport{
			DialContext:           dialVideoSource,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
			IdleConnTimeout:       30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, previous []*http.Request) error {
			if len(previous) >= 5 {
				return errors.New("重定向次数过多")
			}
			_, err := parseSource(req.URL.String())
			req.Header.Del("Referer")
			return err
		},
	}
}

func dialVideoSource(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	localAddrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	local := make(map[netip.Addr]bool, len(localAddrs))
	for _, address := range localAddrs {
		if prefix, err := netip.ParsePrefix(address.String()); err == nil {
			local[prefix.Addr().Unmap()] = true
		}
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	allowedLAN, _ := ctx.Value(requestedLANAddress{}).(netip.Addr)
	dialError := errors.New("目标地址不可用")
	for _, addr := range addrs {
		addr = addr.Unmap()
		if !addr.IsGlobalUnicast() || local[addr] || sharedAddressSpace.Contains(addr) {
			continue
		}
		if addr.IsPrivate() && addr != allowedLAN {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
		if err == nil {
			return conn, nil
		}
		dialError = err
	}
	return nil, dialError
}

var sharedAddressSpace = netip.MustParsePrefix("100.64.0.0/10")

func openMedia(ctx context.Context, client *http.Client, source *url.URL, headers http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, source.String(), nil)
	if err != nil {
		return nil, errors.New("链接格式无效。")
	}
	req.Header = headers.Clone()
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("无法连接视频来源，请检查链接是否可访问。")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("视频来源返回 HTTP %d，请检查链接。", resp.StatusCode)
	}
	return resp, nil
}

func mediaType(reader *bufio.Reader) (string, error) {
	prefix, err := reader.Peek(512)
	if err != nil && err != io.EOF {
		return "", errors.New("无法读取视频来源的响应。")
	}
	if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(string(prefix), "\uFEFF")), "#EXTM3U") {
		return "hls", nil
	}
	if http.DetectContentType(prefix) == "video/mp4" {
		return "mp4", nil
	}
	return "", nil
}

func saveMP4(resp *http.Response, reader io.Reader, dir string, report func(transferProgress)) (string, error) {
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("视频来源只返回了部分 MP4 内容。")
	}
	if resp.ContentLength > maxVideoSize {
		return "", errors.New("文件超过单次下载上限 10 GiB。")
	}

	partial, err := os.CreateTemp(dir, ".fnmvdl-*.part")
	if err != nil {
		return "", errors.New("无法创建下载文件，请检查应用目录权限和空间。")
	}
	defer os.Remove(partial.Name())
	defer partial.Close()

	meter := newTransferMeter(report)
	meter.setCapacity(max(resp.ContentLength, 0), 0)
	written, err := io.Copy(io.MultiWriter(partial, meter), io.LimitReader(reader, maxVideoSize+1))
	meter.flush()
	if err != nil {
		return "", errors.New("下载中断或写入失败，请检查网络和可用空间后重试。")
	}
	if written > maxVideoSize {
		return "", errors.New("文件超过单次下载上限 10 GiB。")
	}
	if err := partial.Chmod(0644); err != nil {
		return "", errors.New("无法设置下载文件权限。")
	}
	if err := partial.Close(); err != nil {
		return "", errors.New("无法保存下载文件，请检查可用空间。")
	}

	name := resp.Request.URL.Path
	_, disposition, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	if err == nil && disposition["filename"] != "" {
		name = disposition["filename"]
	}
	return publishFile(partial.Name(), dir, filename(name))
}

type transferMeter struct {
	mu         sync.Mutex
	state      transferProgress
	report     func(transferProgress)
	lastSample time.Time
	lastBytes  int64
}

func newTransferMeter(report func(transferProgress)) *transferMeter {
	return &transferMeter{report: report, lastSample: time.Now()}
}

func (meter *transferMeter) Write(data []byte) (int, error) {
	meter.mu.Lock()
	defer meter.mu.Unlock()
	meter.state.Bytes += int64(len(data))
	if time.Since(meter.lastSample) >= 250*time.Millisecond {
		meter.publishLocked()
	}
	return len(data), nil
}

func (meter *transferMeter) setCapacity(bytes int64, segments int) {
	meter.mu.Lock()
	defer meter.mu.Unlock()
	if meter.state.TotalBytes == bytes && meter.state.TotalSegments == segments {
		return
	}
	meter.state.TotalBytes, meter.state.TotalSegments = bytes, segments
	if meter.report != nil {
		meter.report(meter.state)
	}
}

func (meter *transferMeter) finishedSegment() {
	meter.mu.Lock()
	defer meter.mu.Unlock()
	meter.state.Segments++
	if meter.state.TotalSegments > 0 && meter.state.Segments > meter.state.TotalSegments {
		meter.state.TotalSegments = 0
	}
	if meter.report != nil {
		meter.report(meter.state)
	}
}

func (meter *transferMeter) flush() {
	meter.mu.Lock()
	defer meter.mu.Unlock()
	meter.publishLocked()
}

func (meter *transferMeter) publishLocked() {
	now := time.Now()
	elapsed := now.Sub(meter.lastSample).Seconds()
	if elapsed >= .2 {
		meter.state.BytesPerSecond = int64(float64(meter.state.Bytes-meter.lastBytes) / elapsed)
		meter.lastBytes, meter.lastSample = meter.state.Bytes, now
	}
	if meter.report != nil {
		meter.report(meter.state)
	}
}

func filename(candidate string) string {
	name := path.Base(strings.ReplaceAll(candidate, `\`, "/"))
	name = strings.TrimSuffix(name, path.Ext(name))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	if len(name) > 180 {
		name = strings.ToValidUTF8(name[:180], "")
	}
	name = strings.Trim(name, " .")
	if name == "" || !utf8.ValidString(name) {
		name = "video"
	}
	return name + ".mp4"
}

func publishFile(temporary, dir, name string) (string, error) {
	stem := strings.TrimSuffix(name, ".mp4")
	for index := 1; index <= 1000; index++ {
		candidate := name
		if index != 1 {
			candidate = fmt.Sprintf("%s (%d).mp4", stem, index)
		}
		err := os.Link(temporary, filepath.Join(dir, candidate))
		if err == nil {
			return candidate, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", errors.New("无法完成文件保存，请检查应用目录权限和空间。")
		}
	}
	return "", errors.New("同名视频过多，请整理下载目录后重试。")
}
