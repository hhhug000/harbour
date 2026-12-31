package agent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// serveLogs streams app output for as long as somebody watches it.
func (a *Agent) serveLogs(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for ctx.Err() == nil {
		var requests []agentapi.LogRequest
		pollCtx, cancel := context.WithTimeout(ctx, agentapi.PollTimeout+15*time.Second)
		_, err := a.call(pollCtx, "/agent/v1/logs", struct{}{}, &requests)
		cancel()
		if err != nil {
			sleep(ctx, 3*time.Second) // Run reports connection problems
			continue
		}
		for _, r := range requests {
			wg.Go(func() {
				if err := a.streamLogs(ctx, r); err != nil && ctx.Err() == nil {
					slog.Warn("log stream ended", "app", r.AppID, "error", err)
				}
			})
		}
	}
}

const maxPending = 5000

// logStream gathers the lines of all containers of an app.
type logStream struct {
	mu      sync.Mutex
	lines   []agentapi.AppLogLine
	skipped int
}

func (s *logStream) add(l agentapi.AppLogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lines) >= maxPending {
		s.skipped++
		return
	}
	s.lines = append(s.lines, l)
}

func (s *logStream) take(limit int) agentapi.LogBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := min(limit, len(s.lines))
	b := agentapi.LogBatch{Lines: s.lines[:n:n]}
	s.lines = s.lines[n:]
	if len(s.lines) == 0 {
		b.Skipped, s.skipped = s.skipped, 0
	}
	return b
}

func (a *Agent) streamLogs(parent context.Context, r agentapi.LogRequest) error {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	s := &logStream{}
	seen := map[string]bool{}
	first, sent, listed := true, time.Now(), time.Time{}
	failures := 0
	for ctx.Err() == nil {
		if time.Since(listed) > 2*time.Second { // a deployment brings new containers
			list, err := a.docker.ContainerList(ctx, client.ContainerListOptions{All: true,
				Filters: client.Filters{}.Add("label", labelManaged, labelNode+"="+r.NodeID, labelApp+"="+r.AppID)})
			if err != nil {
				return err
			}
			listed = time.Now()
			for _, c := range list.Items {
				if seen[c.ID] {
					continue
				}
				seen[c.ID] = true
				tail := "all"
				if first && r.Since.IsZero() {
					tail = strconv.Itoa(r.Tail)
				}
				wg.Go(func() { a.followContainer(ctx, c.ID, c.Labels, tail, r.Since, s) })
			}
			first = false
		}
		batch := s.take(500)
		if len(batch.Lines) > 0 || batch.Skipped > 0 || time.Since(sent) > 5*time.Second {
			callCtx, stop := context.WithTimeout(ctx, 10*time.Second)
			_, err := a.call(callCtx, "/agent/v1/logs/"+r.ID, batch, nil)
			stop()
			if errors.Is(err, errGone) {
				return nil // nobody is watching
			}
			if err != nil { // the control plane hands the stream out again
				if failures++; failures == 3 {
					return err
				}
				sleep(ctx, time.Second)
			} else {
				failures = 0
			}
			sent = time.Now()
		}
		if len(batch.Lines) < 500 {
			sleep(ctx, 300*time.Millisecond)
		}
	}
	return nil
}

func (a *Agent) followContainer(ctx context.Context, id string, labels map[string]string, tail string, since time.Time, s *logStream) {
	slot, _ := strconv.Atoi(labels[labelSlot])
	opts := client.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Follow: true, Timestamps: true, Tail: tail}
	if !since.IsZero() {
		opts.Since = since.Format(time.RFC3339Nano)
	}
	logs, err := a.docker.ContainerLogs(ctx, id, opts)
	if err != nil {
		return // removed meanwhile
	}
	defer logs.Close()
	var wg sync.WaitGroup
	defer wg.Wait()
	reader := func(stream string) *io.PipeWriter {
		pr, pw := io.Pipe()
		wg.Go(func() {
			defer pr.Close()
			r := bufio.NewReaderSize(pr, 16<<10)
			for {
				raw, more, err := r.ReadLine()
				if err != nil {
					return
				}
				line := string(raw)
				for more && err == nil { // keep only the start of a huge line
					_, more, err = r.ReadLine()
				}
				stamp, text, _ := strings.Cut(line, " ")
				at, err := time.Parse(time.RFC3339Nano, stamp)
				if err != nil || !at.After(since) {
					continue
				}
				s.add(agentapi.AppLogLine{At: at, Stream: stream, DeploymentID: labels[labelDeployment], Slot: slot, Line: strings.ToValidUTF8(strings.TrimSuffix(text, "\r"), "?")})
			}
		})
		return pw
	}
	out, errOut := reader("stdout"), reader("stderr")
	_, err = stdcopy.StdCopy(out, errOut, logs)
	out.CloseWithError(errors.Join(io.EOF, err))
	errOut.CloseWithError(errors.Join(io.EOF, err))
}
