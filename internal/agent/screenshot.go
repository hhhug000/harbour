package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const (
	browserImage    = "chromedp/headless-shell:160.0.8195.45"
	labelScreenshot = "harbour.screenshot"
)

// errNoPage means that the app works but has nothing to look at.
var errNoPage = errors.New("no page to show")

// screenshots takes the requested pictures one at a time.
func (a *Agent) screenshots(ctx context.Context) {
	for {
		var r agentapi.ScreenshotRequest
		select {
		case <-ctx.Done():
			return
		case r = <-a.shots:
		}
		shotCtx, cancel := context.WithTimeout(ctx, 5*time.Minute) // the first one pulls the browser
		image, err := a.screenshot(shotCtx, r)
		cancel()
		if err == nil || errors.Is(err, errNoPage) {
			callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, err = a.call(callCtx, "/agent/v1/screenshots", agentapi.Screenshot{AppID: r.AppID, DeploymentID: r.DeploymentID, Image: image}, nil)
			cancel()
		}
		if err != nil && ctx.Err() == nil { // the control plane asks again
			slog.Warn("cannot take a screenshot", "app", r.AppID, "error", err)
		}
		a.shooting.Store(false)
	}
}

func (a *Agent) screenshot(ctx context.Context, r agentapi.ScreenshotRequest) ([]byte, error) {
	page, err := url.Parse(r.URL)
	if err != nil {
		return nil, err
	}
	j := &job{Agent: a}
	if err := j.removeAll(ctx, labelScreenshot, labelNode+"="+r.NodeID); err != nil { // from an interrupted attempt
		return nil, err
	}
	if err := j.ensureImage(ctx, browserImage, agentapi.Credentials{}); err != nil {
		return nil, err
	}
	res, err := a.docker.ContainerInspect(ctx, r.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	var target netip.AddrPort
	for name, n := range res.Container.NetworkSettings.Networks {
		for port := range res.Container.HostConfig.PortBindings {
			if name == "harbour-app-"+r.AppID && n.IPAddress.IsValid() {
				target = netip.AddrPortFrom(n.IPAddress, port.Num())
			}
		}
	}
	if !target.IsValid() {
		return nil, errors.New("the app has no address")
	}
	// The browser opens the public address but talks to the container, so this
	// works before DNS does, and on a laptop.
	inside := *page
	inside.Scheme = "http"
	image, err := j.browse(ctx, r, inside.String(), page.Scheme, fmt.Sprintf("MAP %s %s", page.Hostname(), target))
	if err != nil && !errors.Is(err, errNoPage) && page.Scheme == "https" && ctx.Err() == nil {
		// Some apps and domains insist on HTTPS, which only the proxy speaks.
		image, err = j.browse(ctx, r, page.String(), page.Scheme, "")
	}
	return image, err
}

// browse opens a page in a throwaway browser that has no access to this server.
func (j *job) browse(parent context.Context, r agentapi.ScreenshotRequest, address, scheme, resolve string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	// The debugging pipe is file descriptors 3 and 4: join it to the container's
	// own input and output, so that no port has to be open.
	command := `exec /headless-shell/headless-shell "$@" 3<&0 4>&1 >/dev/null 2>&1 </dev/null`
	args := []string{"--remote-debugging-pipe", "--no-sandbox", "--disable-gpu", "--hide-scrollbars", "--mute-audio", "--user-data-dir=/tmp/profile"}
	if resolve != "" {
		args = append(args, "--host-resolver-rules="+resolve)
	}
	pids := int64(256)
	created, err := j.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image: browserImage, Entrypoint: []string{"/bin/sh", "-c", command, "sh"}, Cmd: args,
			User: "65534:65534", Env: []string{"HOME=/tmp"}, OpenStdin: true, StdinOnce: true, AttachStdin: true, AttachStdout: true,
			Labels: map[string]string{labelScreenshot: "", labelNode: r.NodeID},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode("harbour-app-" + r.AppID),
			CapDrop:     []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}, ShmSize: 256 << 20,
			LogConfig: container.LogConfig{Type: "none"},
			Resources: container.Resources{Memory: 768 << 20, MemorySwap: 768 << 20, NanoCPUs: 1e9, PidsLimit: &pids},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create browser: %w", err)
	}
	defer j.remove(created.ID)
	pipe, err := j.docker.ContainerAttach(ctx, created.ID, client.ContainerAttachOptions{Stream: true, Stdin: true, Stdout: true})
	if err != nil {
		return nil, fmt.Errorf("attach to browser: %w", err)
	}
	defer pipe.Close()
	if _, err := j.docker.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return nil, fmt.Errorf("start browser: %w", err)
	}
	out, in := io.Pipe()
	defer out.Close()
	go func() {
		_, err := stdcopy.StdCopy(in, io.Discard, pipe.Reader)
		in.CloseWithError(errors.Join(io.EOF, err))
	}()
	b := newBrowser(ctx, pipe.Conn, out)
	image, err := b.capture(ctx, address, scheme)
	if err != nil && ctx.Err() != nil && parent.Err() == nil {
		err = errors.New("the page took too long")
	}
	return image, err
}

// browser speaks the Chrome DevTools Protocol: JSON messages that end in NUL.
type browser struct {
	in      io.Writer
	session string
	id      int
	events  chan message
}

type message struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func newBrowser(ctx context.Context, in io.Writer, out io.Reader) *browser {
	b := &browser{in: in, events: make(chan message, 64)}
	go func() {
		defer close(b.events)
		for r := bufio.NewReaderSize(io.LimitReader(out, 256<<20), 64<<10); ; {
			raw, err := r.ReadBytes(0)
			if err != nil {
				return
			}
			var m message
			if json.Unmarshal(raw[:len(raw)-1], &m) != nil {
				return
			}
			select {
			case b.events <- m:
			case <-ctx.Done():
				return
			}
		}
	}()
	return b
}

func (b *browser) send(method string, params any) error {
	b.id++
	raw, err := json.Marshal(struct {
		ID        int    `json:"id"`
		Method    string `json:"method"`
		Params    any    `json:"params"`
		SessionID string `json:"sessionId,omitempty"`
	}{b.id, method, params, b.session})
	if err == nil {
		_, err = b.in.Write(append(raw, 0))
	}
	return err
}

// next returns the next message, or false once ctx ends.
func (b *browser) next(ctx context.Context) (message, bool, error) {
	select {
	case <-ctx.Done():
		return message{}, false, nil
	case m, open := <-b.events:
		if !open {
			return m, false, errors.New("the browser stopped")
		}
		if m.Method == "Page.javascriptDialogOpening" { // it would block the page
			b.send("Page.handleJavaScriptDialog", map[string]any{"accept": false})
		}
		return m, true, nil
	}
}

// call runs a command. on sees the events that arrive before its answer.
func (b *browser) call(ctx context.Context, method string, params, result any, on func(message)) error {
	if err := b.send(method, params); err != nil {
		return err
	}
	for id := b.id; ; {
		m, ok, err := b.next(ctx)
		switch {
		case err != nil:
			return err
		case !ok:
			return ctx.Err()
		case m.ID == id && m.Error != nil:
			return fmt.Errorf("%s: %s", method, m.Error.Message)
		case m.ID == id && result != nil:
			return json.Unmarshal(m.Result, result)
		case m.ID == id:
			return nil
		case m.Method != "" && on != nil:
			on(m)
		}
	}
}

type params = map[string]any

func (b *browser) capture(ctx context.Context, address, scheme string) ([]byte, error) {
	var target struct{ TargetID string }
	if err := b.call(ctx, "Target.createTarget", params{"url": "about:blank"}, &target, nil); err != nil {
		return nil, err
	}
	var attached struct{ SessionID string }
	if err := b.call(ctx, "Target.attachToTarget", params{"targetId": target.TargetID, "flatten": true}, &attached, nil); err != nil {
		return nil, err
	}
	b.session = attached.SessionID
	for _, c := range []struct {
		method string
		params params
	}{
		{"Page.enable", params{}},
		{"Page.setLifecycleEventsEnabled", params{"enabled": true}},
		{"Network.enable", params{}},
		{"Network.setExtraHTTPHeaders", params{"headers": params{"X-Forwarded-Proto": scheme}}},
		{"Emulation.setDeviceMetricsOverride", params{"width": 1280, "height": 800, "deviceScaleFactor": 1, "mobile": false}},
	} {
		if err := b.call(ctx, c.method, c.params, nil, nil); err != nil {
			return nil, err
		}
	}

	status, kind, idle, frame := 0.0, "", false, ""
	watch := func(m message) {
		switch m.Method {
		case "Network.responseReceived":
			var p struct {
				Type, FrameID string
				Response      struct {
					Status   float64
					MimeType string
				}
			}
			if json.Unmarshal(m.Params, &p) == nil && p.Type == "Document" && (frame == "" || p.FrameID == frame) {
				frame, status, kind, idle = p.FrameID, p.Response.Status, p.Response.MimeType, false
			}
		case "Page.lifecycleEvent":
			var p struct{ Name, FrameID string }
			if json.Unmarshal(m.Params, &p) == nil && p.FrameID == frame && p.Name == "networkIdle" {
				idle = true
			}
		}
	}
	var opened struct{ ErrorText string }
	if err := b.call(ctx, "Page.navigate", params{"url": address}, &opened, watch); err != nil {
		return nil, err
	}
	if opened.ErrorText != "" {
		return nil, fmt.Errorf("open %s: %s", address, opened.ErrorText)
	}
	watchFor := func(d time.Duration, done func() bool) error {
		c, cancel := context.WithTimeout(ctx, d)
		defer cancel()
		for !done() {
			m, ok, err := b.next(c)
			if err != nil || !ok {
				return err
			}
			watch(m)
		}
		return nil
	}
	// A page that never stops loading is shown as it is after a while. The
	// extra moment is for pages that fade in.
	if err := watchFor(12*time.Second, func() bool { return idle }); err != nil {
		return nil, err
	}
	if err := watchFor(1500*time.Millisecond, func() bool { return false }); err != nil {
		return nil, err
	}
	if status >= 400 || (kind != "text/html" && kind != "application/xhtml+xml") {
		return nil, errNoPage
	}
	for quality := 85; quality > 30; quality -= 25 {
		var shot struct{ Data []byte }
		if err := b.call(ctx, "Page.captureScreenshot", params{"format": "jpeg", "quality": quality}, &shot, nil); err != nil {
			return nil, err
		}
		if len(shot.Data) > 0 && len(shot.Data) <= agentapi.MaxScreenshot {
			return shot.Data, nil
		}
	}
	return nil, errors.New("the screenshot is too large")
}
