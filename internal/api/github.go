package api

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/rollout"
	"github.com/jackc/pgx/v5"
)

const githubCookie = "harbour_github"

type githubHandler struct {
	Deps
	auth *authHandler
}

func (h *githubHandler) register(r *gin.Engine, user *gin.RouterGroup) {
	user.GET("/github", func(c *gin.Context) {
		v, err := h.GitHub.Status(c.Request.Context(), currentUser(c).ID)
		respond(c, v, err)
	})
	user.POST("/github/link", func(c *gin.Context) {
		location, cookie, err := h.GitHub.BeginLink(currentUser(c).ID, h.auth.base(c))
		if err == nil {
			h.auth.setCookie(c, githubCookie, cookie, 10*time.Minute)
		}
		respond(c, gin.H{"url": location}, err)
	})
	user.DELETE("/github", func(c *gin.Context) { respond(c, nil, h.GitHub.Unlink(c.Request.Context(), currentUser(c).ID)) })
	user.GET("/github/repos", func(c *gin.Context) {
		v, err := h.GitHub.Repos(c.Request.Context(), currentUser(c).ID)
		respond(c, v, err)
	})
	r.GET("/auth/github/callback", h.callback)
	r.POST("/webhooks/github", h.webhook) // signed, so exempt from the origin check
}

func (h *githubHandler) callback(c *gin.Context) {
	noStore(c)
	cookie := h.auth.cookie(c, githubCookie)
	h.auth.setCookie(c, githubCookie, "", 0)
	u, err := h.Auth.Authenticate(c.Request.Context(), h.auth.cookie(c, sessionCookie))
	if err == nil {
		err = h.GitHub.FinishLink(c.Request.Context(), u.ID, cookie, c.Request.URL.Query())
	}
	if err != nil {
		slog.Warn("GitHub link failed", "error", err)
		code := "github_failed"
		if errors.Is(err, auth.ErrNoSession) {
			code = "login_expired"
		}
		c.Redirect(http.StatusSeeOther, "/account?error="+code)
		return
	}
	c.Redirect(http.StatusSeeOther, "/account")
}

func (h *githubHandler) webhook(c *gin.Context) {
	ctx := c.Request.Context()
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 26<<20)) // GitHub sends at most 25 MB
	if err != nil {
		fail(c, apperr.Invalid("cannot read the payload"))
		return
	}
	push, err := h.GitHub.ParseWebhook(c.GetHeader("X-GitHub-Event"), c.GetHeader("X-Hub-Signature-256"), body)
	if err != nil || push == nil {
		respond(c, nil, err)
		return
	}
	delivery := c.GetHeader("X-GitHub-Delivery")
	if delivery == "" {
		fail(c, apperr.Invalid("no delivery ID"))
		return
	}
	queued := 0
	err = pgx.BeginFunc(ctx, h.Rollout.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO webhook_deliveries (delivery_id) VALUES ($1) ON CONFLICT DO NOTHING`, delivery)
		if err != nil || tag.RowsAffected() == 0 { // already handled
			return err
		}
		rows, err := tx.Query(ctx, `
			SELECT a.id::text FROM apps a JOIN git_connectors c ON c.id = a.git_connector_id
			WHERE a.source_type = 'github' AND a.github_repo_id = $1 AND a.git_branch = $2 AND a.auto_deploy
			  AND a.deleting_at IS NULL AND c.unlinked_at IS NULL ORDER BY a.id`, push.RepoID, push.Branch)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, id := range ids {
			_, err := h.Rollout.Enqueue(ctx, tx, rollout.Request{AppID: id, Kind: "deploy", Trigger: "webhook", CommitSHA: push.SHA, Message: push.Message})
			var refused *apperr.Error
			if errors.As(err, &refused) { // one app's lost permission must not block the others
				slog.Warn("push not deployed", "app", id, "reason", err)
				continue
			}
			if err != nil {
				return err
			}
			queued++
		}
		return nil
	})
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"queued": queued})
}
