// Package nvim provides functionality for spawning and managing a Neovim
// subprocess in embedded mode using the RPC API via stdio.
package nvim

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

// Process represents a running Neovim subprocess.
type Process struct {
	cmd *exec.Cmd

	// RPC connection
	conn net.Conn

	// Captured stderr output
	stderrLines []string
	stderrMu    sync.Mutex

	mu     sync.Mutex
	closed bool
}

// NewProcess spawns a new Neovim subprocess with --embed for RPC communication.
func NewProcess(args ...string) (*Process, error) {
	cmd := exec.Command("nvim", append([]string{"--embed"}, args...)...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")

	// Create pipes for stdin/stdout
	cmd.Stdin = os.Stdin   // We'll wrap this with our RPC connection
	cmd.Stdout = os.Stdout // Same for stdout

	var err error

	p := &Process{
		cmd: cmd,
	}

	// Create a pipe for stderr capture
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start nvim: %w", err)
	}

	// Close our copy of the write end
	stderrW.Close()

	// Capture stderr in background
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stderrR.Read(buf)
			if n > 0 {
				p.stderrMu.Lock()
				p.stderrLines = append(p.stderrLines, string(buf[:n]))
				p.stderrMu.Unlock()
			}

			if err != nil {
				break
			}
		}
	}()

	return p, nil
}

// NewProcessWithPipes creates a Neovim process with custom stdin/stdout for RPC.
// Returns the process, stdin writer, and stdout reader.
func NewProcessWithPipes(args ...string) (*Process, io.WriteCloser, io.ReadCloser, error) {
	cmd := exec.Command("nvim", append([]string{"--embed"}, args...)...)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")

	// Create pipe for nvim's stdin
	// cmdStdinW is what we write to, cmdStdinR goes to nvim
	cmdStdinR, cmdStdinW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to create stdin pipe: %w", err)
	}

	// Create pipe for nvim's stdout
	// cmdStdoutR is what we read from, cmdStdoutW goes to nvim
	cmdStdoutR, cmdStdoutW, err := os.Pipe()
	if err != nil {
		cmdStdinR.Close()
		cmdStdinW.Close()

		return nil, nil, nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	cmd.Stdin = cmdStdinR   // nvim reads from cmdStdinR
	cmd.Stdout = cmdStdoutW // nvim writes to cmdStdoutW

	var stderrW *os.File

	cmd.Stderr, stderrW, err = os.Pipe()
	if err != nil {
		cmdStdinR.Close()
		cmdStdinW.Close()
		cmdStdoutR.Close()
		cmdStdoutW.Close()

		return nil, nil, nil, fmt.Errorf("failed to create stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cmdStdinR.Close()
		cmdStdinW.Close()
		cmdStdoutR.Close()
		cmdStdoutW.Close()
		stderrW.Close()

		return nil, nil, nil, fmt.Errorf("failed to start nvim: %w", err)
	}

	// Close the ends that nvim owns (we'll use the other ends)
	cmdStdinR.Close()  // nvim has this
	cmdStdoutW.Close() // nvim has this

	p := &Process{
		cmd: cmd,
	}

	// Capture stderr in background
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := stderrW.Read(buf)
			if n > 0 {
				p.stderrMu.Lock()
				p.stderrLines = append(p.stderrLines, string(buf[:n]))
				p.stderrMu.Unlock()
			}

			if err != nil {
				break
			}
		}
	}()

	// Return: stdin writer (cmdStdinW), stdout reader (cmdStdoutR)
	return p, cmdStdinW, cmdStdoutR, nil
}

// Conn is not used with pipe-based communication
func (p *Process) Conn() net.Conn {
	return nil
}

// StderrLines returns all captured stderr lines.
func (p *Process) StderrLines() []string {
	p.stderrMu.Lock()
	defer p.stderrMu.Unlock()

	result := make([]string, len(p.stderrLines))
	copy(result, p.stderrLines)

	return result
}

// ExitStatus returns the process exit status, or nil if still running.
func (p *Process) ExitStatus() *int {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}

	state, err := p.cmd.Process.Wait()
	if err != nil {
		return nil
	}

	if state.Exited() {
		status := state.ExitCode()

		return &status
	}

	return nil
}

// Wait waits for the Neovim subprocess to exit and returns any error.
func (p *Process) Wait() error {
	if p.cmd == nil {
		return nil
	}

	return p.cmd.Wait()
}

// Signal sends a signal to the Neovim process.
func (p *Process) Signal(sig any) error {
	if p.cmd == nil || p.cmd.Process == nil {
		return errors.New("process not running")
	}

	return p.cmd.Process.Signal(sig.(syscall.Signal))
}

// Close closes the connection and waits for the process to exit.
func (p *Process) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil
	}

	var errs []error

	if p.cmd != nil && p.cmd.Process != nil {
		p.cmd.Wait()
	}

	p.closed = true

	if len(errs) > 0 {
		return errs[0]
	}

	return nil
}
