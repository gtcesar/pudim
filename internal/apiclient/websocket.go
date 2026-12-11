package apiclient

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

// isWebSocket reports whether an address opens a WebSocket.
func isWebSocket(address string) bool {
	address = strings.ToLower(strings.TrimSpace(address))
	return strings.HasPrefix(address, "ws://") || strings.HasPrefix(address, "wss://")
}

// converse opens a WebSocket, says what the request has to say and
// listens. It ends like the listening to a stream of events does, and
// the answer has the same shape: the messages are Events, the ones that
// went out marked Sent, and Body is the text that came in, one message
// to a line.
//
// The timeout is for getting connected. Listening then lasts opt.Listen,
// or as long as the timeout again when that is not set, or with
// opt.KeepOpen until somebody ends it.
//
// A server that refuses the upgrade gives an ordinary response, with
// its status, so that a check can say what was expected.
//
// Known limitations: binary messages can be received (they show as
// base64) but not sent; compression is whatever the library negotiates;
// and a message is at most MaxResponseBytes.
func (sd *Sender) converse(parent context.Context, p *Prepared, opt StreamOptions, timeout time.Duration) (*Response, error) {
	header := p.Header.Clone()
	if header.Get("User-Agent") == "" {
		header.Set("User-Agent", userAgent)
	}
	// The library writes this header itself, from a list.
	var protocols []string
	for _, value := range header.Values("Sec-WebSocket-Protocol") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				protocols = append(protocols, name)
			}
		}
	}
	header.Del("Sec-WebSocket-Protocol")

	start := time.Now()
	// The connection outlives the context it was opened with.
	dialCtx, dialled := context.WithTimeout(parent, timeout)
	defer dialled()
	conn, res, err := websocket.Dial(dialCtx, p.URL, &websocket.DialOptions{HTTPClient: sd.client, HTTPHeader: header, Subprotocols: protocols})
	if err != nil {
		if res != nil && errors.Is(err, websocket.ErrBadStatus) {
			out := &Response{Status: res.Status, StatusCode: res.StatusCode, Proto: res.Proto, Header: res.Header, Duration: time.Since(start)}
			if res.Body != nil {
				out.Body, _ = io.ReadAll(io.LimitReader(res.Body, 1024))
				out.Size = int64(len(out.Body))
			}
			return out, nil
		}
		if dialCtx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("apiclient: no answer within %s", timeout)
		}
		return nil, err
	}
	dialled()
	ctx, cancel := context.WithCancel(parent)
	if limit := opt.Listen; limit > 0 || !opt.KeepOpen {
		if limit <= 0 {
			limit = timeout
		}
		ctx, cancel = context.WithTimeout(parent, limit)
	}
	defer cancel()
	defer conn.CloseNow()
	conn.SetReadLimit(MaxResponseBytes)
	out := &Response{Status: res.Status, StatusCode: res.StatusCode, Proto: res.Proto, Header: res.Header, Ended: EndedClosed}

	if opt.OnOpen != nil {
		opt.OnOpen()
	}

	// Messages go out from another goroutine while this one reads.
	var mu sync.Mutex
	add := func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		e.Millis = time.Since(start).Milliseconds()
		out.Events = append(out.Events, e)
		if opt.OnEvent != nil {
			opt.OnEvent(e)
		}
	}
	say := func(text string) error {
		if err := conn.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			return err
		}
		add(Event{Type: "text", Data: text, Sent: true})
		return nil
	}
	finish := func() *Response {
		mu.Lock()
		defer mu.Unlock()
		var lines []string
		for _, e := range out.Events {
			if !e.Sent {
				lines = append(lines, e.Data)
			}
		}
		out.Body = []byte(strings.Join(lines, "\n"))
		out.Duration = time.Since(start)
		return out
	}
	stopped := func(err error) {
		var closed websocket.CloseError
		switch {
		case errors.As(err, &closed):
			out.Closed = strings.TrimSpace(fmt.Sprintf("%d %s", closed.Code, closed.Reason))
		case errors.Is(err, websocket.ErrMessageTooBig):
			out.Ended, out.Truncated = EndedSize, true
		case ctx.Err() == context.DeadlineExceeded:
			out.Ended = EndedTime
		case ctx.Err() != nil:
			out.Ended = EndedCancelled
		}
	}

	for _, text := range p.Messages {
		if err := say(text); err != nil {
			stopped(err)
			return finish(), nil
		}
	}
	done := make(chan struct{})
	defer close(done)
	if opt.Outgoing != nil {
		go func() {
			for {
				select {
				case text, ok := <-opt.Outgoing:
					if !ok || say(text) != nil {
						return
					}
				case <-done:
					return
				}
			}
		}()
	}

	received := 0
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			stopped(err)
			return finish(), nil
		}
		out.Size += int64(len(data))
		if out.Size > MaxResponseBytes {
			out.Ended, out.Truncated = EndedSize, true
			break
		}
		e := Event{Type: "text", Data: string(data)}
		if kind == websocket.MessageBinary || !utf8.Valid(data) {
			e.Type, e.Data = "binary", base64.StdEncoding.EncodeToString(data)
		}
		add(e)
		if received++; opt.MaxEvents > 0 && received >= opt.MaxEvents {
			out.Ended = EndedLimit
			break
		}
	}
	// Heard enough: say goodbye, without waiting long for the answer.
	bye := make(chan struct{})
	go func() {
		_ = conn.Close(websocket.StatusNormalClosure, "")
		close(bye)
	}()
	select {
	case <-bye:
	case <-time.After(time.Second):
	}
	return finish(), nil
}
