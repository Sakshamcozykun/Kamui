package player

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// mpvError is an error reply from mpv (for example "property unavailable").
// Transport failures are returned as ordinary I/O errors instead, so callers
// can tell "that property is not set yet" from "mpv is gone".
type mpvError struct {
	msg string
}

func (e *mpvError) Error() string {
	if e.msg == "" {
		return "mpv command failed"
	}
	return "mpv: " + e.msg
}

// mpvIPC sends one JSON request at a time over mpv's --input-ipc-server
// stream and waits for that request's reply. Nothing reads in the background:
// a Windows pipe handle serializes reads and writes, so a pending background
// read would block every command. Use it from one goroutine at a time.
type mpvIPC struct {
	conn io.ReadWriteCloser
	r    *bufio.Reader
	rid  int
}

func newIPC(conn io.ReadWriteCloser) *mpvIPC {
	return &mpvIPC{conn: conn, r: bufio.NewReaderSize(conn, 64<<10)}
}

func (c *mpvIPC) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// command sends cmd (a positional array or a named-command object) and
// returns the reply's data.
func (c *mpvIPC) command(cmd any) (any, error) {
	c.rid++
	id := c.rid
	payload, err := json.Marshal(map[string]any{"command": cmd, "request_id": id})
	if err != nil {
		return nil, err
	}
	payload = append(payload, '\n')
	if _, err := c.conn.Write(payload); err != nil {
		return nil, err
	}
	for {
		line, err := c.r.ReadBytes('\n')
		if err != nil {
			return nil, err
		}
		var reply struct {
			Event     string `json:"event"`
			RequestID *int   `json:"request_id"`
			Error     string `json:"error"`
			Data      any    `json:"data"`
		}
		if err := json.Unmarshal(line, &reply); err != nil {
			continue // ignore non-JSON noise
		}
		if reply.Event != "" || reply.RequestID == nil || *reply.RequestID != id {
			continue
		}
		if reply.Error != "" && reply.Error != "success" {
			return nil, &mpvError{msg: reply.Error}
		}
		return reply.Data, nil
	}
}

// get reads a property. A missing/unavailable property returns (nil, nil);
// only a transport failure returns an error.
func (c *mpvIPC) get(prop string) (any, error) {
	v, err := c.command([]any{"get_property", prop})
	if err != nil {
		var me *mpvError
		if errors.As(err, &me) {
			return nil, nil
		}
		return nil, err
	}
	return v, nil
}

func (c *mpvIPC) printText(msg string) error {
	_, err := c.command([]any{"print-text", msg})
	return err
}

func (c *mpvIPC) quit() error {
	_, err := c.command([]any{"quit"})
	return err
}

// optionValue quotes a value for mpv's loadfile "options" field. The
// %<bytes>% prefix keeps commas and quotes in the value intact.
func optionValue(v string) string {
	return fmt.Sprintf("%%%d%%%s", len(v), v)
}

// TitleOption quotes a title for mpv's loadfile "options" field.
func TitleOption(title string) string {
	return "force-media-title=" + optionValue(title)
}

// connectIPC waits for mpv to open its IPC endpoint. alive is checked between
// attempts so a crashing player does not stall startup. It returns nil when
// no connection could be made within timeout.
func connectIPC(path string, timeout time.Duration, alive func() bool) *mpvIPC {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if alive != nil && !alive() {
			return nil
		}
		conn, err := openIPC(path)
		if err == nil {
			ipc := newIPC(conn)
			// Replies only from here on; no event chatter to skip.
			if _, err := ipc.command([]any{"disable_event", "all"}); err == nil {
				return ipc
			}
			_ = conn.Close()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// number converts a JSON-decoded numeric property to float64.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}
