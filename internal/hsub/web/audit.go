package web

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
)

// AuditEntry is one line of the audit log: who did what, never a secret.
type AuditEntry struct {
	Time   int64  `json:"t"`
	User   string `json:"user"`
	IP     string `json:"ip"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

const auditMax = 2 << 20 // the log is cut into audit.log.1 above this size

func (w *Web) auditPath() string { return filepath.Join(w.cfg.DataDir, "audit.log") }

// audit appends a line. It never fails a request: a problem is logged.
func (w *Web) audit(user, ip, action, target, detail string) {
	e := AuditEntry{Time: w.now().Unix(), User: user, IP: ip, Action: action, Target: target, Detail: detail}
	b, _ := json.Marshal(e)
	w.auditMu.Lock()
	defer w.auditMu.Unlock()
	p := w.auditPath()
	if st, err := os.Stat(p); err == nil && st.Size() > auditMax {
		_ = os.Rename(p, p+".1")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		w.o.Log.Warn("audit log", "err", err)
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		w.o.Log.Warn("audit log", "err", err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

// readAudit returns the newest n entries, newest first.
func (w *Web) readAudit(n int) []AuditEntry {
	w.auditMu.Lock()
	defer w.auditMu.Unlock()
	var all []AuditEntry
	for _, p := range []string{w.auditPath() + ".1", w.auditPath()} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var e AuditEntry
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				all = append(all, e)
			}
		}
		f.Close()
	}
	if len(all) > n {
		all = all[len(all)-n:]
	}
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all
}

func atoiDef(s string, def int) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return def
	}
	return n
}
