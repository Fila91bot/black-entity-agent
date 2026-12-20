package main

import (
	"agent-orchestrator/internal/runstate"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

var (
	appDir     = "/home/agent/agent-app"
	logPath    = appDir + "/agent.log"
	binaryPath = appDir + "/agent-orchestrator"
)

type ServerInfo struct {
	Hostname    string     `json:"hostname"`
	UptimeHuman string     `json:"uptime"`
	LoadAvg     [3]float64 `json:"loadAvg"`
	MemTotalMB  int        `json:"memTotalMB"`
	MemUsedMB   int        `json:"memUsedMB"`
	DiskTotalGB float64    `json:"diskTotalGB"`
	DiskUsedGB  float64    `json:"diskUsedGB"`
}

type AgentInfo struct {
	Running    bool   `json:"running"`
	PID        int    `json:"pid"`
	StartedAt  string `json:"startedAt"`
	CPUPercent string `json:"cpuPercent"`
	MemPercent string `json:"memPercent"`
}

var runMu sync.RWMutex

type StatusResponse struct {
	runstate.State
	Server  ServerInfo `json:"server"`
	Agent   AgentInfo  `json:"agent"`
	LogTail []string   `json:"logTail"`
}

func readUptime() string {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "nepoznato"
	}
	fields := strings.Fields(string(data))
	secs, _ := strconv.ParseFloat(fields[0], 64)
	totalMin := int(secs) / 60
	days := totalMin / (60 * 24)
	hours := (totalMin / 60) % 24
	mins := totalMin % 60
	return fmt.Sprintf("%dd %dh %dm", days, hours, mins)
}

func readLoadAvg() [3]float64 {
	var out [3]float64
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return out
	}
	fields := strings.Fields(string(data))
	for i := 0; i < 3 && i < len(fields); i++ {
		out[i], _ = strconv.ParseFloat(fields[i], 64)
	}
	return out
}

func readMem() (totalMB, usedMB int) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var totalKB, availKB int
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB, _ = strconv.Atoi(fields[1])
		case "MemAvailable:":
			availKB, _ = strconv.Atoi(fields[1])
		}
	}
	return totalKB / 1024, (totalKB - availKB) / 1024
}

func readDisk(path string) (totalGB, usedGB float64) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0
	}
	totalBytes := float64(stat.Blocks) * float64(stat.Bsize)
	freeBytes := float64(stat.Bfree) * float64(stat.Bsize)
	gb := 1024.0 * 1024.0 * 1024.0
	totalGB = totalBytes / gb
	usedGB = totalGB - freeBytes/gb
	return totalGB, usedGB
}

func isZombieProc(pidStr string) bool {
	data, err := os.ReadFile(filepath.Join("/proc", pidStr, "stat"))
	if err != nil {
		return true
	}
	s := string(data)
	idx := strings.LastIndex(s, ")")
	if idx < 0 || idx+2 >= len(s) {
		return false
	}
	state := s[idx+2]
	return state == 'Z' || state == 'X'
}

func findAgentPID() int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		exe, err := os.Readlink(filepath.Join("/proc", e.Name(), "exe"))
		if err != nil {
			continue
		}
		if strings.TrimSuffix(exe, " (deleted)") == binaryPath && !isZombieProc(e.Name()) {
			return pid
		}
	}
	return 0
}

func readAgentProcInfo(pid int) (startedAt, cpuPct, memPct string) {
	out, err := exec.Command("ps", "-o", "lstart=,%cpu=,%mem=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", "", ""
	}
	fields := strings.Fields(strings.TrimSpace(string(out)))
	if len(fields) < 2 {
		return strings.TrimSpace(string(out)), "", ""
	}
	memPct = fields[len(fields)-1]
	cpuPct = fields[len(fields)-2]
	startedAt = strings.Join(fields[:len(fields)-2], " ")
	return startedAt, cpuPct, memPct
}

func tailLines(path string, n int) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return []string{fmt.Sprintf("(ne mogu čitati log: %v)", err)}
	}
	trimmed := strings.TrimRight(string(data), "\n")
	if trimmed == "" {
		return []string{"(log je prazan)"}
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

func statusHandler(w http.ResponseWriter, r *http.Request) {
	runMu.RLock()
	defer runMu.RUnlock()
	state := runstate.Read(appDir)
	if !matchRun(w, r, state) {
		return
	}
	hostname, _ := os.Hostname()
	memTotal, memUsed := readMem()
	diskTotal, diskUsed := readDisk("/")

	pid := findAgentPID()
	var agent AgentInfo
	if pid > 0 {
		started, cpu, mem := readAgentProcInfo(pid)
		agent = AgentInfo{Running: true, PID: pid, StartedAt: started, CPUPercent: cpu, MemPercent: mem}
	}

	if pid == 0 && state.Status == "RUNNING" {
		state.Status = "UNKNOWN"
	}
	resp := StatusResponse{State: state,
		Server: ServerInfo{
			Hostname: hostname, UptimeHuman: readUptime(), LoadAvg: readLoadAvg(),
			MemTotalMB: memTotal, MemUsedMB: memUsed,
			DiskTotalGB: diskTotal, DiskUsedGB: diskUsed,
		},
		Agent:   agent,
		LogTail: tailLines(logPath, 40),
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func runHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Studio posts server-to-server. Reject browser submissions from old dashboard tabs.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		http.Error(w, "Zadatke pokrenite u Studiju.", http.StatusForbidden)
		return
	}
	var body struct {
		Goal string `json:"goal"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Goal) == "" {
		http.Error(w, "nedostaje 'goal'", http.StatusBadRequest)
		return
	}

	runMu.Lock()
	defer runMu.Unlock()
	if findAgentPID() > 0 {
		http.Error(w, "agent je već aktivan — pričekaj da završi", http.StatusConflict)
		return
	}

	state := runstate.New()
	if err := state.Save(appDir); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	started := false
	defer func() {
		if !started {
			state.Status = "STARTUP_ERROR"
			_ = state.Save(appDir)
		}
	}()
	logFile, err := os.Create(logPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cmd := exec.Command(binaryPath, body.Goal)
	cmd.Env = append(os.Environ(), "STUDIO_RUN_ID="+state.ID)
	cmd.Dir = appDir
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = logFile.Close()
	started = true
	go func() {
		_ = cmd.Wait()
	}()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "pid": cmd.Process.Pid, "run_id": state.ID})
}

// studioContextHandler čita sve .skills/<ime>/SKILL.md datoteke iz radnog
// prostora agenta i vraća ih kao jedan tekstualni blok. Next.js Studio ovo
// dohvaća prije generiranja agenta i dodaje u system prompt, tako da
// generirani kod prati iste standarde kao i agent na serveru.
func studioContextHandler(w http.ResponseWriter, r *http.Request) {
	skillsDir := filepath.Join(appDir, "workspace", ".skills")
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		http.Error(w, "Ne mogu čitati skilove: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var sb strings.Builder
	sb.WriteString("Sljedeći standardi i pravila vrijede za generirani kod (iz skilova agenta na serveru):\n\n")

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		skillPath := filepath.Join(skillsDir, e.Name(), "SKILL.md")
		content, err := os.ReadFile(skillPath)
		if err != nil {
			continue
		}
		sb.WriteString(fmt.Sprintf("## Skill: %s\n%s\n\n", e.Name(), string(content)))
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"context": sb.String()})
}

// skipDir vraća true za mape koje ne treba uključiti u rezultat (ovisnosti,
// VCS metapodaci, build artefakti) — ne zanimaju nas u prikazu generiranog koda.
func skipDir(name string) bool {
	switch name {
	case "node_modules", ".git", ".next", "dist", "build", "vendor", ".skills":
		return true
	default:
		return false
	}
}

// studioFilesHandler čita sve datoteke koje je agent-orchestrator napisao u
// workspace/project (stvarna struktura projekta, README, kod, testovi) i
// vraća ih kao JSON — bez prolaska kroz flattened log, pa formatiranje i
// sadržaj ostaju neoštećeni (pravi newlineovi, uvlake itd.).
func matchRun(w http.ResponseWriter, r *http.Request, state runstate.State) bool {
	w.Header().Set("Cache-Control", "no-store")
	if id := r.URL.Query().Get("run_id"); id != "" && id != state.ID {
		http.Error(w, "Drugi zadatak je zamijenio ovaj rezultat.", http.StatusConflict)
		return false
	}
	w.Header().Set("X-Run-ID", state.ID)
	return true
}
func studioFilesHandler(w http.ResponseWriter, r *http.Request) {
	runMu.RLock()
	defer runMu.RUnlock()
	state := runstate.Read(appDir)
	if !matchRun(w, r, state) {
		return
	}
	if state.ID != "" && (!state.Ready || findAgentPID() > 0) {
		http.Error(w, "Projekt nije spreman", 409)
		return
	}
	projectDir := filepath.Join(appDir, "workspace", "project")

	type fileEntry struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	files := []fileEntry{}

	if _, statErr := os.Stat(projectDir); os.IsNotExist(statErr) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"files": files})
		return
	}

	err := filepath.Walk(projectDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skipDir(info.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil // preskoči datoteku koju ne možemo pročitati (npr. binarna)
		}
		rel, relErr := filepath.Rel(projectDir, path)
		if relErr != nil {
			rel = path
		}
		files = append(files, fileEntry{Path: rel, Content: string(content)})
		return nil
	})
	if err != nil {
		http.Error(w, "Ne mogu čitati projekt: "+err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"files": files})
}

// studioLogHandler vraća cijeli sadržaj agent.log datoteke kao JSON {"log": "..."}.
func studioLogHandler(w http.ResponseWriter, r *http.Request) {
	runMu.RLock()
	defer runMu.RUnlock()
	state := runstate.Read(appDir)
	if !matchRun(w, r, state) {
		return
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"log": ""})
			return
		}
		http.Error(w, "Ne mogu čitati log: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"log": string(data)})
}

const pageHTML = `<!DOCTYPE html>
<html lang="hr">
<head>
<meta charset="UTF-8">
<title>Agent Dashboard</title>
<style>
  body { background:#121212; color:#eee; font-family: ui-monospace, monospace; padding:20px; }
  h1 { font-size:18px; color:#e8604f; }
  .grid { display:grid; grid-template-columns: 1fr 1fr; gap:16px; margin-bottom:20px; }
  .card { background:#1c1313; border:1px solid #332121; border-radius:8px; padding:14px; }
  .card h2 { margin:0 0 8px; font-size:13px; color:#9c8988; text-transform:uppercase; }
  .status-dot { display:inline-block; width:10px; height:10px; border-radius:50%; margin-right:6px; }
  .on { background:#4caf50; } .off { background:#888; }
  pre { background:#0d0d0d; padding:10px; border-radius:6px; max-height:300px; overflow:auto; font-size:12px; white-space:pre-wrap; word-break:break-all; }
</style>
</head>
<body>
  <h1>black-entity-agent — Dashboard</h1>
  <div class="grid">
    <div class="card">
      <h2>Server</h2>
      <div id="server-info">učitavam...</div>
    </div>
    <div class="card">
      <h2>Agent</h2>
      <div id="agent-info">učitavam...</div>
    </div>
  </div>
  <div class="card" style="margin-top:16px;">
    <h2>Zadnjih 40 linija loga</h2>
    <pre id="log-tail">...</pre>
  </div>

<script>
function esc(v) {
  return String(v ?? '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}
async function refresh() {
  const res = await fetch('/api/status');
  const d = await res.json();
  document.getElementById('server-info').innerHTML =
    'Hostname: ' + esc(d.server.hostname) + '<br>' +
    'Uptime: ' + esc(d.server.uptime) + '<br>' +
    'Load: ' + d.server.loadAvg.map(x => x.toFixed(2)).join(' / ') + '<br>' +
    'RAM: ' + esc(d.server.memUsedMB) + ' / ' + esc(d.server.memTotalMB) + ' MB<br>' +
    'Disk (/): ' + d.server.diskUsedGB.toFixed(1) + ' / ' + d.server.diskTotalGB.toFixed(1) + ' GB';
  const a = d.agent;
  document.getElementById('agent-info').innerHTML = a.running
    ? '<span class="status-dot on"></span>Aktivan (PID ' + esc(a.pid) + ')<br>Pokrenut: ' + esc(a.startedAt) + '<br>CPU: ' + esc(a.cpuPercent) + '% · RAM: ' + esc(a.memPercent) + '%'
    : '<span class="status-dot off"></span>Neaktivan';
  if (d.run_id) document.getElementById('agent-info').append(' · '+d.status+' · '+d.run_id);
  document.getElementById('log-tail').textContent = d.logTail.join('\n');
}
refresh();
setInterval(refresh, 3000);
</script>
</body>
</html>`

func indexHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write([]byte(pageHTML))
}

func main() {
	http.HandleFunc("/", indexHandler)
	http.HandleFunc("/api/status", statusHandler)
	http.HandleFunc("/api/run", runHandler)
	http.HandleFunc("/api/studio-context", studioContextHandler)
	http.HandleFunc("/api/studio/files", studioFilesHandler)
	http.HandleFunc("/api/studio/log", studioLogHandler)
	addr := "127.0.0.1:8091"
	fmt.Println("Dashboard sluša na", addr, "— samo lokalno na serveru, pristupi preko SSH tunnela")
	if err := http.ListenAndServe(addr, nil); err != nil {
		fmt.Println("Greška:", err)
		os.Exit(1)
	}
}
