// Package agent runs on each Docker server and carries out deployment steps.
package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/moby/moby/client"
)

const (
	labelManaged    = "harbour.managed"
	labelNode       = "harbour.node"
	labelApp        = "harbour.app"
	labelDeployment = "harbour.deployment"
	labelSlot       = "harbour.slot"
	labelPort       = "harbour.port" // on images
	labelBuilder    = "harbour.builder"
)

type Agent struct {
	docker    *client.Client
	control   *url.URL
	token     string
	advertise netip.Addr
	http      *http.Client
	shots     chan agentapi.ScreenshotRequest
	shooting  atomic.Bool
}

// New connects to the local Docker daemon and fails if it cannot be reached.
func New(ctx context.Context, control *url.URL, token string, advertise netip.Addr) (*Agent, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("docker client: %w", err)
	}
	a := &Agent{docker: cli, control: control, token: token, advertise: advertise, http: &http.Client{}, shots: make(chan agentapi.ScreenshotRequest, 1)}
	if err := a.Check(ctx); err != nil {
		cli.Close()
		return nil, err
	}
	return a, nil
}

// Check reports whether the Docker daemon answers.
func (a *Agent) Check(ctx context.Context) error {
	if _, err := a.docker.Ping(ctx, client.PingOptions{}); err != nil {
		return fmt.Errorf("docker is unreachable: %w", err)
	}
	return nil
}

func (a *Agent) Close() error { return a.docker.Close() }

// maxTasks lets a long build run beside deployments of other apps.
const maxTasks = 4

// Run polls for work until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { a.serveLogs(ctx) })
	wg.Go(func() { a.reportUsage(ctx) })
	wg.Go(func() { a.screenshots(ctx) })
	slots := make(chan struct{}, maxTasks)
	connected := false
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		var task agentapi.Task
		pollCtx, cancel := context.WithTimeout(ctx, agentapi.PollTimeout+15*time.Second)
		status, err := a.call(pollCtx, "/agent/v1/poll", agentapi.PollRequest{AdvertiseAddr: a.advertise.String()}, &task)
		cancel()
		if err != nil {
			<-slots
			if ctx.Err() == nil {
				slog.Warn("cannot reach the control plane", "error", err)
				connected = false
				sleep(ctx, 3*time.Second)
			}
			continue
		}
		if !connected {
			slog.Info("connected to the control plane")
			connected = true
		}
		if status == http.StatusNoContent {
			<-slots
			continue
		}
		wg.Go(func() {
			defer func() { <-slots }()
			a.runTask(ctx, task)
		})
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

var errGone = errors.New("the control plane no longer wants this step")

func (a *Agent) request(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, a.control.String()+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		if res.StatusCode == http.StatusGone {
			return nil, errGone
		}
		return nil, fmt.Errorf("%s %s: %s %s", method, path, res.Status, bytes.TrimSpace(msg))
	}
	return res, nil
}

func (a *Agent) call(ctx context.Context, path string, in, out any) (int, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	res, err := a.request(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if out != nil && res.StatusCode == http.StatusOK {
		err = json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode, err
}

// job is one running task and its unsent log lines.
type job struct {
	*Agent
	agentapi.Task
	mu    sync.Mutex
	lines []agentapi.LogLine
}

func (j *job) log(stream, format string, args ...any) {
	line := format
	if len(args) > 0 {
		line = fmt.Sprintf(format, args...)
	}
	if len(line) > 4000 {
		line = line[:4000] + "…"
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, agentapi.LogLine{Stream: stream, Line: line})
}

func (j *job) flush(ctx context.Context) (cancelled bool, err error) {
	const batch = 500
	for {
		j.mu.Lock()
		lines := j.lines[:min(batch, len(j.lines))]
		j.mu.Unlock()
		var reply agentapi.ProgressReply
		reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := j.call(reqCtx, "/agent/v1/steps/"+j.StepID+"/progress", agentapi.Progress{Attempt: j.Attempt, Lines: lines}, &reply)
		cancel()
		if err != nil {
			return false, err
		}
		j.mu.Lock()
		j.lines = j.lines[len(lines):]
		left := len(j.lines)
		j.mu.Unlock()
		if left == 0 || reply.Cancel {
			return reply.Cancel, nil
		}
	}
}

func (a *Agent) runTask(parent context.Context, task agentapi.Task) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	j := &job{Agent: a, Task: task}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			sleep(ctx, time.Second)
			if ctx.Err() != nil {
				return
			}
			switch cancelled, err := j.flush(ctx); {
			case errors.Is(err, errGone):
				cancel(errGone)
			case cancelled:
				cancel(errors.New("cancelled"))
			}
		}
	}()

	result := agentapi.Result{Attempt: task.Attempt}
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("agent crashed: %v", r)
			}
		}()
		switch {
		case task.Build != nil:
			result.Digest, err = j.build(ctx)
		case task.Start != nil:
			result.ContainerID, result.HostPort, err = j.start(ctx)
		case task.Soak != nil:
			err = j.soak(ctx)
		case task.Resize != nil:
			err = j.resize(ctx)
		case task.Retire != nil:
			err = j.retire(ctx)
		default:
			err = errors.New("this agent is too old for this step")
		}
		return err
	}()
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			err = cause
		}
		if parent.Err() != nil {
			return // shutting down: the lease expires and the step is retried
		}
		result.Error = err.Error()
	}
	cancel(nil)
	<-stopped
	if errors.Is(err, errGone) {
		return
	}
	for attempt := range 10 {
		if _, err = j.flush(parent); err == nil {
			_, err = a.call(parent, "/agent/v1/steps/"+task.StepID+"/result", result, nil)
		}
		if err == nil || errors.Is(err, errGone) || parent.Err() != nil {
			return
		}
		sleep(parent, time.Duration(attempt+1)*time.Second)
	}
	slog.Error("could not report a result", "step", task.StepID, "error", err)
}
