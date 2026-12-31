package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/rollout"
)

type appLogLine struct {
	At     time.Time `json:"at"`
	Stream string    `json:"stream"`
	Server string    `json:"server"`
	Number int       `json:"number"` // the deployment that wrote it
	Copy   int       `json:"copy"`
	Line   string    `json:"line"`
}

// logs streams what an app prints, from every server it runs on. A browser
// that reconnects starts over: "start" tells it to clear the screen.
func (h *appHandler) logs(c *gin.Context) {
	a, ok := h.app(c)
	if !ok {
		return
	}
	tail, err := strconv.Atoi(c.DefaultQuery("tail", "500"))
	if err != nil || tail < 0 || tail > 5000 {
		fail(c, apperr.Invalid("tail must be between 0 and 5000"))
		return
	}
	ctx := c.Request.Context()
	view := h.Logs.View(a.ID, tail)
	defer view.Close()

	var nodes map[string]string
	watch := func() error {
		var err error
		if nodes, err = h.Rollout.LogNodes(ctx, a.ID); err != nil {
			return err
		}
		ids := make([]string, 0, len(nodes))
		for id := range nodes {
			ids = append(ids, id)
		}
		return view.Watch(ids)
	}
	if err := watch(); err != nil {
		fail(c, err)
		return
	}
	numbers := map[string]int{}
	number := func(deployment string) int {
		n, known := numbers[deployment]
		if !known {
			if d, err := h.Rollout.Get(ctx, deployment); err == nil {
				n = d.Number
			}
			numbers[deployment] = n
		}
		return n
	}

	send := startEvents(c)
	if !send("start", gin.H{"servers": len(nodes)}) {
		return
	}
	servers, refresh, quiet := len(nodes), time.NewTicker(2*time.Second), time.Now()
	defer refresh.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-view.Ready:
			lines, skipped := view.Take()
			out := make([]appLogLine, 0, len(lines))
			for _, l := range lines {
				out = append(out, appLogLine{l.At, l.Stream, nodes[l.NodeID], number(l.DeploymentID), l.Slot + 1, l.Line})
			}
			if !send("lines", gin.H{"lines": out, "skipped": skipped}) {
				return
			}
			quiet = time.Now()
			// Gather what arrives next instead of sending line by line.
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		case <-refresh.C:
			// Signing out or losing access must end the stream.
			if _, err := h.Auth.Authenticate(ctx, h.auth.cookie(c, sessionCookie)); err != nil {
				return
			}
			if _, err := h.Apps.Get(ctx, currentUser(c), a.ID); err != nil {
				return
			}
			if err := watch(); err != nil {
				return
			}
			if len(nodes) != servers {
				if servers = len(nodes); !send("servers", gin.H{"servers": servers}) {
					return
				}
			}
			if time.Since(quiet) > 15*time.Second {
				fmt.Fprint(c.Writer, ": keep-alive\n\n")
				c.Writer.Flush()
				quiet = time.Now()
			}
		}
	}
}

// startEvents begins an event stream and returns its send function.
func startEvents(c *gin.Context) func(event string, v any) bool {
	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("X-Accel-Buffering", "no") // tells NPM's nginx not to buffer
	c.Status(http.StatusOK)
	return func(event string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		_, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event, data)
		c.Writer.Flush()
		return err == nil
	}
}

// waitLogs hands an agent the log streams somebody is waiting for.
func (h *machineHandler) waitLogs(c *gin.Context) {
	requests := h.Logs.Wait(c.Request.Context(), c.GetString("node"))
	if len(requests) == 0 {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(http.StatusOK, requests)
}

func (h *machineHandler) pushLogs(c *gin.Context) {
	var b agentapi.LogBatch
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<20)
	if err := c.ShouldBindJSON(&b); err != nil {
		fail(c, apperr.Invalid("invalid log batch"))
		return
	}
	if !h.Logs.Push(c.GetString("node"), c.Param("id"), b) {
		fail(c, rollout.ErrGone)
		return
	}
	c.Status(http.StatusNoContent)
}
