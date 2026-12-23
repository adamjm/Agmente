package mcpclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxHeaderBytes caps the response headers of one reply.
const maxHeaderBytes = 64 << 10

// httpTransport speaks MCP streamable HTTP: one POST per message. A reply is either one JSON object
// or an SSE stream that ends with the reply. Redirects are not followed.
type httpTransport struct {
	endpoint string
	headers  []Header
	client   *http.Client
	maxBytes int
	session  string // Mcp-Session-Id from the server, sent back on each request
	badErr   error  // set when the endpoint is refused
}

func newHTTPTransport(endpoint string, headers []Header, maxBytes int) *httpTransport {
	t := &httpTransport{endpoint: endpoint, headers: headers, maxBytes: maxBytes}
	rt := http.DefaultTransport.(*http.Transport).Clone()
	rt.MaxResponseHeaderBytes = maxHeaderBytes // the default is 10 MiB
	t.client = &http.Client{Transport: rt, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse // a 3xx answer is an error, not a second URL to trust
	}}
	t.badErr = checkEndpoint(endpoint)
	return t
}

// checkEndpoint accepts https, and http to a loopback host only (the rule of D-019 for the MCP list).
func checkEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return ErrTransport
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if strings.EqualFold(u.Hostname(), "localhost") {
			return nil
		}
		if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return ErrTransport
}

// limitedReader fails once more than max bytes have been read.
type limitedReader struct {
	r     io.Reader
	max   int
	total int
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.total += n
	if l.total > l.max {
		return 0, ErrTooLarge
	}
	return n, err
}

func (t *httpTransport) post(ctx context.Context, body []byte, version string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrTransport
	}
	t.decorate(req, version)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	return t.client.Do(req)
}

// decorate adds the configured headers first, so the standard ones cannot be overridden by them.
func (t *httpTransport) decorate(req *http.Request, version string) {
	for _, h := range t.headers {
		req.Header.Set(h.Name, h.Value)
	}
	if t.session != "" {
		req.Header.Set("Mcp-Session-Id", t.session)
	}
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
	}
}

func (t *httpTransport) roundTrip(ctx context.Context, body []byte, id int64, version string) (rpcReply, error) {
	if t.badErr != nil {
		return rpcReply{}, t.badErr
	}
	resp, err := t.post(ctx, body, version)
	if err != nil {
		return rpcReply{}, err
	}
	defer resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		t.session = s
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return rpcReply{}, &Error{Kind: KindHTTP, Code: resp.StatusCode}
	}
	lim := &limitedReader{r: resp.Body, max: t.maxBytes}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mediaType == "text/event-stream" {
		return readSSE(lim, id)
	}
	data, err := io.ReadAll(lim)
	if err != nil {
		return rpcReply{}, err
	}
	return decodeReply(data, id)
}

func (t *httpTransport) notify(ctx context.Context, body []byte, version string) error {
	if t.badErr != nil {
		return t.badErr
	}
	resp, err := t.post(ctx, body, version)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		t.session = s
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &Error{Kind: KindHTTP, Code: resp.StatusCode}
	}
	_, err = io.Copy(io.Discard, &limitedReader{r: resp.Body, max: t.maxBytes})
	return err
}

func (t *httpTransport) dead() bool { return false }

// close ends the server's session with DELETE, when it gave one. The answer is not checked.
func (t *httpTransport) close() {
	defer t.client.CloseIdleConnections()
	if t.session == "" || t.badErr != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.endpoint, nil)
	if err != nil {
		return
	}
	t.decorate(req, "")
	if resp, err := t.client.Do(req); err == nil {
		_ = resp.Body.Close()
	}
}

// decodeReply reads one JSON-RPC object. A reply with another id, or a batch, is a protocol error.
func decodeReply(data []byte, id int64) (rpcReply, error) {
	msg, err := object(data)
	if err != nil {
		return rpcReply{}, err
	}
	// A message with a method is a request or a notification from the server, never our reply.
	if _, ok := msg["method"]; ok || string(msg["id"]) != strconv.FormatInt(id, 10) {
		return rpcReply{}, ErrProtocol
	}
	return replyOf(msg)
}

// replyOf takes the result or the error from a reply object. A reply needs one of them.
func replyOf(msg map[string]json.RawMessage) (rpcReply, error) {
	reply := rpcReply{Result: msg["result"]}
	if field(msg, "error", &reply.Error) != nil || (reply.Error == nil && reply.Result == nil) {
		return rpcReply{}, ErrProtocol
	}
	return reply, nil
}

// readSSE reads events until one carries the reply to id. Other events (notifications, replies to
// other ids) are skipped. A stream that ends first is a protocol error.
func readSSE(r io.Reader, id int64) (rpcReply, error) {
	br := bufio.NewReader(r)
	var data []string
	for {
		line, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return rpcReply{}, err
		}
		eof := err == io.EOF
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
		if line == "" || eof {
			if len(data) > 0 {
				if reply, err := decodeReply([]byte(strings.Join(data, "\n")), id); err == nil {
					return reply, nil
				}
				data = nil
			}
		}
		if eof {
			return rpcReply{}, ErrProtocol
		}
	}
}
