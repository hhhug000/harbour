package api

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/apps"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/hhhug000/harbour/internal/source"
	"github.com/jackc/pgx/v5"
)

type appHandler struct {
	Deps
	auth *authHandler
}

func (h *appHandler) register(r *gin.RouterGroup) {
	r.GET("/orgs", func(c *gin.Context) {
		v, err := h.Apps.Orgs(c.Request.Context(), currentUser(c))
		respond(c, v, err)
	})
	r.GET("/zone", func(c *gin.Context) {
		s := h.Settings.Get()
		c.JSON(http.StatusOK, gin.H{"zone": s.General.AppsDomain, "maxUploadMb": s.Builds.MaxUploadMB})
	})
	r.GET("/apps", func(c *gin.Context) {
		v, err := h.Apps.List(c.Request.Context(), currentUser(c))
		respond(c, v, err)
	})
	r.GET("/names/:name", func(c *gin.Context) {
		var org *string
		if v := c.Query("org"); v != "" {
			org = &v
		}
		v, err := h.Apps.TryName(c.Request.Context(), currentUser(c), org, c.Param("name"))
		respond(c, v, err)
	})
	r.POST("/apps", h.create)
	r.GET("/apps/:id", func(c *gin.Context) {
		if a, ok := h.app(c); ok {
			c.JSON(http.StatusOK, a)
		}
	})
	r.PUT("/apps/:id", h.update)
	r.DELETE("/apps/:id", h.delete)
	r.GET("/apps/:id/env", func(c *gin.Context) {
		v, err := h.Apps.EnvNames(c.Request.Context(), currentUser(c), c.Param("id"))
		respond(c, v, err)
	})
	r.PATCH("/apps/:id/env", h.changeEnv)
	r.GET("/apps/:id/screenshot", func(c *gin.Context) {
		if a, ok := h.app(c); ok {
			image, err := h.Rollout.Screenshot(c.Request.Context(), a.ID)
			if err != nil {
				fail(c, err)
				return
			}
			c.Header("Cache-Control", "private, max-age=86400") // the address changes with the picture
			c.Data(http.StatusOK, "image/jpeg", image)
		}
	})
	r.GET("/apps/:id/logs", h.logs)
	r.GET("/apps/:id/scale", func(c *gin.Context) {
		if a, ok := h.app(c); ok {
			v, err := h.Rollout.Scale(c.Request.Context(), a.ID, currentUser(c).IsAdmin)
			respond(c, v, err)
		}
	})
	r.GET("/apps/:id/deployments", func(c *gin.Context) {
		if a, ok := h.app(c); ok {
			v, err := h.Rollout.List(c.Request.Context(), a.ID)
			respond(c, v, err)
		}
	})
	r.POST("/apps/:id/deploy", func(c *gin.Context) {
		if a, ok := h.app(c); ok {
			h.submit(c, rollout.Request{AppID: a.ID, Kind: "deploy"})
		}
	})
	r.POST("/apps/:id/upload", h.upload)
	r.GET("/deployments/:id", func(c *gin.Context) {
		if d, ok := h.deployment(c); ok {
			steps, err := h.Rollout.Steps(c.Request.Context(), d.ID)
			respond(c, gin.H{"deployment": d, "steps": steps}, err)
		}
	})
	r.POST("/deployments/:id/cancel", func(c *gin.Context) {
		if d, ok := h.deployment(c); ok {
			respond(c, nil, h.Rollout.Cancel(c.Request.Context(), d.ID))
		}
	})
	r.POST("/deployments/:id/redeploy", func(c *gin.Context) {
		if d, ok := h.deployment(c); ok {
			h.submit(c, rollout.Request{AppID: d.AppID, Kind: "redeploy", FromID: d.ID})
		}
	})
	r.GET("/deployments/:id/events", h.events)
}

func bind(c *gin.Context, out any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if err := json.NewDecoder(c.Request.Body).Decode(out); err != nil {
		fail(c, apperr.Invalid("the request is not valid JSON for this endpoint"))
		return false
	}
	return true
}

func (h *appHandler) app(c *gin.Context) (apps.App, bool) {
	a, err := h.Apps.Get(c.Request.Context(), currentUser(c), c.Param("id"))
	if err != nil {
		fail(c, err)
	}
	return a, err == nil
}

// deployment loads a deployment only if the user may see its app.
func (h *appHandler) deployment(c *gin.Context) (rollout.Deployment, bool) {
	d, err := h.Rollout.Get(c.Request.Context(), c.Param("id"))
	if err == nil {
		_, err = h.Apps.Get(c.Request.Context(), currentUser(c), d.AppID)
	}
	if err != nil {
		fail(c, err)
	}
	return d, err == nil
}

func (h *appHandler) submit(c *gin.Context, r rollout.Request) {
	user := currentUser(c)
	r.Trigger, r.UserID = "manual", &user.ID
	id, err := h.Rollout.Submit(c.Request.Context(), r)
	respond(c, gin.H{"id": id}, err)
}

func (h *appHandler) create(c *gin.Context) {
	var req apps.CreateRequest
	if bind(c, &req) {
		id, err := h.Apps.Create(c.Request.Context(), currentUser(c), req)
		respond(c, gin.H{"id": id}, err)
	}
}

func (h *appHandler) update(c *gin.Context) {
	var req apps.UpdateRequest
	if bind(c, &req) {
		respond(c, nil, h.Apps.Update(c.Request.Context(), currentUser(c), c.Param("id"), req))
	}
}

func (h *appHandler) delete(c *gin.Context) {
	if a, ok := h.app(c); ok {
		user := currentUser(c)
		id, err := h.Rollout.Delete(c.Request.Context(), a.ID, &user.ID)
		respond(c, gin.H{"id": id}, err)
	}
}

func (h *appHandler) changeEnv(c *gin.Context) {
	var req struct {
		Set    map[string]string `json:"set"`
		Remove []string          `json:"remove"`
	}
	if bind(c, &req) {
		respond(c, nil, h.Apps.ChangeEnv(c.Request.Context(), currentUser(c), c.Param("id"), req.Set, req.Remove))
	}
}

// upload takes the ZIP as the request body, checks it and queues it.
func (h *appHandler) upload(c *gin.Context) {
	a, ok := h.app(c)
	if !ok {
		return
	}
	if a.SourceType != "zip" {
		fail(c, apperr.Conflict("this app is not deployed from ZIP files"))
		return
	}
	ctx := c.Request.Context()
	// Refuse before accepting a large body.
	if err := h.checkName(c, a); err != nil {
		fail(c, err)
		return
	}
	b := h.Settings.Get().Builds
	tmp, err := os.CreateTemp(filepath.Join(h.Rollout.DataDir, "sources"), "upload-")
	if err != nil {
		fail(c, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	size, err := io.Copy(tmp, http.MaxBytesReader(c.Writer, c.Request.Body, b.MaxUploadMB<<20))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		err = apperr.New(http.StatusRequestEntityTooLarge, "the file is larger than %d MB", b.MaxUploadMB)
	}
	if err == nil {
		if err = source.CheckZip(tmp, size, source.Limits{Bytes: b.MaxSourceMB << 20, Files: b.MaxSourceFiles}); errors.Is(err, source.ErrBadZip) || errors.Is(err, zip.ErrFormat) {
			err = apperr.Invalid("%v", err)
		}
	}
	if err != nil {
		fail(c, err)
		return
	}
	user := currentUser(c)
	var id string
	err = pgx.BeginFunc(ctx, h.Rollout.Pool, func(tx pgx.Tx) error {
		if id, err = h.Rollout.Enqueue(ctx, tx, rollout.Request{AppID: a.ID, Kind: "deploy", Trigger: "upload", UserID: &user.ID, Upload: true}); err != nil {
			return err
		}
		return os.Rename(tmp.Name(), h.Rollout.UploadPath(id)) // before the job becomes visible
	})
	respond(c, gin.H{"id": id}, err)
}

func (h *appHandler) checkName(c *gin.Context, a apps.App) error {
	return pgx.BeginFunc(c.Request.Context(), h.Rollout.Pool, func(tx pgx.Tx) error {
		return h.Apps.CheckName(c.Request.Context(), tx, a.OwnerUserID, a.OwnerOrgID, a.Subdomain, a.ID)
	})
}

// events streams the log and the state of a deployment. Browsers reconnect by
// themselves and send Last-Event-ID, so no line is lost or repeated.
func (h *appHandler) events(c *gin.Context) {
	d, ok := h.deployment(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("X-Accel-Buffering", "no") // tells NPM's nginx not to buffer
	c.Status(http.StatusOK)

	after, _ := strconv.ParseInt(c.GetHeader("Last-Event-ID"), 10, 64)
	send := func(event, id string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if id != "" {
			id = "id: " + id + "\n"
		}
		_, err = fmt.Fprintf(c.Writer, "%sevent: %s\ndata: %s\n\n", id, event, data)
		c.Writer.Flush()
		return err == nil
	}
	var last string
	quiet := time.Now()
	for {
		// Read the state first: once it is final, no later log line can be missed.
		d, err := h.Rollout.Get(ctx, d.ID)
		if errors.Is(err, apperr.NotFound) { // a finished teardown removes everything
			send("done", "", gin.H{"deleted": true})
			return
		}
		if err != nil {
			return
		}
		steps, err := h.Rollout.Steps(ctx, d.ID)
		if err != nil {
			return
		}
		for {
			lines, err := h.Rollout.Logs(ctx, d.ID, after)
			if err != nil {
				return
			}
			for _, l := range lines {
				if !send("log", strconv.FormatInt(l.ID, 10), l) {
					return
				}
				after, quiet = l.ID, time.Now()
			}
			if len(lines) < 1000 {
				break
			}
		}
		state := gin.H{"deployment": d, "steps": steps}
		if raw, _ := json.Marshal(state); string(raw) != last {
			if !send("state", "", state) {
				return
			}
			last, quiet = string(raw), time.Now()
		}
		if d.FinishedAt != nil {
			send("done", "", gin.H{"deleted": false})
			return
		}
		if time.Since(quiet) > 15*time.Second {
			fmt.Fprint(c.Writer, ": keep-alive\n\n")
			c.Writer.Flush()
			quiet = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(400 * time.Millisecond):
		}
	}
}
