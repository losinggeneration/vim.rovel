// Package debug provides a shared debug logger for the nvim-tui application.
// Logs are stored in memory and can be flushed to stdout or a file at exit.
package debug

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

type ReadWriteCloseSyncer interface {
	io.ReadWriteCloser
	Sync() error
}

// Logger is a thread-safe in-memory logger.
type Logger struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	file   ReadWriteCloseSyncer
	prefix string
}

// Global logger instance
var (
	defaultLogger = &Logger{}
)

// Printf writes a formatted message to the log buffer.
func Printf(format string, args ...any) {
	defaultLogger.Printf(format, args...)
}

// Print writes a message to the log buffer.
func Print(args ...any) {
	defaultLogger.Print(args...)
}

// Flush outputs all logged messages to the shared file (or stdout if no file set)
// and clears the buffer.
func Flush() {
	defaultLogger.Flush()
}

// SetFile sets the log file. If filename is empty, logs go to stdout.
func SetFile(file ReadWriteCloseSyncer) error {
	return defaultLogger.SetFile(file)
}

// MessagesSince returns log messages added since the given count.
// Returns new messages and the new total count.
func MessagesSince(since int) ([]string, int) {
	return defaultLogger.MessagesSince(since)
}

// Logger methods

func (l *Logger) Print(args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()

	fmt.Fprint(&l.buf, time.Now().Format("15:04:05.000 "))
	fmt.Fprintln(&l.buf, args...)
}

func (l *Logger) Printf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()

	fmt.Fprint(&l.buf, time.Now().Format("15:04:05.000 "))
	fmt.Fprintf(&l.buf, format, args...)
	fmt.Fprintln(&l.buf)
}

func (l *Logger) Flush() {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.buf.Len() == 0 {
		return
	}

	if l.file != nil {
		l.file.Write(l.buf.Bytes())
		l.file.Sync()
	} else {
		os.Stdout.Write(l.buf.Bytes())
	}

	l.buf.Reset()
}

func (l *Logger) SetFile(file ReadWriteCloseSyncer) error {
	l.file = file

	return nil
}

// String returns the current log buffer contents (for debugging).
func (l *Logger) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.buf.String()
}

// Messages returns a slice of all log messages currently in the buffer.
// Useful for UI display of debug messages.
func (l *Logger) Messages() []string {
	l.mu.Lock()
	defer l.mu.Unlock()

	content := l.buf.String()
	if content == "" {
		return nil
	}

	lines := make([]string, 0)
	start := 0
	for i, ch := range content {
		if ch == '\n' {
			if start < i {
				lines = append(lines, content[start:i])
			}
			start = i + 1
		}
	}
	// Handle last line without newline
	if start < len(content) {
		lines = append(lines, content[start:])
	}

	return lines
}

// MessagesSince returns log messages added since the given count.
// Returns new messages and the new total count.
func (l *Logger) MessagesSince(since int) ([]string, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	content := l.buf.String()
	if content == "" {
		return nil, 0
	}

	lines := make([]string, 0)
	start := 0
	lineCount := 0
	for i, ch := range content {
		if ch == '\n' {
			if start < i {
				lines = append(lines, content[start:i])
				lineCount++
			}
			start = i + 1
		}
	}
	if start < len(content) {
		lines = append(lines, content[start:])
		lineCount++
	}

	// Return only new messages if we have more than 'since'
	if lineCount <= since {
		return nil, lineCount
	}

	return lines[since:], lineCount
}
