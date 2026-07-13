// Package rpc implements the msgpack-rpc protocol used by Neovim for
// embedded communication.
package rpc

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"github.com/shamaton/msgpack/v2"
)

// Message types for msgpack-rpc
const (
	TypeRequest  = 0
	TypeResponse = 1
	TypeNotify   = 2
)

// Request represents an incoming request from Neovim.
type Request struct {
	Method string
	Args   []any
	ID     int64
}

// Response represents a response from Neovim to a request we sent.
type Response struct {
	ID     int64
	Error  any
	Result any
}

// Notification represents a notification (async method call) from Neovim.
type Notification struct {
	Method string
	Args   []any
}

// MessageHandler is the interface for handling incoming messages.
type MessageHandler interface {
	OnRequest(req Request) (any, error)
	OnNotification(n Notification)
	OnResponse(resp Response)
	OnDisconnect()
}

// Client implements a msgpack-rpc client for communicating with Neovim.
type Client struct {
	reader *bufio.Reader
	writer *bufio.Writer
	wrMu   sync.Mutex

	// Message handler
	handler MessageHandler

	// Request ID counter
	reqID atomic.Int64

	// Pending requests
	pending   map[int64]chan Response
	pendingMu sync.Mutex

	// Close handling
	done    chan struct{}
	closed  bool
	closeMu sync.Mutex
}

// NewClient creates a new msgpack-rpc client.
func NewClient(r io.Reader, w io.Writer, handler MessageHandler) *Client {
	c := &Client{
		// Use the raw reader - msgpack handles its own buffering internally
		reader:  bufio.NewReaderSize(r, 64*1024),
		writer:  bufio.NewWriterSize(w, 64*1024),
		handler: handler,
		pending: make(map[int64]chan Response),
		done:    make(chan struct{}),
	}

	go c.readLoop()

	return c
}

// SendRequest sends a request to the server and waits for a response.
func (c *Client) SendRequest(method string, args ...any) (any, error) {
	c.closeMu.Lock()

	if c.closed {
		c.closeMu.Unlock()

		return nil, errors.New("client is closed")
	}

	c.closeMu.Unlock()

	id := c.reqID.Add(1)
	respCh := make(chan Response, 1)

	c.pendingMu.Lock()
	c.pending[id] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	if err := c.writeMessage(TypeRequest, id, method, args); err != nil {
		return nil, err
	}

	select {
	case resp := <-respCh:
		if resp.Error != nil {
			return resp.Result, fmt.Errorf("rpc error: %v", resp.Error)
		}

		return resp.Result, nil
	case <-c.done:
		return nil, errors.New("client closed")
	}
}

// SendNotification sends a notification to the server without waiting for a response.
func (c *Client) SendNotification(method string, args ...any) error {
	c.closeMu.Lock()

	if c.closed {
		c.closeMu.Unlock()

		return errors.New("client is closed")
	}

	c.closeMu.Unlock()

	return c.writeMessage(TypeNotify, 0, method, args)
}

// readLoop reads and dispatches messages from the server.
func (c *Client) readLoop() {
	defer func() {
		fmt.Printf("readLoop: exiting\n")
		close(c.done)
		// Notify the handler that the connection is closed
		if c.handler != nil {
			c.handler.OnDisconnect()
		}
	}()

	for {
		// Read and decode the message array
		var msg []any

		// Use UnmarshalRead which handles streaming from io.Reader
		if err := msgpack.UnmarshalRead(c.reader, &msg); err != nil {
			if errors.Is(err, io.EOF) {
				fmt.Printf("readLoop: EOF\n")

				return
			}
			// Check for other errors
			fmt.Printf("msgpack decode error: %v\n", err)
			// If it's a temporary error, try to continue
			continue
		}

		fmt.Printf("readLoop: received msg len=%d raw=%v\n", len(msg), msg)
		fmt.Printf("readLoop: first element type=%T value=%v\n", msg[0], msg[0])

		if len(msg) < 4 {
			fmt.Printf("malformed msgpack-rpc message: %v\n", msg)

			continue
		}

		msgType := fmt.Sprintf("%v", msg[0])
		fmt.Printf("readLoop: msgType string=%s\n", msgType)

		// Check if this is a response (type 1) - this is what we're getting
		if len(msg) >= 4 {
			// Response format: [1, msgid, error, result]
			// If first is 1 and third is an array (error), this is a response
			if errMsg, ok := msg[2].([]any); ok && len(errMsg) > 0 {
				fmt.Printf("readLoop: detected error response: %v\n", errMsg)
				c.handleIncomingResponse(msg)

				continue
			}
		}

		msgTypeInt, _ := msg[0].(int64)
		fmt.Printf("readLoop: msgTypeInt=%d\n", msgTypeInt)

		switch int(msgTypeInt) {
		case TypeRequest:
			c.handleIncomingRequest(msg)
		case TypeResponse:
			c.handleIncomingResponse(msg)
		case TypeNotify:
			c.handleIncomingNotification(msg)
		default:
			fmt.Printf("unknown message type: %v\n", msgType)

			continue
		}
	}
}

func (c *Client) handleIncomingRequest(msg []any) {
	fmt.Printf("handleIncomingRequest: msg=%v\n", msg)

	if len(msg) < 4 {
		fmt.Printf("handleIncomingRequest: message too short\n")

		return
	}

	id, _ := msg[1].(int64)
	method, _ := msg[2].(string)
	args, _ := msg[3].([]any)

	fmt.Printf("handleIncomingRequest: id=%d method=%s args=%v\n", id, method, args)

	req := Request{
		Method: method,
		Args:   args,
		ID:     id,
	}

	result, err := c.handler.OnRequest(req)

	// Send response
	c.wrMu.Lock()
	defer c.wrMu.Unlock()

	fmt.Printf("handleIncomingRequest: sending response err=%v\n", err)

	var resp []any
	if err != nil {
		resp = []any{TypeResponse, id, err.Error(), nil}
	} else {
		resp = []any{TypeResponse, id, nil, result}
	}

	data, err := msgpack.Marshal(resp)
	if err != nil {
		fmt.Printf("error encoding response: %v\n", err)

		return
	}

	c.writer.Write(data)
	c.writer.Flush()
}

func (c *Client) handleIncomingResponse(msg []any) {
	if len(msg) < 4 {
		return
	}

	id, _ := msg[1].(int64)
	errVal := msg[2]
	result := msg[3]

	resp := Response{
		ID:     id,
		Error:  errVal,
		Result: result,
	}

	c.pendingMu.Lock()

	if ch, ok := c.pending[id]; ok {
		select {
		case ch <- resp:
		default:
		}
	}

	c.pendingMu.Unlock()

	c.handler.OnResponse(resp)
}

func (c *Client) handleIncomingNotification(msg []any) {
	if len(msg) < 3 {
		return
	}

	method, _ := msg[1].(string)
	args, _ := msg[2].([]any)

	n := Notification{
		Method: method,
		Args:   args,
	}

	c.handler.OnNotification(n)
}

func (c *Client) writeMessage(msgType int, id int64, method string, args ...any) error {
	c.wrMu.Lock()
	defer c.wrMu.Unlock()

	// Build message: [type, id, method, args...]
	msg := make([]any, 0, 4+len(args))
	msg = append(msg, msgType, id, method)
	msg = append(msg, args...)

	fmt.Printf("writeMessage: msg=%v\n", msg)

	data, err := msgpack.Marshal(msg)
	if err != nil {
		return err
	}

	_, err = c.writer.Write(data)
	if err != nil {
		return err
	}

	return c.writer.Flush()
}

// Write encodes and writes a message to the wire.
func (c *Client) Write(msg any) (int, error) {
	c.wrMu.Lock()
	defer c.wrMu.Unlock()

	data, err := msgpack.Marshal(msg)
	if err != nil {
		return 0, err
	}

	n, err := c.writer.Write(data)
	if err != nil {
		return n, err
	}

	return n, c.writer.Flush()
}

// Close closes the client.
func (c *Client) Close() error {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()

	if c.closed {
		return nil
	}

	c.closed = true
	close(c.done)

	return nil
}

// WriteFrame writes a length-prefixed msgpack frame.
func WriteFrame(w io.Writer, data []byte) error {
	// Write 4-byte big-endian length prefix
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))

	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}

	_, err := w.Write(data)

	return err
}

// ReadFrame reads a length-prefixed msgpack frame.
func ReadFrame(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}

	length := binary.BigEndian.Uint32(lenBuf[:])

	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, err
	}

	return data, nil
}

// Marshal encodes a value to msgpack bytes.
func Marshal(v any) ([]byte, error) {
	return msgpack.Marshal(v)
}

// Unmarshal decodes msgpack bytes to a value.
func Unmarshal(data []byte, v any) error {
	return msgpack.Unmarshal(data, v)
}
