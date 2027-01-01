package api

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/apps"
)

// machineHandler serves agents and the router, which use bearer tokens.
type machineHandler struct{ Deps }

func (h *machineHandler) register(r *gin.Engine) {
	r.GET("/router/v1/routes", h.routes)
	a := r.Group("/agent/v1", h.requireNode)
	a.POST("/poll", h.poll)
	a.POST("/usage", h.usage)
	a.POST("/screenshots", h.screenshot)
	a.POST("/logs", h.waitLogs)
	a.POST("/logs/:id", h.pushLogs)
	a.POST("/steps/:id/progress", h.progress)
	a.POST("/steps/:id/result", h.result)
	a.GET("/steps/:id/source", h.source)
}

func bearer(c *gin.Context) string {
	token, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	return token
}

func (h *machineHandler) routes(c *gin.Context) {
	if h.RouterToken == "" || subtle.ConstantTimeCompare([]byte(bearer(c)), []byte(h.RouterToken)) != 1 {
		fail(c, apperr.New(http.StatusUnauthorized, "unknown router token"))
		return
	}
	v, err := h.Rollout.WaitRoutes(c.Request.Context(), c.Query("version"))
	if c.Request.Context().Err() == nil {
		respond(c, v, err)
	}
}

func (h *machineHandler) requireNode(c *gin.Context) {
	id, err := h.Apps.AuthenticateNode(c.Request.Context(), bearer(c))
	if errors.Is(err, apps.ErrBadToken) {
		err = apperr.New(http.StatusUnauthorized, "unknown agent token")
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.Set("node", id)
}

func (h *machineHandler) poll(c *gin.Context) {
	ctx, node := c.Request.Context(), c.GetString("node")
	var req agentapi.PollRequest
	if !bind(c, &req) {
		return
	}
	addr, err := netip.ParseAddr(req.AdvertiseAddr)
	if err != nil {
		fail(c, apperr.Invalid("invalid advertise address"))
		return
	}
	if err := h.Apps.SetNodeAddr(ctx, node, addr); err != nil {
		fail(c, err)
		return
	}
	for deadline := time.Now().Add(agentapi.PollTimeout); time.Now().Before(deadline); {
		task, err := h.Rollout.NextTask(ctx, node)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fail(c, err)
			return
		}
		if task != nil {
			c.JSON(http.StatusOK, task)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	c.Status(http.StatusNoContent)
}

func (h *machineHandler) usage(c *gin.Context) {
	var r agentapi.UsageReport
	if bind(c, &r) {
		ctx, reply := c.Request.Context(), agentapi.UsageReply{NodeID: c.GetString("node")}
		err := h.Rollout.Record(ctx, reply.NodeID, r)
		if err == nil && r.Idle {
			reply.Screenshot, err = h.Rollout.WantScreenshot(ctx, reply.NodeID)
		}
		respond(c, reply, err)
	}
}

func (h *machineHandler) screenshot(c *gin.Context) {
	var s agentapi.Screenshot
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*agentapi.MaxScreenshot)
	if bind(c, &s) {
		respond(c, nil, h.Rollout.SaveScreenshot(c.Request.Context(), c.GetString("node"), s))
	}
}

func (h *machineHandler) progress(c *gin.Context) {
	var p agentapi.Progress
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20)
	if err := c.ShouldBindJSON(&p); err != nil {
		fail(c, apperr.Invalid("invalid progress"))
		return
	}
	cancel, err := h.Rollout.Progress(c.Request.Context(), c.GetString("node"), c.Param("id"), p)
	respond(c, agentapi.ProgressReply{Cancel: cancel}, err)
}

func (h *machineHandler) result(c *gin.Context) {
	var r agentapi.Result
	if bind(c, &r) {
		respond(c, nil, h.Rollout.Complete(c.Request.Context(), c.GetString("node"), c.Param("id"), r))
	}
}

func (h *machineHandler) source(c *gin.Context) {
	attempt, _ := strconv.Atoi(c.Query("attempt"))
	f, err := h.Rollout.Source(c.Request.Context(), c.GetString("node"), c.Param("id"), attempt)
	if err != nil {
		fail(c, err)
		return
	}
	defer f.Close()
	c.Header("Content-Type", "application/gzip")
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, f)
}
