package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type client struct {
	url, token string
	http       *http.Client
}

func newClient(server, token string) *client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	return &client{url: server, token: token, http: &http.Client{
		// A redirect could carry the token elsewhere, and the API has none.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if host, port, err := net.SplitHostPort(addr); err == nil && strings.HasSuffix(host, ".localhost") {
					addr = net.JoinHostPort("localhost", port) // not every system resolves these names
				}
				return dialer.DialContext(ctx, network, addr)
			},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 2 * time.Minute, // an upload is checked before the answer
		},
	}}
}

// apiError is an answer other than success.
type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return e.Message }

func hasStatus(err error, status int) bool {
	var e *apiError
	return errors.As(err, &e) && e.Status == status
}

func (c *client) request(ctx context.Context, method, path string, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+"/api"+path, body)
	if err != nil {
		return nil, err
	}
	if size > 0 {
		req.ContentLength = size
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var e *url.Error
		if errors.As(err, &e) {
			err = e.Err
		}
		return nil, fmt.Errorf("cannot reach %s: %w", c.url, err)
	}
	if res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	var answer struct{ Error string }
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	json.Unmarshal(raw, &answer)
	switch {
	case res.StatusCode == http.StatusUnauthorized && c.token != "":
		answer.Error = "you are no longer signed in; run: harbour login " + c.url
	case answer.Error == "" && res.StatusCode == http.StatusRequestEntityTooLarge:
		answer.Error = "the proxy in front of Harbour refuses uploads of this size; raise its limit (client_max_body_size in Nginx)"
	case answer.Error == "":
		answer.Error = fmt.Sprintf("%s answered %s", c.url, res.Status)
	}
	return nil, &apiError{res.StatusCode, answer.Error}
}

func (c *client) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var body io.Reader
	header := http.Header{}
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body, header["Content-Type"] = bytes.NewReader(raw), []string{"application/json"}
	}
	res, err := c.request(ctx, method, path, body, 0, header)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil || res.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("%s is not a Harbour, or one without support for this command", c.url)
	}
	return nil
}

// errDone ends a stream from inside its handler.
var errDone = errors.New("done")

// stream reads server-sent events until handle returns an error. It connects
// again by itself after the connection is lost.
func (c *client) stream(ctx context.Context, path string, handle func(event string, data []byte) error) error {
	lastID, failures := "", 0
	for {
		header := http.Header{"Accept": {"text/event-stream"}}
		if lastID != "" {
			header.Set("Last-Event-ID", lastID)
		}
		res, err := c.request(ctx, http.MethodGet, path, nil, 0, header)
		var refused *apiError
		if errors.As(err, &refused) && refused.Status < 500 {
			return err
		}
		if err == nil {
			var got bool
			got, err = readEvents(res.Body, &lastID, handle)
			res.Body.Close()
			if errors.Is(err, errDone) {
				return nil
			}
			var stop *handlerError
			if errors.As(err, &stop) {
				return stop.err
			}
			if got {
				failures = 0
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if failures++; failures > 10 {
			return fmt.Errorf("the connection to %s keeps failing: %w", c.url, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(time.Duration(failures)*time.Second, 5*time.Second)):
		}
	}
}

type handlerError struct{ err error }

func (e *handlerError) Error() string { return e.err.Error() }

func readEvents(r io.Reader, lastID *string, handle func(event string, data []byte) error) (got bool, err error) {
	br := bufio.NewReader(r)
	var event, id string
	var data []byte
	for {
		line, err := br.ReadString('\n')
		if err != nil { // an event without its closing empty line is incomplete
			return got, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if data != nil {
				got = true
				if err := handle(event, data); errors.Is(err, errDone) {
					return got, err
				} else if err != nil {
					return got, &handlerError{err}
				}
				if id != "" {
					*lastID = id
				}
			}
			event, id, data = "", "", nil
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "id":
			id = value
		case "data":
			if data != nil {
				data = append(data, '\n')
			}
			data = append(data, value...)
		}
	}
}
