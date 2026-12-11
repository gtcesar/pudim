package apiclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Event is one server-sent event.
type Event struct {
	// Millis is how long after the request was sent it arrived.
	Millis int64  `json:"millis"`
	ID     string `json:"id,omitempty"`
	// Type is the event's name; a stream that names none sends "message".
	Type string `json:"event,omitempty"`
	Data string `json:"data"`
	// Sent marks a WebSocket message that went out; the others came in.
	Sent bool `json:"sent,omitempty"`
}

// Why the listening to a stream stopped.
const (
	EndedClosed    = "closed"    // the server ended the stream
	EndedTime      = "time"      // the time to listen ran out
	EndedLimit     = "limit"     // as many events as were asked for arrived
	EndedCancelled = "cancelled" // the user stopped it
	EndedSize      = "size"      // more than MaxResponseBytes arrived
)

// StreamOptions say how long to listen to an event stream. A stream has
// no end of its own, so something has to decide when enough was heard.
// A request carries its own (Prepared.Stream); a front end starts from
// those to add OnEvent or to listen for less.
type StreamOptions struct {
	// MaxEvents stops after that many events; 0 means no limit.
	MaxEvents int
	// Listen stops after that long; 0 means the request's timeout.
	Listen time.Duration
	// OnEvent is called for each event as it arrives, from the
	// goroutine that reads.
	OnEvent func(Event)
	// Outgoing carries messages to send on a WebSocket while it is
	// listened to. Nil when the request's own messages are all.
	Outgoing <-chan string
	// OnOpen is called once a WebSocket is open, before anything is
	// said on it.
	OnOpen func()
	// KeepOpen leaves a WebSocket open until the other side closes it or
	// the context is cancelled, when Listen sets no time: for a front
	// end with somebody there to close it.
	KeepOpen bool
}

// listen reads server-sent events into out until something ends it.
// Running out of time is how listening normally ends, not an error.
func listen(ctx context.Context, cancel context.CancelFunc, body io.Reader, out *Response, start time.Time, timeout time.Duration, opt StreamOptions) {
	if opt.Listen > 0 && opt.Listen < timeout {
		timer := time.AfterFunc(opt.Listen, cancel)
		defer timer.Stop()
	}
	var raw bytes.Buffer
	var cur Event
	var data []string
	have := false
	flush := func() bool {
		if !have {
			return true
		}
		cur.Data, cur.Millis = strings.Join(data, "\n"), time.Since(start).Milliseconds()
		if cur.Type == "" {
			cur.Type = "message"
		}
		out.Events = append(out.Events, cur)
		if opt.OnEvent != nil {
			opt.OnEvent(cur)
		}
		// The id stays for the events after it, as the format says.
		cur, data, have = Event{ID: cur.ID}, nil, false
		return opt.MaxEvents <= 0 || len(out.Events) < opt.MaxEvents
	}
	reader := bufio.NewReaderSize(body, 64<<10)
	out.Ended = EndedClosed
	for {
		line, err := reader.ReadString('\n')
		if raw.Len()+len(line) > MaxResponseBytes {
			out.Ended, out.Truncated = EndedSize, true
			break
		}
		raw.WriteString(line)
		if err != nil {
			switch {
			case ctx.Err() == context.DeadlineExceeded:
				out.Ended = EndedTime
			case ctx.Err() != nil:
				// Either the caller's context or the listen timer.
				out.Ended = EndedCancelled
				if opt.Listen > 0 && time.Since(start) >= opt.Listen {
					out.Ended = EndedTime
				}
			}
			break
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if !flush() {
				out.Ended = EndedLimit
				out.Body, out.Size = raw.Bytes(), int64(raw.Len())
				return
			}
		case strings.HasPrefix(line, ":"):
			// A comment, which servers send to keep the connection open.
		default:
			name, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch name {
			case "data":
				data, have = append(data, value), true
			case "event":
				cur.Type, have = value, true
			case "id":
				cur.ID = value
			}
		}
	}
	out.Body, out.Size = raw.Bytes(), int64(raw.Len())
}

// jsonBody is what a check on JSON reads: the body, or for an event
// stream the data of its last event, which is where a stream of JSON
// messages has its latest state.
func (r *Response) jsonBody() []byte {
	for i := len(r.Events) - 1; i >= 0; i-- {
		if !r.Events[i].Sent {
			return []byte(r.Events[i].Data)
		}
	}
	return r.Body
}

// ---- GraphQL

// graphQL builds the JSON a GraphQL server takes over HTTP.
func graphQL(query, variables, operation string) ([]byte, error) {
	payload := map[string]any{"query": query}
	if strings.TrimSpace(variables) != "" {
		dec := json.NewDecoder(strings.NewReader(variables))
		dec.UseNumber()
		var parsed map[string]any
		if err := dec.Decode(&parsed); err != nil {
			return nil, fmt.Errorf("apiclient: the GraphQL variables are not a JSON object: %v", err)
		}
		payload["variables"] = parsed
	}
	if operation != "" {
		payload["operationName"] = operation
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}

// graphQLErrors reports whether a GraphQL answer carries errors, with
// the first one's message.
func graphQLErrors(body []byte) (string, bool) {
	var answer struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(body, &answer) != nil || len(answer.Errors) == 0 {
		return "", false
	}
	message := answer.Errors[0].Message
	if n := len(answer.Errors); n > 1 {
		message += " (and " + strconv.Itoa(n-1) + " more)"
	}
	return message, true
}

// onErrors reports whether a request has a check of its own on the
// errors of a GraphQL answer.
func onErrors(tests []Check) bool {
	for _, c := range tests {
		if !c.Disabled && c.Source == SourceJSON && (c.Target == "errors" || strings.HasPrefix(c.Target, "errors.") || strings.HasPrefix(c.Target, "errors[")) {
			return true
		}
	}
	return false
}
