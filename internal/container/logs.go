//go:build linux

package container

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"sync"
	"time"
)

// maxLogBytes caps a container's log; further output is discarded after a
// marker line (the pipes are still drained so the workload never blocks).
const maxLogBytes = 32 << 20

type logLine struct {
	T time.Time `json:"t"`
	S string    `json:"s"`
	M string    `json:"m"`
}

// logFile is the monitor's writer: one JSON object per line.
type logFile struct {
	mu      sync.Mutex
	f       *os.File
	size    int64
	capped  bool
	streams []*lineWriter
}

func newLogFile(path string) (*logFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	st, _ := f.Stat()
	l := &logFile{f: f}
	if st != nil {
		l.size = st.Size()
	}
	return l, nil
}

func (l *logFile) write(stream, msg string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.capped {
		return
	}
	b, _ := json.Marshal(logLine{T: time.Now().UTC(), S: stream, M: msg})
	b = append(b, '\n')
	if l.size+int64(len(b)) > maxLogBytes {
		l.capped = true
		b, _ = json.Marshal(logLine{T: time.Now().UTC(), S: "err", M: "[ebi] log size limit reached, further output is discarded"})
		b = append(b, '\n')
	}
	n, _ := l.f.Write(b)
	l.size += int64(n)
}

func (l *logFile) system(msg string) { l.write("err", msg) }

// stream returns the writer for "out" or "err".
func (l *logFile) stream(name string) io.Writer {
	w := &lineWriter{log: l, name: name}
	l.streams = append(l.streams, w)
	return w
}

func (l *logFile) flush() {
	for _, w := range l.streams {
		w.flush()
	}
}

func (l *logFile) Close() { l.flush(); l.f.Close() }

// lineWriter splits a byte stream into lines.
type lineWriter struct {
	log  *logFile
	name string
	mu   sync.Mutex
	buf  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.log.write(w.name, string(bytes.TrimRight(w.buf[:i], "\r")))
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 64<<10 { // a very long line: emit it in pieces
		w.log.write(w.name, string(w.buf))
		w.buf = nil
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.log.write(w.name, string(w.buf))
		w.buf = nil
	}
}

const (
	defaultLogLimit = 1000
	maxLogLimit     = 5000
	tailScanBytes   = 4 << 20
)

// Logs returns a page of log entries. With offset 0 and tail > 0 it returns
// the last tail lines; otherwise it returns up to limit lines starting at the
// byte offset (use next_offset from the previous page to follow the log).
func (m *Manager) Logs(ref string, offset int64, tail, limit int) (LogPage, error) {
	cfg, err := m.Resolve(ref)
	if err != nil {
		return LogPage{}, err
	}
	if offset < 0 || tail < 0 || limit < 0 {
		return LogPage{}, errf(CodeInvalid, "offset, tail and limit must not be negative")
	}
	if limit == 0 || limit > maxLogLimit {
		limit = defaultLogLimit
	}
	if tail > maxLogLimit {
		tail = maxLogLimit
	}
	page := LogPage{Entries: []LogEntry{}, Running: m.effective(cfg.ID).Status == StatusRunning}
	f, err := os.Open(m.logPath(cfg.ID))
	if os.IsNotExist(err) {
		return page, nil
	}
	if err != nil {
		return LogPage{}, errf(CodeInternal, "%v", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return LogPage{}, errf(CodeInternal, "%v", err)
	}
	size := st.Size()
	page.Size = size
	start := offset
	if start > size {
		start = size // the log was replaced: restart at its end
	}
	if offset == 0 && tail > 0 {
		start = size - tailScanBytes
		if start < 0 {
			start = 0
		}
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return LogPage{}, errf(CodeInternal, "%v", err)
	}
	r := bufio.NewReaderSize(f, 64<<10)
	pos := start
	var entries []LogEntry
	first := true
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // EOF: an incomplete last line is left for the next page
			break
		}
		lineStart := pos
		pos += int64(len(line))
		if first && start > 0 && offset == 0 && tail > 0 && lineStart == start {
			first = false
			continue // may be the tail of a line cut by the scan window
		}
		first = false
		var ll logLine
		if json.Unmarshal(line, &ll) != nil {
			continue
		}
		entries = append(entries, LogEntry{Time: ll.T, Stream: ll.S, Message: ll.M})
		if offset > 0 || tail == 0 {
			if len(entries) >= limit {
				break
			}
		}
	}
	if offset == 0 && tail > 0 && len(entries) > tail {
		entries = entries[len(entries)-tail:]
	}
	page.Entries = entries
	page.NextOffset = pos
	return page, nil
}
