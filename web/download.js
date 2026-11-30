"use strict";

const root = "/app/fnmvdl/api";
const directory = "fnmvdl/downloads";
const byId = (id) => document.getElementById(id);
const icon = (name) => `<svg class="icon" aria-hidden="true"><use href="#i-${name}"/></svg>`;
const size = new Intl.NumberFormat("zh-CN", { maximumFractionDigits: 1 });
const date = new Intl.DateTimeFormat("zh-CN", { dateStyle: "short", timeStyle: "short" });
const motion = matchMedia("(prefers-reduced-motion: reduce)");
const candidateNodes = new Map();
const jobRows = new Map();
const scanBusy = new Set(["detecting", "browsing", "stopping"]);
const jobBusy = new Set(["queued", "detecting", "browsing", "downloading", "merging", "pausing"]);
const historyStates = new Set(["saved", "failed", "cancelled", "interrupted"]);
const states = {
  queued: "等待下载", detecting: "正在检查地址", browsing: "正在解析页面", downloading: "下载中",
  merging: "正在封装 MP4", pausing: "正在暂停", paused: "已暂停", saved: "已保存", failed: "下载失败",
  cancelled: "已取消", interrupted: "已中断",
};
const methods = { browser: "浏览器请求", page: "网页源码", extractor: "yt-dlp", direct: "媒体直链" };
const anchors = [[71, 31], [33, 65], [70, 71], [33, 26], [59, 19], [22, 53]];

let snapshot;
let files = [];
let fileRevision = "";
let lastFilesAt = 0;
let selectedId;
let filter = "all";
let sortOrder = "newest";
let queueLimit = 24;
let filesLimit = 24;
let timer;
let toastTimer;
let requestPending = false;
let refreshPending;
let connectionLost = false;
let configError = false;
let queueLayout = "";
let libraryLayout = "";
let dialogJob;
let historyTarget;

try {
  if (localStorage.getItem("fnmvdl-queue-sort") === "oldest") sortOrder = "oldest";
} catch { /* Browsers can disable local storage. */ }

async function api(path, body) {
  const response = await fetch(root + path, body ? {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  } : {});
  const result = await response.json().catch(() => null);
  if (!response.ok || result === null) {
    throw new Error(result?.error || "暂时无法连接应用，请确认飞牛登录状态。");
  }
  return result;
}

function formatBytes(bytes) {
  let unit = 0;
  while (bytes >= 1024 && unit < 3) {
    bytes /= 1024;
    unit++;
  }
  return size.format(bytes) + " " + ["B", "KiB", "MiB", "GiB"][unit];
}

function mediaName(address) {
  const url = new URL(address);
  const name = url.pathname.split("/").filter(Boolean).pop() || url.hostname;
  try { return decodeURIComponent(name); } catch { return name; }
}

function formatLabel(kind) { return kind === "hls" ? "m3u8" : "MP4"; }

function notify(message, isError = false) {
  clearTimeout(toastTimer);
  const node = byId("feedback");
  node.dataset.tone = isError ? "error" : "normal";
  node.textContent = message;
  toastTimer = setTimeout(() => { node.textContent = ""; }, isError ? 6500 : 3500);
}

function updateNavigation(hash = location.hash) {
  const current = ["#queue", "#library"].includes(hash) ? hash : "#scan";
  document.querySelectorAll(".app-nav a").forEach((link) => {
    if (link.getAttribute("href") === current) link.setAttribute("aria-current", "location");
    else link.removeAttribute("aria-current");
  });
}

function renderScan(scan, candidates) {
  const busy = scanBusy.has(scan.state);
  byId("radar").dataset.phase = busy ? "scanning" : scan.state === "ready" ? "complete" : "idle";
  byId("radar-state").dataset.tone = busy || scan.state === "ready" ? "active" : "idle";
  const stages = { opening: "正在打开网页", playing: "正在尝试播放", capturing: "正在捕获请求", extracting: "正在解析页面" };
  const final = { idle: "等待嗅探", ready: "嗅探完成", stopped: "嗅探已停止", failed: "嗅探失败", stopping: "正在停止" };
  const label = final[scan.state] || stages[scan.stage] || "正在嗅探";
  const radarLabel = byId("radar-label");
  if (radarLabel.textContent !== label) radarLabel.textContent = label;
  const resultCount = byId("result-count");
  const countLabel = candidates.length + " 个地址";
  if (resultCount.textContent !== countLabel) resultCount.textContent = countLabel;
  byId("scan-action").textContent = scan.state === "stopping" ? "正在停止" : busy ? "停止嗅探" : "开始嗅探";
  byId("scan-button").classList.toggle("primary", !busy);
  byId("scan-button").disabled = requestPending || scan.state === "stopping";
  byId("source-url").readOnly = busy;
  const stage = { opening: 0, playing: 1, capturing: 2, extracting: 2 }[scan.stage] ?? 0;
  const attemptedPlayer = ["playing", "capturing"].includes(scan.stage) || candidates.some((item) => item.method === "browser");
  Array.from(byId("scan-steps").children).forEach((row, index) => {
    const done = (scan.state === "ready" || (busy && index < stage)) && (index !== 1 || attemptedPlayer);
    const active = busy && index === stage && scan.state !== "stopping";
    row.dataset.state = done ? "done" : active ? "active" : "pending";
    if (active) row.setAttribute("aria-current", "step"); else row.removeAttribute("aria-current");
    row.querySelector("use").setAttribute("href", done ? "#i-check" : "#i-circle");
  });
}

function candidatePosition(index) {
  if (index < anchors.length) return anchors[index];
  const angle = index * 2.4;
  const radius = index % 2 === 0 ? 36 : 21;
  return [50 + Math.cos(angle) * radius, 50 + Math.sin(angle) * radius];
}

function makeCandidate(item, index) {
  const number = String(index + 1).padStart(2, "0");
  const type = formatLabel(item.kind);
  const name = mediaName(item.url);
  const kind = item.kind === "hls" ? "HLS" : "MP4";
  const point = document.createElement("button");
  point.type = "button";
  point.className = "signal";
  point.dataset.kind = kind;
  const [x, y] = candidatePosition(index);
  point.style.setProperty("--x", x + "%");
  point.style.setProperty("--y", y + "%");
  point.setAttribute("aria-label", number + " " + name + " " + type);
  point.innerHTML = '<span class="signal-core" aria-hidden="true"></span><span class="signal-label" aria-hidden="true"></span>';
  point.querySelector(".signal-label").textContent = number + " · " + type;
  if (index >= anchors.length) point.dataset.compact = "true";

  const line = document.createElement("li");
  const option = document.createElement("button");
  option.type = "button";
  option.className = "candidate";
  option.dataset.kind = kind;
  option.innerHTML = '<span class="candidate-number numeric"></span><span class="candidate-main"><span class="candidate-title"></span><span class="candidate-address numeric"></span></span><span class="format numeric"></span>';
  option.querySelector(".candidate-number").textContent = number;
  option.querySelector(".candidate-title").textContent = name;
  const url = new URL(item.url);
  option.querySelector(".candidate-address").textContent = url.host + url.pathname;
  option.querySelector(".format").textContent = type;
  const select = () => { selectedId = item.id; renderSelection(); };
  point.addEventListener("click", () => {
    select();
    line.scrollIntoView({ block: "nearest", behavior: motion.matches ? "instant" : "smooth" });
  });
  option.addEventListener("click", select);
  line.append(option);
  return { point, line, option };
}

function renderCandidates(candidates, scan) {
  const list = byId("candidates");
  const dots = byId("signals");
  const ids = new Set(candidates.map((item) => item.id));
  for (const [id, nodes] of candidateNodes) {
    if (!ids.has(id)) {
      nodes.point.remove();
      nodes.line.remove();
      candidateNodes.delete(id);
    }
  }
  if (candidates.length) {
    list.querySelector(".empty")?.remove();
    candidates.forEach((item, index) => {
      if (candidateNodes.has(item.id)) return;
      const nodes = makeCandidate(item, index);
      candidateNodes.set(item.id, nodes);
      dots.append(nodes.point);
      list.append(nodes.line);
    });
  } else {
    let empty = list.querySelector(".empty");
    if (!empty) {
      empty = document.createElement("li");
      empty.className = "empty";
      list.append(empty);
    }
    empty.textContent = scan.error || ({ stopped: "嗅探已停止。", ready: "没有找到视频。" }[scan.state]) ||
      (scanBusy.has(scan.state) ? "等待媒体请求…" : "暂无结果");
  }
  if (!ids.has(selectedId)) selectedId = candidates[0]?.id;
  renderSelection();
}

function selectedCandidate() {
  return snapshot?.candidates?.find((item) => item.id === selectedId);
}

function candidateJob(item) {
  if (!item) return undefined;
  return snapshot?.jobs.findLast((job) =>
    job.candidateId === item.id && job.state !== "cancelled" &&
    (job.state !== "saved" || files.some((file) => file.name === job.filename)),
  );
}

function renderSelection() {
  const selected = selectedCandidate();
  for (const [id, nodes] of candidateNodes) {
    nodes.point.setAttribute("aria-pressed", String(id === selectedId));
    nodes.option.setAttribute("aria-pressed", String(id === selectedId));
  }
  byId("selection").hidden = !selected;
  byId("source-detail").hidden = !selected;
  byId("media-address").textContent = selected?.url || "";
  byId("selection-note").textContent = selected
    ? [methods[selected.method], selected.kind === "hls" ? "下载后封装为 MP4" : ""].filter(Boolean).join(" · ")
    : "";
  byId("queue-selected").disabled = !selected || requestPending || scanBusy.has(snapshot?.scan.state);
  byId("queue-selected-label").textContent = candidateJob(selected) ? "查看任务" : "下载所选视频";
}

function orderedJobs() {
  const jobs = [...(snapshot?.jobs || [])];
  const direction = sortOrder === "oldest" ? 1 : -1;
  return jobs.sort((a, b) => direction * (Date.parse(a.createdAt) - Date.parse(b.createdAt) || a.id.localeCompare(b.id)));
}

function rowButton(name, label, filename, activate, subtle = false) {
  const button = document.createElement("button");
  button.type = "button";
  button.className = subtle ? "button subtle" : "button";
  button.innerHTML = icon(name) + label;
  button.setAttribute("aria-label", label + " " + filename);
  button.addEventListener("click", activate);
  return button;
}

function makeJobRow(job) {
  const row = document.createElement("li");
  row.className = "queue-row";
  row.tabIndex = -1;
  row.dataset.state = job.state;
  row.dataset.jobId = job.id;
  row.innerHTML = `
    <div class="queue-file"><span class="file-icon">${icon("video")}</span>
      <div class="file-text"><span class="file-title numeric"></span><span class="file-kind"></span></div>
    </div>
    <div class="transfer">
      <div class="transfer-top"><span class="transfer-status"></span><span class="transfer-value numeric"></span></div>
      <div class="progress" role="progressbar"><div class="progress-fill"></div></div>
      <p class="transfer-meta numeric"></p>
    </div>
    <div class="queue-action"></div>`;
  row.querySelector(".file-title").textContent = job.filename;
  const kind = job.kind === "hls" ? "m3u8 → MP4" : job.kind === "mp4" ? "MP4" : "";
  row.querySelector(".file-kind").textContent = [kind, job.createdAt && date.format(new Date(job.createdAt))].filter(Boolean).join(" · ");
  row.querySelector(".progress").setAttribute("aria-label", job.filename + " 下载进度");
  const actions = row.querySelector(".queue-action");
  const control = (action) => post("/jobs/control", { jobId: job.id, action });
  if (job.state === "saved") actions.append(rowButton("folder", "查看文件", job.filename, () => showFile(job)));
  if (job.canRetry && ["failed", "paused"].includes(job.state)) {
    actions.append(rowButton("play", "从头重试", job.filename, () => control("retry")));
  }
  if (jobBusy.has(job.state) && job.state !== "pausing") {
    actions.append(rowButton("pause", "暂停", job.filename, () => control("pause")));
  }
  if (job.state === "queued" || job.state === "paused") {
    actions.append(rowButton("close", "取消任务", job.filename, () => control("cancel"), true));
  } else if (historyStates.has(job.state)) {
    actions.append(rowButton("trash", "移除记录", job.filename, () => confirmHistory(job), true));
  }
  return row;
}

function updateProgress(job, row) {
  const progress = job.progress || {};
  const bytes = progress.bytes || 0;
  const segments = progress.segments || 0;
  const hasSegments = job.kind === "hls";
  const total = hasSegments ? progress.totalSegments : progress.totalBytes;
  const amount = hasSegments ? segments : bytes;
  const fraction = job.state === "saved" ? 1 : total ? Math.min(1, amount / total) : 0;
  const percentage = Math.floor(fraction * 100);
  const known = job.state === "saved" || Boolean(total);
  const indeterminate = job.state === "merging" || (!known && jobBusy.has(job.state) && !["queued", "pausing"].includes(job.state));
  const track = row.querySelector(".progress");
  track.hidden = historyStates.has(job.state);
  track.dataset.indeterminate = String(indeterminate);
  track.style.setProperty("--fraction", fraction);
  track.setAttribute("aria-valuetext", states[job.state] + (known && !indeterminate ? " " + percentage + "%" : ""));
  if (known && !indeterminate) track.setAttribute("aria-valuenow", percentage); else track.removeAttribute("aria-valuenow");
  row.querySelector(".transfer-status").textContent = states[job.state];
  row.querySelector(".transfer-value").textContent = !track.hidden && known && !indeterminate ? percentage + "%" : "";
  let detail = "";
  if (job.state === "saved") detail = formatBytes(job.size || 0);
  else if (job.state === "failed" || job.state === "interrupted") detail = job.error;
  else if (job.state === "downloading") {
    const parts = hasSegments ? (total ? `${segments} / ${total} 个分片` : `已抓取 ${segments} 个分片`) : "";
    const transferred = !hasSegments && total ? `${formatBytes(bytes)} / ${formatBytes(total)}` : formatBytes(bytes);
    detail = [parts, transferred, progress.bytesPerSecond > 0 && formatBytes(progress.bytesPerSecond) + "/s"].filter(Boolean).join(" · ");
  }
  row.querySelector(".transfer-meta").textContent = detail || "";
}

function renderQueue() {
  const jobs = orderedJobs();
  const archived = jobs.filter((job) => historyStates.has(job.state)).length;
  const counts = { all: jobs.length, pending: jobs.length - archived, history: archived };
  const names = { all: "全部", pending: "未完成", history: "历史" };
  byId("clear-history").disabled = !archived || requestPending;
  const historyError = byId("history-error");
  const message = snapshot?.historyError || "";
  if (historyError.textContent !== message) historyError.textContent = message;
  historyError.hidden = !message;
  document.querySelectorAll(".filter").forEach((button) => {
    const key = button.dataset.filter;
    button.setAttribute("aria-pressed", String(key === filter));
    button.textContent = names[key] + " " + counts[key];
  });
  const filtered = jobs.filter((job) => filter === "all" || (filter === "history") === historyStates.has(job.state));
  const visible = filtered.slice(0, queueLimit);
  byId("queue-more-wrap").hidden = filtered.length <= queueLimit;
  const layout = JSON.stringify([filter, ...visible.map(({ id, state, filename, kind }) => [id, state, filename, kind])]);
  if (queueLayout !== layout) {
    queueLayout = layout;
    const focused = document.activeElement?.closest(".queue-row");
    const focusedControl = document.activeElement?.tagName === "BUTTON";
    const list = byId("queue-list");
    const rows = visible.map((job) => makeJobRow(job));
    jobRows.clear();
    rows.forEach((row) => jobRows.set(row.dataset.jobId, row));
    list.replaceChildren(...rows);
    if (!rows.length) {
      const empty = document.createElement("li");
      empty.className = "empty";
      empty.textContent = filter === "history" ? "暂无历史记录" : "暂无下载任务";
      list.append(empty);
    }
    const next = focused && jobRows.get(focused.dataset.jobId);
    if (next) ((focusedControl && next.querySelector("button")) || next).focus({ preventScroll: true });
    else if (focused) document.querySelector('.filter[aria-pressed="true"]').focus({ preventScroll: true });
  }
  visible.forEach((job) => updateProgress(job, jobRows.get(job.id)));
}

function showJob(id) {
  updateNavigation("#queue");
  filter = "all";
  queueLimit = Math.max(queueLimit, orderedJobs().findIndex((job) => job.id === id) + 1);
  renderQueue();
  const row = jobRows.get(id);
  if (row) {
    row.focus({ preventScroll: true });
    row.scrollIntoView({ block: "nearest", behavior: motion.matches ? "instant" : "smooth" });
  }
}

function renderFiles() {
  const visible = files.slice(0, filesLimit);
  byId("files-more-wrap").hidden = files.length <= filesLimit;
  const layout = JSON.stringify(visible);
  if (libraryLayout === layout) return;
  libraryLayout = layout;
  const list = byId("file-list");
  const rows = visible.map((file) => {
    const row = document.createElement("li");
    row.className = "queue-row library-row";
    row.innerHTML = `<div class="queue-file"><span class="file-icon">${icon("video")}</span>
      <div class="file-text"><span class="file-title numeric"></span><span class="file-kind"></span></div></div>
      <div class="queue-action"></div>`;
    row.querySelector(".file-title").textContent = file.name;
    row.querySelector(".file-kind").textContent = formatBytes(file.size) + " · " + date.format(new Date(file.modified));
    row.querySelector(".queue-action").append(rowButton("play", "播放", file.name, () =>
      showFile({ filename: file.name, size: file.size }),
    ));
    return row;
  });
  if (!rows.length) {
    const empty = document.createElement("li");
    empty.className = "empty";
    empty.textContent = "暂无保存的视频";
    rows.push(empty);
  }
  list.replaceChildren(...rows);
}

function showFile(job) {
  dialogJob = job;
  const file = files.find((item) => item.name === job.filename);
  byId("dialog-file").textContent = job.filename;
  byId("dialog-meta").textContent = file ? formatBytes(file.size) : "";
  byId("dialog-path").textContent = directory + "/" + job.filename;
  const video = byId("file-video");
  const save = byId("save-file");
  const error = byId("file-error");
  video.hidden = save.hidden = !file;
  error.hidden = Boolean(file);
  error.textContent = file ? "" : "文件已移出下载目录。";
  if (file) {
    const endpoint = root + "/files/video?name=" + encodeURIComponent(job.filename);
    video.src = endpoint;
    save.href = endpoint + "&download=1";
    save.download = job.filename;
  }
  byId("file-dialog").showModal();
}

function confirmHistory(job) {
  historyTarget = job;
  byId("history-dialog-title").textContent = job ? "移除记录" : "清理历史";
  byId("history-dialog-description").textContent = job ? "移除「" + job.filename + "」的任务记录。" :
    "清除已保存、失败、取消和中断的任务记录。此操作仅清理记录。";
  byId("history-dialog").showModal();
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    notify("已复制");
  } catch {
    const area = document.createElement("textarea");
    area.className = "clipboard-helper";
    area.value = text;
    area.readOnly = true;
    (byId("file-dialog").open ? byId("file-dialog") : document.body).append(area);
    const previous = document.activeElement;
    area.select();
    let copied = false;
    try { copied = document.execCommand("copy"); } catch { /* Text is still available for manual copying. */ }
    area.remove();
    previous?.focus();
    notify(copied ? "已复制" : "可以直接选中文本进行复制。");
  }
}

function schedule() {
  clearTimeout(timer);
  if (document.hidden || requestPending) return;
  const important = snapshot && (scanBusy.has(snapshot.scan.state) || snapshot.jobs.some((job) => jobBusy.has(job.state)));
  timer = setTimeout(refresh, important ? 450 : 3500);
}

function refresh() {
  if (refreshPending) return refreshPending;
  refreshPending = (async () => {
    try {
      const next = await api("/status");
      if (!snapshot && next.scan.url && !byId("source-url").value) byId("source-url").value = next.scan.url;
      const newRevision = JSON.stringify(next.jobs.filter((job) => job.state === "saved").map(({ id, filename }) => [id, filename]));
      snapshot = next;
      const captured = next.candidates || [];
      renderScan(next.scan, captured);
      renderCandidates(captured, next.scan);
      if (newRevision !== fileRevision || Date.now() - lastFilesAt >= 12000) {
        try {
          files = await api("/files");
          fileRevision = newRevision;
          configError = false;
        } catch (error) {
          if (!configError) notify(error.message, true);
          configError = true;
        }
        lastFilesAt = Date.now();
      }
      renderQueue();
      renderFiles();
      renderSelection();
      connectionLost = false;
      return true;
    } catch (error) {
      if (!connectionLost) notify(error.message, true);
      connectionLost = true;
      byId("scan-button").disabled = false;
      return false;
    }
  })().finally(() => { refreshPending = null; schedule(); });
  return refreshPending;
}

async function post(path, data, done) {
  if (requestPending) return;
  clearTimeout(timer);
  requestPending = true;
  byId("scan-button").disabled = true;
  renderSelection();
  try {
    if (!snapshot && !await refresh()) return;
    const result = await api(path, { ...data, csrfToken: snapshot.csrfToken });
    if (refreshPending) await refreshPending;
    await refresh();
    done?.(result);
  } catch (error) {
    notify(error.message, true);
    await refresh();
  } finally {
    requestPending = false;
    if (snapshot) renderScan(snapshot.scan, snapshot.candidates || []);
    else byId("scan-button").disabled = false;
    renderSelection();
    renderQueue();
    schedule();
  }
}

byId("source-form").addEventListener("submit", (event) => {
  event.preventDefault();
  if (scanBusy.has(snapshot?.scan.state)) {
    if (snapshot.scan.state !== "stopping") post("/scans/stop", {});
    return;
  }
  const input = byId("source-url");
  let address;
  try { address = new URL(input.value.trim()); } catch { /* Report the error beside the field. */ }
  if (!address || !["http:", "https:"].includes(address.protocol) || address.username || address.password) {
    byId("url-error").textContent = "请输入有效的 HTTP 或 HTTPS 网页或视频地址。";
    byId("url-error").hidden = false;
    input.setAttribute("aria-invalid", "true");
    input.focus();
    return;
  }
  post("/scans", { url: address.href });
});
byId("source-url").addEventListener("input", () => {
  byId("source-url").removeAttribute("aria-invalid");
  byId("url-error").hidden = true;
});
byId("queue-selected").addEventListener("click", () => {
  const selected = selectedCandidate();
  if (!selected) return;
  const existing = candidateJob(selected);
  if (existing) { showJob(existing.id); return; }
  post("/downloads", { candidateId: selected.id }, (job) => {
    notify("已加入下载队列");
    showJob(job.id);
  });
});
byId("copy-address").addEventListener("click", () => { const item = selectedCandidate(); if (item) copy(item.url); });
byId("copy-path").addEventListener("click", () => { if (dialogJob) copy(directory + "/" + dialogJob.filename); });
byId("close-dialog").addEventListener("click", () => byId("file-dialog").close());
byId("file-dialog").addEventListener("close", () => {
  const video = byId("file-video");
  video.removeAttribute("src");
  video.load();
});
byId("file-video").addEventListener("error", () => {
  if (!byId("file-dialog").open || !byId("file-video").hasAttribute("src")) return;
  const error = byId("file-error");
  error.textContent = "当前浏览器无法播放此视频，可以保存到设备后打开。";
  error.hidden = false;
});
mountChoiceMenu(byId("queue-order"), sortOrder, (value) => {
  sortOrder = value;
  queueLimit = 24;
  try { localStorage.setItem("fnmvdl-queue-sort", sortOrder); } catch { /* Optional preference. */ }
  renderQueue();
});
byId("queue-more").addEventListener("click", () => {
  queueLimit += 24;
  renderQueue();
});
byId("files-more").addEventListener("click", () => {
  filesLimit += 24;
  renderFiles();
});
byId("clear-history").addEventListener("click", () => confirmHistory());
byId("keep-history").addEventListener("click", () => byId("history-dialog").close());
byId("confirm-history").addEventListener("click", () => {
  const action = historyTarget ? "removeRecord" : "clearHistory";
  post("/jobs/control", { action, jobId: historyTarget?.id }, (result) => {
    byId("history-dialog").close();
    notify("已清理 " + result.removed + " 条记录");
    document.querySelector('.filter[aria-pressed="true"]').focus({ preventScroll: true });
  });
});
document.querySelectorAll(".filter").forEach((button) => button.addEventListener("click", () => {
  filter = button.dataset.filter;
  queueLimit = 24;
  renderQueue();
}));
window.addEventListener("hashchange", () => updateNavigation());
document.addEventListener("visibilitychange", () => { if (document.hidden) clearTimeout(timer); else refresh(); });

renderCandidates([], { state: "idle" });
renderQueue();
renderFiles();
updateNavigation();
refresh();
