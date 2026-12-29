package logger

import (
	"bufio"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/sgeraldes/claude2kiro/internal/attachments"
	"github.com/sgeraldes/claude2kiro/internal/config"
	"github.com/sgeraldes/claude2kiro/internal/logtext"
)

// LogType categorizes log entries
type LogType int

const (
	LogTypeReq LogType = iota
	LogTypeRes
	LogTypeErr
	LogTypeInf
	LogTypeCmp
	LogTypeWrn // a failure the proxy worked around
)

// maxDeltaSessions bounds the per-session delta-tracking maps so a long-lived
// server/TUI proxy doesn't retain one full request body per session forever.
const maxDeltaSessions = 256

// Preview generation thresholds
const (
	// PreviewFastModeThreshold is the body size (bytes) above which we use
	// fast string matching instead of full JSON parsing to generate previews.
	// Lowered from 50KB to 10KB to reduce CPU overhead on high-traffic scenarios.
	PreviewFastModeThreshold = 10000 // 10KB

	// PreviewVeryLargeThreshold is the body size (bytes) above which we skip
	// all preview processing and just truncate. Prevents excessive CPU usage.
	PreviewVeryLargeThreshold = 100000 // 100KB

	// PreviewSearchBufferSize is the max bytes searched for user message text
	// in large request bodies. Balances finding relevant content vs. performance.
	PreviewSearchBufferSize = 20000 // 20KB

	// PreviewMetadataReserve is chars reserved for metadata (tool count, etc)
	// when building preview text. Ensures room for "[5 tools, 10 msgs]" suffix.
	PreviewMetadataReserve = 30

	// SSEPreviewSearchLimit is the max bytes searched in SSE content for text
	// extraction. Prevents slow scanning of very large streaming responses.
	SSEPreviewSearchLimit = 10240 // 10KB

	// ToolsSectionLimit is the max bytes searched for tool names in request body.
	ToolsSectionLimit = 51200 // ~50KB
)

// String returns a short string representation of the log type
func (t LogType) String() string {
	switch t {
	case LogTypeReq:
		return "REQ"
	case LogTypeRes:
		return "RES"
	case LogTypeErr:
		return "ERR"
	case LogTypeInf:
		return "INF"
	case LogTypeCmp:
		return "CMP"
	case LogTypeWrn:
		return "WRN"
	default:
		return "???"
	}
}

// LogEntry represents a single log entry
type LogEntry struct {
	Timestamp time.Time
	Type      LogType
	Model     string        // For requests: the model being used
	Method    string        // HTTP method
	Path      string        // URL path
	Headers   string        // For requests: the logged headers, as name="value" fields
	Status    int           // HTTP status code (for responses), or parse status for requests (0=OK, 400=parse error)
	Duration  time.Duration // Request duration (for responses), or parse time (for requests)
	Preview   string        // Truncated body preview for list
	Body      string        // Full body content for detail view
	FileBody  string        // If set, written to the file instead of Body (e.g. a history-collapsed delta). Memory keeps full Body.
	SessionID string        // Short session identifier (last 8 chars of UUID)
	FullUUID  string        // Full session UUID from metadata (for --resume)
	RequestID string        // Unique request ID for correlation (6 chars)
	BodySize  int           // Original body size in bytes (for display)
	SeqNum    int           // Sequential request number for display (#01, #02) - same for matching req/res pairs
}

// EstimatedMemorySize returns an estimate of memory used by this entry in bytes
func (e LogEntry) EstimatedMemorySize() int {
	// Base struct overhead (approx 128 bytes for fields, pointers, etc.)
	size := 128
	// Add string lengths (Go strings are counted by their length)
	size += len(e.Model)
	size += len(e.Method)
	size += len(e.Path)
	size += len(e.Headers)
	size += len(e.Preview)
	size += len(e.Body)
	size += len(e.SessionID)
	size += len(e.RequestID)
	return size
}

// LogEntryMsg carries a log entry to the TUI
type LogEntryMsg struct {
	Entry LogEntry
}

// AttachmentCounter tracks attachment counts for filename generation
type AttachmentCounter struct {
	mu      sync.Mutex
	counter int
}

// Color definitions for log formatting
var (
	colorReq     = lipgloss.Color("#7D56F4") // Purple
	colorRes     = lipgloss.Color("#04B575") // Green
	colorErr     = lipgloss.Color("#FF5555") // Red
	colorInf     = lipgloss.Color("#626262") // Gray
	colorCmp     = lipgloss.Color("#FFB86C") // Orange (for comparison mode)
	colorTime    = lipgloss.Color("#626262") // Gray
	colorPreview = lipgloss.Color("#A0A0A0") // Light gray
)

// Format returns a single-line formatted log entry
func (e LogEntry) Format(maxWidth int) string {
	timestamp := e.Timestamp.Format("15:04:05")

	// Style the type badge based on log type
	var typeStyle lipgloss.Style
	switch e.Type {
	case LogTypeReq:
		typeStyle = lipgloss.NewStyle().Bold(true).Foreground(colorReq)
	case LogTypeRes:
		typeStyle = lipgloss.NewStyle().Bold(true).Foreground(colorRes)
	case LogTypeErr, LogTypeWrn:
		typeStyle = lipgloss.NewStyle().Bold(true).Foreground(colorErr)
	case LogTypeCmp:
		typeStyle = lipgloss.NewStyle().Bold(true).Foreground(colorCmp)
	default:
		typeStyle = lipgloss.NewStyle().Bold(true).Foreground(colorInf)
	}

	timeStyle := lipgloss.NewStyle().Foreground(colorTime)
	previewStyle := lipgloss.NewStyle().Foreground(colorPreview)

	// Build session/request ID prefix for requests, responses, and comparisons
	var idPrefix string
	if (e.Type == LogTypeReq || e.Type == LogTypeRes || e.Type == LogTypeCmp) && (e.SessionID != "" || e.RequestID != "") {
		idStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))
		if e.SessionID != "" && e.RequestID != "" {
			idPrefix = idStyle.Render(fmt.Sprintf("[%s:%s] ", logtext.Quote(e.SessionID, loggedNameLimit), e.RequestID))
		} else if e.RequestID != "" {
			idPrefix = idStyle.Render(fmt.Sprintf("[%s] ", e.RequestID))
		}
	}

	// Build the details section based on type
	var details string
	e.Preview = logtext.Text(e.Preview)
	switch e.Type {
	case LogTypeReq:
		details = fmt.Sprintf("%s%s %s %s", idPrefix, logtext.Quote(e.Model, 20), e.Method, logtext.Text(e.Path))
	case LogTypeRes:
		details = fmt.Sprintf("%s%d %s (%v)", idPrefix, e.Status, e.Path, e.Duration.Round(time.Millisecond))
	case LogTypeCmp:
		details = idPrefix + e.Preview
	case LogTypeErr:
		details = e.Preview
	default:
		details = e.Preview
	}

	// Calculate available width for preview
	// Format: [HH:MM:SS] [TYP] details | preview
	baseLen := len(timestamp) + 3 + 5 + len(details) + 3 // brackets, spaces, pipe
	previewWidth := max(maxWidth-baseLen, 10)

	preview := truncate(e.Preview, previewWidth)

	// Show preview for requests and responses with body content
	if (e.Type == LogTypeReq || e.Type == LogTypeRes) && preview != "" {
		return fmt.Sprintf("%s %s %s | %s",
			timeStyle.Render("["+timestamp+"]"),
			typeStyle.Render("["+e.Type.String()+"]"),
			details,
			previewStyle.Render(preview),
		)
	}

	return fmt.Sprintf("%s %s %s",
		timeStyle.Render("["+timestamp+"]"),
		typeStyle.Render("["+e.Type.String()+"]"),
		details,
	)
}

// loggedNameLimit bounds, in bytes, a model or a session in a line of the file.
const loggedNameLimit = 300

// FormatPlain returns a plain text formatted log entry (for file logging). The
// client chooses the session and the model, so they are quoted: nothing in them
// can start another line or pass for another field.
func (e LogEntry) FormatPlain() string {
	timestamp := e.Timestamp.Format("2006-01-02 15:04:05.000")

	// Build ID prefix for requests, responses, and comparisons
	var idPrefix string
	if (e.Type == LogTypeReq || e.Type == LogTypeRes || e.Type == LogTypeCmp) && (e.SessionID != "" || e.RequestID != "") {
		if e.SessionID != "" && e.RequestID != "" {
			idPrefix = fmt.Sprintf("[%s:%s] ", logtext.Field(e.SessionID, loggedNameLimit), e.RequestID)
		} else if e.RequestID != "" {
			idPrefix = fmt.Sprintf("[%s] ", e.RequestID)
		}
	}

	var details string
	switch e.Type {
	case LogTypeReq:
		details = fmt.Sprintf("%s%s %s %s", idPrefix, logtext.Field(e.Model, loggedNameLimit), e.Method, e.Path)
		if e.Headers != "" {
			details += " " + e.Headers
		}
	case LogTypeRes:
		details = fmt.Sprintf("%s%d %s (%v)", idPrefix, e.Status, e.Path, e.Duration.Round(time.Millisecond))
	case LogTypeCmp:
		details = idPrefix + e.Preview
	default:
		details = e.Preview
	}

	// Include body content for REQ and RES entries (use Body for full content, fallback to Preview)
	content := e.Body
	if content == "" {
		content = e.Preview
	}
	if (e.Type == LogTypeReq || e.Type == LogTypeRes) && content != "" {
		cfg := config.Get()
		// FileContentLen = 0 means unlimited
		if cfg.Logging.FileContentLen > 0 {
			content = truncate(content, cfg.Logging.FileContentLen)
		}
		if e.Type == LogTypeRes {
			content = responseForFile(content)
		}
		// Include original body size as @size:N metadata before the body
		// This preserves the original size even when body is truncated
		sizeMarker := ""
		if e.BodySize > 0 {
			sizeMarker = fmt.Sprintf("@size:%d@", e.BodySize)
		}
		return fmt.Sprintf("[%s] [%s] %s | %s%s", timestamp, e.Type.String(), details, sizeMarker, content)
	}

	return fmt.Sprintf("[%s] [%s] %s", timestamp, e.Type.String(), details)
}

// entryStart matches a line break followed by what starts an entry.
var entryStart = regexp.MustCompile(`\n(\[\d{4}-)`)

// responseForFile keeps a line of an answer from passing for another entry: the
// client can ask the model for one. A request body needs none of this, because
// it is valid JSON, with its control characters escaped.
func responseForFile(content string) string {
	return entryStart.ReplaceAllString(logtext.Text(content), "\n $1")
}

// truncate shortens a string to maxLen characters
func truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

// Logger manages log entries with a ring buffer
type Logger struct {
	entries           []LogEntry
	maxEntries        int
	mu                sync.RWMutex
	program           *tea.Program
	fileWriter        *os.File
	filePath          string
	logDir            string            // directory holding log files, for intra-day rotation
	fileDate          string            // "2006-01-02" of the active file, to roll over at midnight
	fileBytes         int64             // running size of the active file, to trigger rotation without stat-per-write
	maintWG           sync.WaitGroup    // tracks background compress/prune goroutines so DisableFileLogging can wait for them
	requestCount      uint64            // Counter for generating unique request IDs
	seqNumMap         map[string]int    // Maps session ID to current sequential number
	lastReqBody       map[string]string // Last request body per session, for delta logging
	lastReqID         map[string]string // Last request ID per session, referenced by deltas
	deltaSessOrder    []string          // Session insertion order, to bound the delta maps (oldest evicted first)
	attachmentCounter AttachmentCounter
	attachmentStore   *attachments.Store // Store for deduplicating attachments
}

// NewLogger creates a new logger with a maximum number of entries
func NewLogger(maxEntries int) *Logger {
	return &Logger{
		entries:     make([]LogEntry, 0, maxEntries),
		maxEntries:  maxEntries,
		seqNumMap:   make(map[string]int),
		lastReqBody: make(map[string]string),
		lastReqID:   make(map[string]string),
	}
}

// SetProgram sets the Bubble Tea program for sending messages
func (l *Logger) SetProgram(p *tea.Program) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.program = p
}

// SetAttachmentStore sets the attachment store for deduplication
func (l *Logger) SetAttachmentStore(store *attachments.Store) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.attachmentStore = store
}

// GetProgram returns the Bubble Tea program reference
func (l *Logger) GetProgram() *tea.Program {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.program
}

// DeduplicateBody processes a body string and replaces base64 attachments with references
// This can be called from main.go to deduplicate request bodies before logging
func (l *Logger) DeduplicateBody(body string) string {
	l.mu.RLock()
	store := l.attachmentStore
	l.mu.RUnlock()

	if store == nil {
		return body // No store configured, return as-is
	}

	// Use extractAndSaveAttachments logic with current timestamp
	processed, err := l.extractAndSaveAttachments(body, time.Now())
	if err != nil {
		return body // On error, return original
	}
	return processed
}

// EnableFileLogging enables writing logs to a file
func (l *Logger) EnableFileLogging(logDir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Create log directory if it doesn't exist
	if err := os.MkdirAll(logDir, 0755); err != nil {
		return fmt.Errorf("failed to create log directory: %w", err)
	}

	// Create log file with date-based name
	today := time.Now().Format("2006-01-02")
	filename := today + ".log"
	l.filePath = filepath.Join(logDir, filename)

	file, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open log file: %w", err)
	}

	l.fileWriter = file
	l.logDir = logDir
	l.fileDate = today
	// Seed the running size from the existing file so a restart mid-day still
	// rotates at the right threshold rather than letting it grow another cap.
	l.fileBytes = 0
	if info, err := file.Stat(); err == nil {
		l.fileBytes = info.Size()
	}

	// Best-effort housekeeping: compress old day-files and enforce retention/size
	// caps. Runs once at startup; failures here never block logging.
	maintainLogDir(logDir, l.filePath)
	return nil
}

// maybeRollDateLocked switches the active file to today's date-named log when
// the calendar day changes, so a proxy left running across midnight starts a
// fresh day-file instead of appending to yesterday's indefinitely (which broke
// per-day retention and made "today's log" grow forever). Caller must hold l.mu.
func (l *Logger) maybeRollDateLocked() {
	if l.fileWriter == nil || l.logDir == "" {
		return
	}
	today := time.Now().Format("2006-01-02")
	if today == l.fileDate {
		return
	}
	newPath := filepath.Join(l.logDir, today+".log")
	f, err := os.OpenFile(newPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return // keep writing to the current file rather than lose logging
	}
	l.fileWriter.Close()
	l.fileWriter = f
	l.filePath = newPath
	l.fileDate = today
	l.fileBytes = 0
	if info, serr := f.Stat(); serr == nil {
		l.fileBytes = info.Size()
	}
	// Compress+prune the day we just rolled off, off the hot path.
	l.maintWG.Add(1)
	go func(dir, path string) { defer l.maintWG.Done(); maintainLogDir(dir, path) }(l.logDir, l.filePath)
}

// maybeRotateLocked rolls the active log file to a timestamped sibling once it
// exceeds MaxLogSizeMB, then compresses+prunes off the hot path. Without this a
// single busy day grows one file without bound: enforceSizeCap runs only at
// startup and never touches the active file, so the size cap is otherwise
// meaningless intra-day. Caller must hold l.mu.
func (l *Logger) maybeRotateLocked() {
	if l.fileWriter == nil || l.logDir == "" {
		return
	}
	capMB := config.Get().Logging.MaxLogSizeMB
	if capMB <= 0 { // 0 = unlimited: never rotate by size
		return
	}
	// Rotate the active file at half the total budget, leaving the other half
	// for compressed rotated history so the directory total stays under the cap.
	if l.fileBytes < int64(capMB)*1024*1024/2 {
		return
	}

	l.fileWriter.Close()
	rotated := strings.TrimSuffix(l.filePath, ".log") + "." + time.Now().Format("150405.000") + ".log"
	if err := os.Rename(l.filePath, rotated); err != nil {
		// Rename can fail if a reader holds the file open (Windows). Reopen the
		// same file and try again on the next write rather than losing logging.
		if f, ferr := os.OpenFile(l.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); ferr == nil {
			l.fileWriter = f
		} else {
			l.fileWriter = nil
		}
		return
	}
	f, err := os.OpenFile(l.filePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		l.fileWriter = nil
		return
	}
	l.fileWriter = f
	l.fileBytes = 0
	// Compress the rotated file and enforce the total-size cap without blocking
	// logging. maintainLogDir skips the (fresh) active file, so this is safe.
	l.maintWG.Add(1)
	go func(dir, path string) { defer l.maintWG.Done(); maintainLogDir(dir, path) }(l.logDir, l.filePath)
}

// maintainLogDir performs startup housekeeping on the log directory:
//  1. gzip any non-current .log file to .log.gz (CompressRotated),
//  2. delete files older than FileRetention,
//  3. delete oldest files until total size is under MaxLogSizeMB.
//
// activePath is today's open log file, which is never compressed or deleted.
// All operations are best-effort; errors are ignored so logging is never
// disrupted by housekeeping.
func maintainLogDir(logDir, activePath string) {
	cfg := config.Get().Logging
	active := filepath.Base(activePath)

	// 1. Compress rotated (non-active) plain .log files.
	if cfg.CompressRotated {
		if entries, err := os.ReadDir(logDir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if e.IsDir() || name == active || !strings.HasSuffix(name, ".log") {
					continue
				}
				gzipFile(filepath.Join(logDir, name))
			}
		}
	}

	// 2. Retention by age (FileRetention like "7d"/"30d"/"90d"; "unlimited" skips).
	if days := parseRetentionDays(cfg.FileRetention); days > 0 {
		cutoff := time.Now().AddDate(0, 0, -days)
		if entries, err := os.ReadDir(logDir); err == nil {
			for _, e := range entries {
				if e.IsDir() || e.Name() == active || !isLogFile(e.Name()) {
					continue
				}
				if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
					os.Remove(filepath.Join(logDir, e.Name()))
				}
			}
		}
	}

	// 3. Total-size cap (MaxLogSizeMB; 0 = unlimited): delete oldest first.
	if cfg.MaxLogSizeMB > 0 {
		enforceSizeCap(logDir, active, int64(cfg.MaxLogSizeMB)*1024*1024)
	}
}

// gzipFile compresses src to src+".gz" and removes the original on success.
func gzipFile(src string) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()

	dst := src + ".gz"
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	gw := gzip.NewWriter(out)
	if _, err := io.Copy(gw, in); err != nil {
		gw.Close()
		out.Close()
		os.Remove(dst)
		return
	}
	if err := gw.Close(); err != nil {
		out.Close()
		os.Remove(dst)
		return
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return
	}
	in.Close()
	os.Remove(src)
}

// enforceSizeCap deletes the oldest log files (by mod time) until the total
// size of all log files in dir is at or below maxBytes. The active file is
// never deleted (but counts toward the total).
func enforceSizeCap(dir, active string, maxBytes int64) {
	type logFile struct {
		path    string
		size    int64
		modTime time.Time
		active  bool
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []logFile
	var total int64
	for _, e := range entries {
		if e.IsDir() || !isLogFile(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		total += info.Size()
		files = append(files, logFile{
			path:    filepath.Join(dir, e.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
			active:  e.Name() == active,
		})
	}
	if total <= maxBytes {
		return
	}
	// Oldest first.
	sort.Slice(files, func(i, j int) bool { return files[i].modTime.Before(files[j].modTime) })
	for _, f := range files {
		if total <= maxBytes {
			break
		}
		if f.active {
			continue // never delete the file we're writing to
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}

// isLogFile reports whether name is one of our log files (.log or .log.gz).
func isLogFile(name string) bool {
	return strings.HasSuffix(name, ".log") || strings.HasSuffix(name, ".log.gz")
}

// gzipReadCloser bundles the gzip reader with the underlying file so both are
// closed together.
type gzipReadCloser struct {
	gz   *gzip.Reader
	file *os.File
}

func (g *gzipReadCloser) Read(p []byte) (int, error) { return g.gz.Read(p) }
func (g *gzipReadCloser) Close() error {
	err := g.gz.Close()
	if ferr := g.file.Close(); err == nil {
		err = ferr
	}
	return err
}

// openLogForRead opens a log file for reading, transparently handling the
// compressed variant: it tries filePath as-is, and if that's missing (and the
// path isn't already .gz) falls back to filePath+".gz", decompressing on the
// fly. The returned ReadCloser must be closed by the caller.
func openLogForRead(filePath string) (io.ReadCloser, error) {
	if strings.HasSuffix(filePath, ".gz") {
		return openGzip(filePath)
	}
	if f, err := os.Open(filePath); err == nil {
		return f, nil
	}
	// Plain file missing — try the compressed sibling.
	if rc, err := openGzip(filePath + ".gz"); err == nil {
		return rc, nil
	}
	// Return the original (plain) open error for a faithful "not found".
	return os.Open(filePath)
}

func openGzip(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return &gzipReadCloser{gz: gz, file: f}, nil
}

// parseRetentionDays converts a FileRetention setting ("7d", "30d", "90d",
// "unlimited", or a bare number of days) to a day count. Returns 0 for
// unlimited/unparseable (meaning "no age-based pruning").
func parseRetentionDays(s string) int {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || s == "unlimited" || s == "0" {
		return 0
	}
	s = strings.TrimSuffix(s, "d")
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// DisableFileLogging closes the log file
func (l *Logger) DisableFileLogging() {
	l.mu.Lock()
	if l.fileWriter != nil {
		l.fileWriter.Close()
		l.fileWriter = nil
	}
	l.mu.Unlock()

	// Wait for any in-flight background compress/prune goroutines so they can't
	// write after the file is closed or race a test's temp-dir cleanup.
	l.maintWG.Wait()
}

// Log adds a new log entry
func (l *Logger) Log(entry LogEntry) {
	// The preview has text of the client and of the model, already decoded
	entry.Preview = logtext.Text(entry.Preview)

	l.mu.Lock()

	// Store original body size BEFORE any truncation
	originalBodySize := len(entry.Body)
	if originalBodySize > 0 {
		entry.BodySize = originalBodySize
	}

	cfg := config.Get()

	// Process attachments based on mode
	bodyForFile := entry.Body
	bodyForMemory := entry.Body

	switch cfg.Logging.AttachmentMode {
	case "full":
		// Mode 1: Full base64 in both file and memory (default, large files)
		// No processing needed - use original body for everything
		bodyForFile = entry.Body
		bodyForMemory = entry.Body

	case "placeholder":
		// Mode 2: Replace base64 with placeholders everywhere (small files, lose data)
		if cfg.Logging.MaxBodySizeKB > 0 {
			processed := replaceBase64WithPlaceholders(entry.Body, cfg.Logging.MaxBodySizeKB)
			bodyForFile = processed
			bodyForMemory = processed
		}

	case "separate":
		// Mode 3: Save attachments to separate files, use references in logs
		processed, err := l.extractAndSaveAttachments(entry.Body, entry.Timestamp)
		if err != nil {
			// Log error but continue with original body
			bodyForFile = entry.Body
			bodyForMemory = entry.Body
		} else {
			bodyForFile = processed
			bodyForMemory = processed
		}

	default:
		// Unknown mode - default to placeholder behavior
		if cfg.Logging.MaxBodySizeKB > 0 {
			processed := replaceBase64WithPlaceholders(entry.Body, cfg.Logging.MaxBodySizeKB)
			bodyForFile = processed
			bodyForMemory = processed
		}
	}

	// Create a copy of entry for file logging with processed body.
	// A FileBody override (e.g. a history-collapsed request delta) takes
	// precedence — it already excludes the bulky re-sent content, so it is
	// written verbatim rather than re-running attachment processing on it.
	fileEntry := entry
	if entry.FileBody != "" {
		fileEntry.Body = entry.FileBody
	} else {
		fileEntry.Body = bodyForFile
	}

	// Write to file with processed body. Roll to a new day-file if the date
	// changed, then track size for intra-day rotation.
	if l.fileWriter != nil {
		l.maybeRollDateLocked()
		n, _ := l.fileWriter.WriteString(fileEntry.FormatPlain() + "\n")
		l.fileBytes += int64(n)
		l.maybeRotateLocked()
	}

	// Update entry for memory storage
	entry.Body = bodyForMemory

	// Ring buffer: remove oldest if at capacity
	if len(l.entries) >= l.maxEntries {
		l.entries = l.entries[1:]
	}
	l.entries = append(l.entries, entry)

	// Get program reference while holding lock
	program := l.program

	l.mu.Unlock()

	// Send to TUI (outside lock to avoid deadlock)
	if program != nil {
		program.Send(LogEntryMsg{Entry: entry})
	}
}

// sanitizePreview creates a single-line preview from text
func sanitizePreview(text string, maxLen int) string {
	// Replace newlines and tabs with single space
	preview := strings.ReplaceAll(text, "\n", " ")
	preview = strings.ReplaceAll(preview, "\r", " ")
	preview = strings.ReplaceAll(preview, "\t", " ")
	// Collapse multiple spaces
	for strings.Contains(preview, "  ") {
		preview = strings.ReplaceAll(preview, "  ", " ")
	}
	preview = strings.TrimSpace(preview)
	// Truncate
	if len(preview) > maxLen {
		preview = logtext.Cut(preview, maxLen-3) + "..."
	}
	return preview
}

// generateRequestPreview creates a meaningful preview for API request bodies
// Instead of showing raw JSON, it extracts key info: model, tools count, messages
func generateRequestPreview(body string, maxLen int) string {
	// For very large bodies, use fast string extraction instead of JSON parsing
	if len(body) > PreviewFastModeThreshold {
		return generateRequestPreviewFast(body, maxLen)
	}

	// Try to parse as JSON
	var req map[string]any
	if err := json.Unmarshal([]byte(body), &req); err != nil {
		// Not valid JSON, fall back to sanitizePreview
		return sanitizePreview(body, maxLen)
	}

	var parts []string

	// Extract last user message text (most relevant info)
	if messages, ok := req["messages"].([]any); ok && len(messages) > 0 {
		// Find last user message
		for i := len(messages) - 1; i >= 0; i-- {
			if msg, ok := messages[i].(map[string]any); ok {
				if role, _ := msg["role"].(string); role == "user" {
					content := extractUserMessageText(msg["content"])
					if content != "" {
						// Truncate but leave room for metadata
						maxText := maxLen - PreviewMetadataReserve // Reserve space for tool/msg count
						if len(content) > maxText {
							content = logtext.Cut(content, maxText-3) + "..."
						}
						parts = append(parts, content)
						break
					}
				}
			}
		}
	}

	// Add metadata summary
	var meta []string
	if tools, ok := req["tools"].([]any); ok && len(tools) > 0 {
		meta = append(meta, fmt.Sprintf("%d tools", len(tools)))
	}
	if messages, ok := req["messages"].([]any); ok {
		meta = append(meta, fmt.Sprintf("%d msgs", len(messages)))
	}

	if len(meta) > 0 {
		parts = append(parts, "["+strings.Join(meta, ", ")+"]")
	}

	if len(parts) == 0 {
		return sanitizePreview(body, maxLen)
	}

	preview := strings.Join(parts, " ")
	if len(preview) > maxLen {
		preview = logtext.Cut(preview, maxLen-3) + "..."
	}
	return preview
}

// generateRequestPreviewFast creates a preview using fast string matching (no JSON parsing)
// Used for large request bodies to avoid slow JSON parsing
func generateRequestPreviewFast(body string, maxLen int) string {
	// Count tools by looking for "name": patterns in tools array section
	toolCount := 0
	if toolsIdx := strings.Index(body, `"tools":`); toolsIdx != -1 {
		// Count occurrences of "name": in the next 50KB (tools section)
		toolsSection := body[toolsIdx:]
		if len(toolsSection) > ToolsSectionLimit {
			toolsSection = toolsSection[:ToolsSectionLimit]
		}
		toolCount = strings.Count(toolsSection, `"name":`)
	}

	// Count messages
	msgCount := strings.Count(body, `"role":`)

	// Try to find last user message text (search from end, limited)
	var userText string
	searchEnd := len(body)
	if searchEnd > PreviewSearchBufferSize {
		// Search last 20KB for user message
		searchStart := searchEnd - PreviewSearchBufferSize
		lastSection := body[searchStart:]
		// Find last "role":"user"
		lastUserIdx := strings.LastIndex(lastSection, `"role":"user"`)
		if lastUserIdx != -1 {
			// Look for "text":" after it
			afterUser := lastSection[lastUserIdx:]
			if textIdx := strings.Index(afterUser, `"text":"`); textIdx != -1 {
				startPos := textIdx + 8
				endPos := startPos
				for endPos < len(afterUser) && endPos < startPos+500 {
					if afterUser[endPos] == '"' && afterUser[endPos-1] != '\\' {
						break
					}
					endPos++
				}
				if endPos > startPos {
					userText = afterUser[startPos:endPos]
					userText = strings.ReplaceAll(userText, `\n`, " ")
					userText = strings.ReplaceAll(userText, `\"`, `"`)
				}
			}
		}
	}

	var parts []string
	if userText != "" {
		maxText := maxLen - PreviewMetadataReserve
		if len(userText) > maxText {
			userText = logtext.Cut(userText, maxText-3) + "..."
		}
		parts = append(parts, userText)
	}

	var meta []string
	if toolCount > 0 {
		meta = append(meta, fmt.Sprintf("%d tools", toolCount))
	}
	if msgCount > 0 {
		meta = append(meta, fmt.Sprintf("%d msgs", msgCount/2)) // Divide by 2 since we count both user and assistant
	}
	if len(meta) > 0 {
		parts = append(parts, "["+strings.Join(meta, ", ")+"]")
	}

	if len(parts) == 0 {
		return sanitizePreview(body[:min(len(body), maxLen*2)], maxLen)
	}

	preview := strings.Join(parts, " ")
	if len(preview) > maxLen {
		preview = logtext.Cut(preview, maxLen-3) + "..."
	}
	return preview
}

// extractSSETextPreview extracts text content from SSE using fast string matching (no JSON parsing)
func extractSSETextPreview(content string, maxLen int) string {
	// Limit search to first 10KB for performance
	searchContent := content
	if len(searchContent) > SSEPreviewSearchLimit {
		searchContent = searchContent[:SSEPreviewSearchLimit]
	}

	var result strings.Builder
	// Look for "text":" patterns which indicate text deltas in SSE
	searchIdx := 0
	for result.Len() < maxLen*2 { // Gather enough for truncation
		idx := strings.Index(searchContent[searchIdx:], `"text":"`)
		if idx == -1 {
			break
		}
		startPos := searchIdx + idx + 8 // Skip past "text":"
		// Find the closing quote (handle escaped quotes)
		endPos := startPos
		for endPos < len(searchContent) {
			if searchContent[endPos] == '"' && (endPos == startPos || searchContent[endPos-1] != '\\') {
				break
			}
			endPos++
		}
		if endPos > startPos && endPos <= len(searchContent) {
			text := searchContent[startPos:endPos]
			// Unescape common JSON escapes
			text = strings.ReplaceAll(text, `\\n`, " ")
			text = strings.ReplaceAll(text, `\n`, " ")
			text = strings.ReplaceAll(text, `\"`, `"`)
			text = strings.ReplaceAll(text, `\\`, `\`)
			result.WriteString(text)
		}
		searchIdx = endPos + 1
		if searchIdx >= len(searchContent) {
			break
		}
	}

	if result.Len() == 0 {
		return "[no text content]"
	}

	preview := result.String()
	// Clean up whitespace
	preview = strings.ReplaceAll(preview, "\n", " ")
	preview = strings.ReplaceAll(preview, "\r", " ")
	for strings.Contains(preview, "  ") {
		preview = strings.ReplaceAll(preview, "  ", " ")
	}
	preview = strings.TrimSpace(preview)

	if len(preview) > maxLen {
		preview = logtext.Cut(preview, maxLen-3) + "..."
	}
	return preview
}

// extractUserMessageText extracts text from a message content field
func extractUserMessageText(content any) string {
	switch c := content.(type) {
	case string:
		// Simple string content - clean up newlines
		text := strings.ReplaceAll(c, "\n", " ")
		text = strings.ReplaceAll(text, "\r", " ")
		for strings.Contains(text, "  ") {
			text = strings.ReplaceAll(text, "  ", " ")
		}
		return strings.TrimSpace(text)
	case []any:
		// Array of content blocks - find first text block
		for _, block := range c {
			if blockMap, ok := block.(map[string]any); ok {
				if blockType, _ := blockMap["type"].(string); blockType == "text" {
					if text, ok := blockMap["text"].(string); ok {
						text = strings.ReplaceAll(text, "\n", " ")
						text = strings.ReplaceAll(text, "\r", " ")
						for strings.Contains(text, "  ") {
							text = strings.ReplaceAll(text, "  ", " ")
						}
						return strings.TrimSpace(text)
					}
				}
			}
		}
	}
	return ""
}

// Base64 patterns to detect in JSON content
var (
	// Matches base64 in JSON fields like "data": "base64...", "bytes": "base64...", "content": "base64..."
	// Captures: field name, quote char, base64 content
	// Requires at least 100 chars and must contain typical base64 variety (not just one repeated char)
	base64FieldPattern = regexp.MustCompile(`("(?:data|bytes|content|image|file|attachment|b64|base64)"\s*:\s*")([A-Za-z0-9+/]{100,}={0,2})(")`)

	// Common media type patterns in JSON (e.g., "type": "image/png", "media_type": "application/pdf")
	mediaTypePattern = regexp.MustCompile(`"(?:type|media_type|content_type|mime_type)"\s*:\s*"([^"]+)"`)
)

// extractAndSaveAttachments extracts base64 attachments from body and saves them to separate files
// Returns the body with base64 replaced by file references
func (l *Logger) extractAndSaveAttachments(body string, timestamp time.Time) (string, error) {
	const minBase64Size = 1024 // 1KB - only extract attachments larger than this

	// If no attachment store is configured, fall back to old behavior
	if l.attachmentStore == nil {
		return l.extractAndSaveAttachmentsLegacy(body, timestamp)
	}

	// Extract media types from the JSON for context
	mediaTypes := make(map[int]string) // position -> media type
	for _, match := range mediaTypePattern.FindAllStringSubmatchIndex(body, -1) {
		if len(match) >= 4 {
			pos := match[0]
			mediaType := body[match[2]:match[3]]
			mediaTypes[pos] = mediaType
		}
	}

	// Find the closest media type before a given position
	findMediaType := func(pos int) string {
		bestPos := -1
		bestType := ""
		for mPos, mType := range mediaTypes {
			// Look for media type within 500 chars before the base64
			if mPos < pos && pos-mPos < 500 && mPos > bestPos {
				bestPos = mPos
				bestType = mType
			}
		}
		return bestType
	}

	// Replace base64 fields with attachment references
	result := base64FieldPattern.ReplaceAllStringFunc(body, func(match string) string {
		// Extract the parts
		parts := base64FieldPattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match // Shouldn't happen, but be safe
		}

		fieldPrefix := parts[1] // e.g., "data": "
		base64Content := parts[2]
		fieldSuffix := parts[3] // closing "

		// Only process if larger than minBase64Size
		if len(base64Content) < minBase64Size {
			return match
		}

		// Try to determine media type
		mediaType := "binary"
		matchPos := strings.Index(body, match)
		if matchPos >= 0 {
			if nearbyType := findMediaType(matchPos); nearbyType != "" {
				mediaType = nearbyType
			}
		}

		// Try to decode a sample to verify it's valid base64
		sampleSize := min(len(base64Content), 100)
		if _, err := base64.StdEncoding.DecodeString(base64Content[:sampleSize]); err != nil {
			// Not valid base64, keep original
			return match
		}

		// Decode the full base64 content
		decodedData, err := base64.StdEncoding.DecodeString(base64Content)
		if err != nil {
			// Failed to decode, keep original
			return match
		}

		// Save to attachment store (with automatic deduplication)
		hash, _, err := l.attachmentStore.Save(decodedData, mediaType)
		if err != nil {
			// Failed to save, keep original
			return match
		}

		// Create attachment reference: @attachment:sha256:{first12}:{size}:{mediaType}
		sizeStr := config.FormatBytes(int64(len(decodedData)))
		hashPrefix := hash[:12] // Use first 12 chars of hash
		reference := fmt.Sprintf("@attachment:sha256:%s:%s:%s", hashPrefix, sizeStr, mediaType)

		return fieldPrefix + reference + fieldSuffix
	})

	return result, nil
}

// extractAndSaveAttachmentsLegacy is the old implementation for backward compatibility
func (l *Logger) extractAndSaveAttachmentsLegacy(body string, timestamp time.Time) (string, error) {
	const minBase64Size = 1024 // 1KB - only extract attachments larger than this

	// Get home directory for attachment storage
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return body, err
	}

	// Create attachments directory: ~/.claude2kiro/attachments/YYYY-MM-DD/
	dateDir := timestamp.Format("2006-01-02")
	attachmentDir := filepath.Join(homeDir, ".claude2kiro", "attachments", dateDir)
	if err := os.MkdirAll(attachmentDir, 0755); err != nil {
		return body, err
	}

	// Extract media types from the JSON for context
	mediaTypes := make(map[int]string) // position -> media type
	for _, match := range mediaTypePattern.FindAllStringSubmatchIndex(body, -1) {
		if len(match) >= 4 {
			pos := match[0]
			mediaType := body[match[2]:match[3]]
			mediaTypes[pos] = mediaType
		}
	}

	// Find the closest media type before a given position
	findMediaType := func(pos int) string {
		bestPos := -1
		bestType := ""
		for mPos, mType := range mediaTypes {
			// Look for media type within 500 chars before the base64
			if mPos < pos && pos-mPos < 500 && mPos > bestPos {
				bestPos = mPos
				bestType = mType
			}
		}
		return bestType
	}

	// Replace base64 fields with file references
	result := base64FieldPattern.ReplaceAllStringFunc(body, func(match string) string {
		// Extract the parts
		parts := base64FieldPattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match // Shouldn't happen, but be safe
		}

		fieldPrefix := parts[1] // e.g., "data": "
		base64Content := parts[2]
		fieldSuffix := parts[3] // closing "

		// Only process if larger than minBase64Size
		if len(base64Content) < minBase64Size {
			return match
		}

		// Try to determine media type
		mediaType := "binary"
		matchPos := strings.Index(body, match)
		if matchPos >= 0 {
			if nearbyType := findMediaType(matchPos); nearbyType != "" {
				mediaType = nearbyType
			}
		}

		// Try to decode a sample to verify it's valid base64
		sampleSize := min(len(base64Content), 100)
		if _, err := base64.StdEncoding.DecodeString(base64Content[:sampleSize]); err != nil {
			// Not valid base64, keep original
			return match
		}

		// Decode the full base64 content
		decodedData, err := base64.StdEncoding.DecodeString(base64Content)
		if err != nil {
			// Failed to decode, keep original
			return match
		}

		// Determine file extension from media type
		ext := getFileExtension(mediaType)

		// Generate unique filename using counter
		l.attachmentCounter.mu.Lock()
		l.attachmentCounter.counter++
		fileNum := l.attachmentCounter.counter
		l.attachmentCounter.mu.Unlock()

		// Create filename: img_001.png, doc_002.pdf, etc.
		prefix := getFilePrefix(mediaType)
		filename := fmt.Sprintf("%s_%03d%s", prefix, fileNum, ext)
		filePath := filepath.Join(attachmentDir, filename)

		// Save the decoded data to file
		if err := os.WriteFile(filePath, decodedData, 0644); err != nil {
			// Failed to save, keep original
			return match
		}

		// Create relative path for reference: attachments/2026-01-02/img_001.png
		relativePath := filepath.Join("attachments", dateDir, filename)

		// Create file reference
		sizeStr := config.FormatBytes(int64(len(decodedData)))
		reference := fmt.Sprintf("[ATTACHMENT: %s %s]", relativePath, sizeStr)

		return fieldPrefix + reference + fieldSuffix
	})

	return result, nil
}

// getFileExtension returns the file extension for a media type
func getFileExtension(mediaType string) string {
	switch {
	case strings.HasPrefix(mediaType, "image/png"):
		return ".png"
	case strings.HasPrefix(mediaType, "image/jpeg"), strings.HasPrefix(mediaType, "image/jpg"):
		return ".jpg"
	case strings.HasPrefix(mediaType, "image/gif"):
		return ".gif"
	case strings.HasPrefix(mediaType, "image/webp"):
		return ".webp"
	case strings.HasPrefix(mediaType, "image/"):
		return ".img"
	case strings.HasPrefix(mediaType, "application/pdf"):
		return ".pdf"
	case strings.HasPrefix(mediaType, "video/mp4"):
		return ".mp4"
	case strings.HasPrefix(mediaType, "video/webm"):
		return ".webm"
	case strings.HasPrefix(mediaType, "video/"):
		return ".vid"
	case strings.HasPrefix(mediaType, "audio/mp3"):
		return ".mp3"
	case strings.HasPrefix(mediaType, "audio/wav"):
		return ".wav"
	case strings.HasPrefix(mediaType, "audio/"):
		return ".aud"
	case strings.HasPrefix(mediaType, "text/"):
		return ".txt"
	default:
		return ".bin"
	}
}

// getFilePrefix returns the filename prefix for a media type
func getFilePrefix(mediaType string) string {
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		return "img"
	case strings.HasPrefix(mediaType, "application/pdf"):
		return "doc"
	case strings.HasPrefix(mediaType, "video/"):
		return "vid"
	case strings.HasPrefix(mediaType, "audio/"):
		return "aud"
	case strings.HasPrefix(mediaType, "text/"):
		return "txt"
	default:
		return "file"
	}
}

// replaceBase64WithPlaceholders scans for base64 content in JSON and replaces ALL base64 blobs with placeholders
// This preserves the conversation structure while removing binary data that causes memory/disk issues
func replaceBase64WithPlaceholders(body string, maxSizeKB int) string {
	if maxSizeKB <= 0 {
		return body // No limit
	}

	const minBase64Size = 1024 // 1KB - replace any base64 larger than this (regex requires 100 chars minimum anyway)

	// Extract media types from the JSON for context
	mediaTypes := make(map[int]string) // position -> media type
	for _, match := range mediaTypePattern.FindAllStringSubmatchIndex(body, -1) {
		if len(match) >= 4 {
			pos := match[0]
			mediaType := body[match[2]:match[3]]
			mediaTypes[pos] = mediaType
		}
	}

	// Find the closest media type before a given position
	findMediaType := func(pos int) string {
		bestPos := -1
		bestType := ""
		for mPos, mType := range mediaTypes {
			// Look for media type within 500 chars before the base64
			if mPos < pos && pos-mPos < 500 && mPos > bestPos {
				bestPos = mPos
				bestType = mType
			}
		}
		return bestType
	}

	// Replace base64 fields with placeholders
	result := base64FieldPattern.ReplaceAllStringFunc(body, func(match string) string {
		// Extract the parts
		parts := base64FieldPattern.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match // Shouldn't happen, but be safe
		}

		fieldPrefix := parts[1] // e.g., "data": "
		base64Content := parts[2]
		fieldSuffix := parts[3] // closing "

		// Only replace if larger than minBase64Size
		if len(base64Content) < minBase64Size {
			return match
		}

		// Try to determine media type and size
		mediaType := "binary"

		// Check for nearby media type declaration
		matchPos := strings.Index(body, match)
		if matchPos >= 0 {
			if nearbyType := findMediaType(matchPos); nearbyType != "" {
				mediaType = nearbyType
			}
		}

		// Try to decode a sample to verify it's valid base64
		// (prevents false positives on long alphanumeric strings)
		sampleSize := min(len(base64Content), 100)
		if _, err := base64.StdEncoding.DecodeString(base64Content[:sampleSize]); err != nil {
			// Not valid base64, keep original
			return match
		}

		// Calculate approximate decoded size (base64 is ~1.33x the original)
		decodedSize := (len(base64Content) * 3) / 4

		// Determine attachment type based on media type
		attachmentType := "ATTACHMENT"
		if strings.HasPrefix(mediaType, "image/") {
			attachmentType = "IMAGE"
		} else if strings.HasPrefix(mediaType, "application/pdf") {
			attachmentType = "PDF"
		} else if strings.HasPrefix(mediaType, "video/") {
			attachmentType = "VIDEO"
		} else if strings.HasPrefix(mediaType, "audio/") {
			attachmentType = "AUDIO"
		}

		// Create placeholder
		placeholder := fmt.Sprintf("[%s: %s %s]",
			attachmentType,
			mediaType,
			config.FormatBytes(int64(decodedSize)),
		)

		return fieldPrefix + placeholder + fieldSuffix
	})

	// After replacing base64, check if we still need to truncate
	maxBytes := maxSizeKB * 1024
	if len(result) > maxBytes {
		// Still too large, apply traditional truncation
		truncated := result[:maxBytes]
		return truncated + fmt.Sprintf("\n\n[... TRUNCATED - original size: %s ...]", config.FormatBytes(int64(len(result))))
	}

	return result
}

// generateRequestID generates a unique request ID (6 hex chars)
func (l *Logger) generateRequestID() string {
	l.requestCount++
	return fmt.Sprintf("%06x", l.requestCount%0xFFFFFF)
}

// LogRequestResult contains the IDs generated for a logged request
type LogRequestResult struct {
	RequestID string // Hex ID for correlation (6 chars)
	SeqNum    int    // Sequential number for display (#01, #02)
}

// LogRequest is a convenience method for logging requests
// Returns the generated request ID and sequential number for correlation with the response
// status: 0 = OK (request parsed successfully), non-zero = error status code
// parseDuration: time taken to receive/parse the request
// headers: the name="value" fields to show after the path. They must not contain
// " | ", which starts the body when the line is read back
func (l *Logger) LogRequest(model, method, path, headers, body, sessionID, fullUUID string, status int, parseDuration time.Duration) LogRequestResult {
	l.mu.Lock()
	requestID := l.generateRequestID()
	// Get or create sequential number for this session
	seqNum := l.seqNumMap[sessionID] + 1
	l.seqNumMap[sessionID] = seqNum

	// Delta logging: each request re-sends the whole growing conversation
	// history, so writing the full body every turn is O(n^2). When enabled,
	// write only the new tail vs the previous request in this session (the
	// shared prefix is the already-logged history) plus a back-reference, so
	// the full body stays reconstructable while the file stays small.
	var fileBody string
	if config.Get().Logging.RequestDeltas && sessionID != "" {
		prev := l.lastReqBody[sessionID]
		prevID := l.lastReqID[sessionID]
		if prev != "" {
			fileBody = requestDelta(prev, prevID, body)
		} else {
			// First request for this session: bound the maps so a long-lived
			// server/TUI proxy doesn't retain one full request body per session
			// forever. Evict the oldest tracked session once over the cap.
			l.deltaSessOrder = append(l.deltaSessOrder, sessionID)
			for len(l.deltaSessOrder) > maxDeltaSessions {
				old := l.deltaSessOrder[0]
				l.deltaSessOrder = l.deltaSessOrder[1:]
				delete(l.lastReqBody, old)
				delete(l.lastReqID, old)
			}
		}
		l.lastReqBody[sessionID] = body
		l.lastReqID[sessionID] = requestID
	}
	l.mu.Unlock()

	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeReq,
		Model:     model,
		Method:    method,
		Path:      path,
		Headers:   headers,
		Status:    status,
		Duration:  parseDuration,
		Preview:   generateRequestPreview(body, cfg.Logging.PreviewLength),
		Body:      body,     // Full body kept in memory for the TUI viewer
		FileBody:  fileBody, // If set, the collapsed delta written to the file instead
		SessionID: sessionID,
		FullUUID:  fullUUID,
		RequestID: requestID,
		BodySize:  len(body),
		SeqNum:    seqNum,
	})
	return LogRequestResult{RequestID: requestID, SeqNum: seqNum}
}

// requestDelta returns a compact file representation of body given the previous
// request body (prev) and its request ID (prevID) in the same session. It
// finds the longest common prefix (the re-sent conversation history) and emits
// only the differing tail, prefixed with a marker that records the shared
// length and the prior request ID — so the full body can be reconstructed by
// concatenating prev[:shared] with the logged tail. Returns "" (meaning "log
// the full body") when collapsing wouldn't save enough to be worth it.
func requestDelta(prev, prevID, body string) string {
	shared := commonPrefixLen(prev, body)
	// Only collapse when the shared prefix is substantial; otherwise the
	// full body is cheap and clearer.
	if shared < 256 || shared <= len(body)/2 {
		return ""
	}
	tail := body[shared:]
	return fmt.Sprintf("@delta prev=%s shared=%d tail=%d@%s", prevID, shared, len(tail), tail)
}

// commonPrefixLen returns the length (in bytes) of the longest common prefix
// of a and b.
func commonPrefixLen(a, b string) int {
	n := min(len(a), len(b))
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

// LogResponse is a convenience method for logging responses
// sessionID, requestID, and seqNum are used for correlation with the request
func (l *Logger) LogResponse(status int, path string, duration time.Duration, responsePreview, sessionID, fullUUID, requestID string, seqNum int) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeRes,
		Status:    status,
		Path:      path,
		Duration:  duration,
		Preview:   sanitizePreview(responsePreview, cfg.Logging.PreviewLength),
		Body:      responsePreview, // Full body - truncation happens in Log() for memory only
		SessionID: sessionID,
		FullUUID:  fullUUID,
		RequestID: requestID,
		BodySize:  len(responsePreview),
		SeqNum:    seqNum,
	})
}

// LogResponseWithBody is like LogResponse but with separate preview and full body
// This allows proper parsing of responses where the preview (human-readable text) differs from the raw body (SSE/JSON)
func (l *Logger) LogResponseWithBody(status int, path string, duration time.Duration, preview, body, sessionID, fullUUID, requestID string, seqNum int) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeRes,
		Status:    status,
		Path:      path,
		Duration:  duration,
		Preview:   sanitizePreview(preview, cfg.Logging.PreviewLength),
		Body:      body,
		SessionID: sessionID,
		FullUUID:  fullUUID,
		RequestID: requestID,
		BodySize:  len(body),
		SeqNum:    seqNum,
	})
}

// LogError is a convenience method for logging errors
func (l *Logger) LogError(message string) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeErr,
		Preview:   sanitizePreview(message, cfg.Logging.PreviewLength),
		Body:      message,
	})
}

// LogWarn logs a failure the proxy worked around (a resend, a repaired
// answer): worth seeing, but the client was not failed.
func (l *Logger) LogWarn(message string) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeWrn,
		Preview:   sanitizePreview(message, cfg.Logging.PreviewLength),
		Body:      message,
	})
}

// LogInfo is a convenience method for logging info messages
func (l *Logger) LogInfo(message string) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeInf,
		Preview:   sanitizePreview(message, cfg.Logging.PreviewLength),
		Body:      message,
	})
}

// LogComparison is a convenience method for logging comparison mode messages
// sessionID and requestID are used for correlation with the request/response
func (l *Logger) LogComparison(sessionID, requestID, message string) {
	cfg := config.Get()
	l.Log(LogEntry{
		Timestamp: time.Now(),
		Type:      LogTypeCmp,
		Preview:   sanitizePreview(message, cfg.Logging.PreviewLength),
		Body:      message,
		SessionID: sessionID,
		RequestID: requestID,
	})
}

// GetEntries returns a copy of all log entries
func (l *Logger) GetEntries() []LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()

	result := make([]LogEntry, len(l.entries))
	copy(result, l.entries)
	return result
}

// Clear removes all log entries
func (l *Logger) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = l.entries[:0]
	l.seqNumMap = make(map[string]int)
	l.lastReqBody = make(map[string]string)
	l.lastReqID = make(map[string]string)
	l.deltaSessOrder = nil
}

// Count returns the number of log entries
func (l *Logger) Count() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.entries)
}

// EstimatedMemoryUsage returns the estimated total memory used by all entries in bytes
func (l *Logger) EstimatedMemoryUsage() int {
	l.mu.RLock()
	defer l.mu.RUnlock()

	total := 0
	for _, entry := range l.entries {
		total += entry.EstimatedMemorySize()
	}
	return total
}

// FilePath returns the current log file path, if file logging is enabled
func (l *Logger) FilePath() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.filePath
}

// LoadFromFile loads log entries from a file into the logger
// This is used to restore logs from previous sessions on startup
func (l *Logger) LoadFromFile(filePath string) (int, error) {
	// Transparently read a gzipped log: if the plain file is missing, fall
	// back to filePath+".gz" (written by startup compression).
	rc, err := openLogForRead(filePath)
	if err != nil {
		return 0, err
	}
	defer rc.Close()

	l.mu.Lock()
	defer l.mu.Unlock()

	// Use a reader that can handle very long lines
	reader := bufio.NewReader(rc)
	count := 0

	// bodyByReqID caches each REQ entry's full body during this load so a
	// later delta entry (which references prev=<requestID>) can be rehydrated
	// back to the full request body — keeping the TUI viewer readable.
	bodyByReqID := make(map[string]string)
	add := func(entry LogEntry) {
		if entry.Type == LogTypeReq {
			if full, ok := reconstructDelta(entry.Body, bodyByReqID); ok {
				entry.Body = full
			}
			if entry.RequestID != "" {
				bodyByReqID[entry.RequestID] = entry.Body
			}
		}
		if len(l.entries) >= l.maxEntries {
			l.entries = l.entries[1:]
		}
		l.entries = append(l.entries, entry)
		count++
	}

	for {
		// ReadString reads until delimiter, handles any line size
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				// Process last line if it doesn't end with newline
				if len(line) > 0 {
					line = strings.TrimSuffix(line, "\n")
					line = strings.TrimSuffix(line, "\r")
					if entry, ok := parsePlainLogLine(line); ok {
						add(entry)
					}
				}
			}
			break
		}

		line = strings.TrimSuffix(line, "\n")
		line = strings.TrimSuffix(line, "\r") // Handle Windows line endings

		if entry, ok := parsePlainLogLine(line); ok {
			add(entry)
		}
	}

	return count, nil
}

// reconstructDelta rehydrates a delta-collapsed request body back to its full
// form. body may be either a normal full body (returned unchanged, ok=false)
// or a `@delta prev=<id> shared=N tail=M@<tail>` marker, in which case the
// shared prefix is taken from prior[prev]'s body and concatenated with the
// tail. Returns ok=false (and the input unchanged) when the marker is absent
// or the referenced prior body isn't available.
func reconstructDelta(body string, prior map[string]string) (string, bool) {
	const pfx = "@delta prev="
	if !strings.HasPrefix(body, pfx) {
		return body, false
	}
	// Header ends at the second '@' (the first is at index 0).
	hdrEnd := strings.IndexByte(body[1:], '@')
	if hdrEnd < 0 {
		return body, false
	}
	hdrEnd++ // adjust for the [1:] offset
	header := body[len(pfx):hdrEnd]
	tail := body[hdrEnd+1:]

	// header is "<id> shared=<N> tail=<M>"
	fields := strings.Fields(header)
	if len(fields) < 2 {
		return body, false
	}
	prevID := fields[0]
	var shared int
	for _, f := range fields[1:] {
		if strings.HasPrefix(f, "shared=") {
			shared, _ = strconv.Atoi(strings.TrimPrefix(f, "shared="))
		}
	}
	base, ok := prior[prevID]
	if !ok || shared < 0 || shared > len(base) {
		return body, false
	}
	return base[:shared] + tail, true
}

// Regex patterns for parsing log lines
var (
	// Main log line pattern: [timestamp] [TYPE] details
	logLinePattern = regexp.MustCompile(`^\[([^\]]+)\] \[([A-Z]{3})\] (.*)$`)
	// ID prefix: [session:reqid] or [reqid]. It is the form of older logs for a
	// session, which is quoted now. The session stops at a "]", or a line with
	// only a request ID would take one from the rest of the line
	idPrefixPattern = regexp.MustCompile(`^\[(?:([^:\]]+):)?([^\]]+)\] (.*)$`)
	// Response details: status path (duration)
	responsePattern = regexp.MustCompile(`^(\d+) ([^ ]+) \(([^)]+)\)$`)
)

// parsePlainLogLine parses a line from the plain text log format
func parsePlainLogLine(line string) (LogEntry, bool) {
	matches := logLinePattern.FindStringSubmatch(line)
	if matches == nil {
		return LogEntry{}, false
	}

	timestampStr := matches[1]
	typeStr := matches[2]
	details := matches[3]

	// Parse timestamp in local timezone (logs are written in local time)
	timestamp, err := time.ParseInLocation("2006-01-02 15:04:05.000", timestampStr, time.Local)
	if err != nil {
		return LogEntry{}, false
	}

	// Parse log type
	var logType LogType
	switch typeStr {
	case "REQ":
		logType = LogTypeReq
	case "RES":
		logType = LogTypeRes
	case "ERR":
		logType = LogTypeErr
	case "INF":
		logType = LogTypeInf
	case "CMP":
		logType = LogTypeCmp
	case "WRN":
		logType = LogTypeWrn
	default:
		return LogEntry{}, false
	}

	entry := LogEntry{
		Timestamp: timestamp,
		Type:      logType,
	}

	// Split details and preview (separated by " | ")
	parts := strings.SplitN(details, " | ", 2)
	mainDetails := parts[0]
	if len(parts) > 1 {
		bodyContent := parts[1]
		// Check for @size:N@ marker at the start of body content
		// This preserves the original body size even when content was truncated
		if strings.HasPrefix(bodyContent, "@size:") {
			endIdx := strings.Index(bodyContent[6:], "@")
			if endIdx > 0 {
				sizeStr := bodyContent[6 : 6+endIdx]
				if size, err := strconv.Atoi(sizeStr); err == nil {
					entry.BodySize = size
				}
				// Remove the size marker from body content
				bodyContent = bodyContent[6+endIdx+1:]
			}
		}
		entry.Body = bodyContent
		// Generate appropriate preview based on log type
		// For very large bodies, use fast truncation to avoid slow parsing
		if len(bodyContent) > PreviewVeryLargeThreshold {
			// Just truncate for huge entries - parsing is too slow
			entry.Preview = sanitizePreview(bodyContent[:min(len(bodyContent), 500)], 200)
		} else if logType == LogTypeRes && strings.HasPrefix(bodyContent, "event:") {
			// RES with SSE format - extract text content for preview
			entry.Preview = extractSSETextPreview(bodyContent, 200)
		} else if logType == LogTypeReq && strings.HasPrefix(bodyContent, "{") {
			// REQ with JSON - generate meaningful preview
			entry.Preview = generateRequestPreview(bodyContent, 200)
		} else {
			entry.Preview = bodyContent
		}
	}

	// Parse based on log type
	switch logType {
	case LogTypeReq:
		parseRequestDetails(&entry, mainDetails)
	case LogTypeRes:
		parseResponseDetails(&entry, mainDetails)
	case LogTypeCmp:
		parseComparisonDetails(&entry, mainDetails)
	case LogTypeErr, LogTypeInf, LogTypeWrn:
		entry.Preview = mainDetails
		entry.Body = mainDetails
	}

	// Set body size from parsed body content ONLY if not already set from @size marker
	// The @size marker contains the ORIGINAL body size before truncation, so it takes precedence
	if entry.BodySize == 0 && entry.Body != "" {
		entry.BodySize = len(entry.Body)
	}

	entry.Preview = logtext.Text(entry.Preview) // older logs have it as it came

	return entry, true
}

// deriveSeqNumFromRequestID tries to derive a display SeqNum from the hex RequestID
// This is used when loading entries from log files that don't have SeqNum stored
func deriveSeqNumFromRequestID(requestID string) int {
	if requestID == "" {
		return 0
	}
	// Parse hex string to int
	if val, err := strconv.ParseInt(requestID, 16, 64); err == nil {
		return int(val)
	}
	return 0
}

// parseIDPrefix takes the session and the request ID from the start of details
// and returns what follows them.
func parseIDPrefix(entry *LogEntry, details string) string {
	remaining := details
	if quoted, ok := strings.CutPrefix(details, `["`); ok {
		if session, rest, ok := logtext.ReadField(`"` + quoted); ok && strings.HasPrefix(rest, ":") {
			entry.SessionID = session
			remaining = "[" + rest[1:]
		}
	}
	if matches := idPrefixPattern.FindStringSubmatch(remaining); matches != nil {
		if matches[1] != "" {
			entry.SessionID = matches[1]
		}
		entry.RequestID = matches[2]
		remaining = matches[3]
	}
	// Entries loaded from a file get their display number from the request ID
	entry.SeqNum = deriveSeqNumFromRequestID(entry.RequestID)
	return remaining
}

// parseRequestDetails parses request-specific details
func parseRequestDetails(entry *LogEntry, details string) {
	// Parse: model method path [headers]. Older logs have the model unquoted
	model, rest, quoted := logtext.ReadField(parseIDPrefix(entry, details))
	if quoted {
		rest = strings.TrimPrefix(rest, " ")
	} else {
		model, rest, _ = strings.Cut(rest, " ")
	}
	entry.Model = model
	entry.Method, rest, _ = strings.Cut(rest, " ")
	entry.Path, entry.Headers, _ = strings.Cut(rest, " ")
}

// parseResponseDetails parses response-specific details
func parseResponseDetails(entry *LogEntry, details string) {
	// Parse: status path (duration)
	if matches := responsePattern.FindStringSubmatch(parseIDPrefix(entry, details)); matches != nil {
		entry.Status, _ = strconv.Atoi(matches[1])
		entry.Path = matches[2]
		entry.Duration, _ = time.ParseDuration(matches[3])
	}
}

// parseComparisonDetails parses comparison-specific details
func parseComparisonDetails(entry *LogEntry, details string) {
	entry.Preview = parseIDPrefix(entry, details)
	entry.Body = entry.Preview
}

// GetUniqueSessions returns a list of unique session IDs from the log entries
func (l *Logger) GetUniqueSessions() []string {
	l.mu.RLock()
	defer l.mu.RUnlock()

	seen := make(map[string]bool)
	var sessions []string

	for _, entry := range l.entries {
		if entry.SessionID != "" && !seen[entry.SessionID] {
			seen[entry.SessionID] = true
			sessions = append(sessions, entry.SessionID)
		}
	}

	return sessions
}

// GetEntriesBySession returns log entries filtered by session ID
// If sessionID is empty, returns all entries
func (l *Logger) GetEntriesBySession(sessionID string) []LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()

	if sessionID == "" {
		result := make([]LogEntry, len(l.entries))
		copy(result, l.entries)
		return result
	}

	var result []LogEntry
	for _, entry := range l.entries {
		if entry.SessionID == sessionID {
			result = append(result, entry)
		}
	}
	return result
}
