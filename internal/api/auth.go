package api

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/apperr"
	"github.com/hhhug000/harbour/internal/auth"
	"github.com/hhhug000/harbour/internal/settings"
)

type authHandler struct {
	svc      *auth.Service
	settings *settings.Store
}

// base is the dashboard address this browser uses: the one in the settings,
// or the one from the stack, which keeps working after a change.
func (h *authHandler) base(c *gin.Context) string {
	if u, err := url.Parse(h.settings.InitialURL()); err == nil && strings.EqualFold(c.Request.Host, u.Host) {
		return h.settings.InitialURL()
	}
	return h.settings.Get().General.PublicURL
}

func (h *authHandler) secure(c *gin.Context) bool { return strings.HasPrefix(h.base(c), "https://") }

// register adds the login routes and returns the group for signed-in users.
func (h *authHandler) register(r *gin.Engine, api *gin.RouterGroup) *gin.RouterGroup {
	r.GET("/auth/login/:provider", h.login)
	r.GET("/auth/callback/:provider", h.callback)

	api.GET("/auth/providers", func(c *gin.Context) { c.JSON(http.StatusOK, h.svc.Providers()) })

	r.POST("/api/cli/token", noStore, h.collectCLI) // for the command, which has no session yet

	user := api.Group("", h.requireUser)
	user.GET("/me", func(c *gin.Context) { c.JSON(http.StatusOK, currentUser(c)) })
	user.POST("/logout", h.logout)

	account := user.Group("", dashboardOnly)
	account.GET("/identities", h.identities)
	account.POST("/identities/link/:provider", h.link)
	account.DELETE("/identities/:id", h.unlink)
	account.GET("/sessions", h.sessions)
	account.DELETE("/sessions/:id", h.revokeSession)
	account.POST("/cli/approve", h.approveCLI)
	return user
}

func (h *authHandler) setCookie(c *gin.Context, name, value string, age time.Duration) {
	if h.secure(c) {
		// The prefix makes browsers refuse a copy set by a hosted app for the
		// shared parent domain. It needs Secure, which plain localhost lacks.
		name = "__Host-" + name
	}
	maxAge := int(age.Seconds())
	if value == "" {
		maxAge = -1
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		Secure: h.secure(c), HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

func (h *authHandler) cookie(c *gin.Context, name string) string {
	if h.secure(c) {
		name = "__Host-" + name
	}
	ck, err := c.Request.Cookie(name)
	if err != nil {
		return ""
	}
	return ck.Value
}

const (
	sessionCookie = "harbour_session"
	flowCookie    = "harbour_flow"
)

func noStore(c *gin.Context) { c.Header("Cache-Control", "no-store") }

// sameOrigin blocks cross-site writes. SameSite cookies are not enough here:
// hosted apps share the dashboard's parent domain, so browsers call them
// same-site.
func (h *authHandler) sameOrigin(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return
	}
	if _, cli := cliToken(c); cli { // a browser cannot be made to send this, and its cookie is ignored
		return
	}
	if c.GetHeader("Origin") != h.base(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "request did not come from the dashboard"})
	}
}

// cliToken returns the token of the harbour command, if the request has one.
func cliToken(c *gin.Context) (string, bool) {
	return strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
}

func (h *authHandler) identify(c *gin.Context) (auth.User, error) {
	if token, cli := cliToken(c); cli {
		return h.svc.AuthenticateCLI(c.Request.Context(), token)
	}
	return h.svc.Authenticate(c.Request.Context(), h.cookie(c, sessionCookie))
}

// dashboardOnly keeps the harbour command, whose token lies in a file, away
// from everything but projects.
func dashboardOnly(c *gin.Context) {
	if currentUser(c).CLI {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "this is only possible in the dashboard"})
	}
}

func (h *authHandler) requireUser(c *gin.Context) {
	u, err := h.identify(c)
	if errors.Is(err, auth.ErrNoSession) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "not signed in"})
		return
	}
	if err != nil {
		fail(c, err)
		return
	}
	c.Set("user", u)
}

func currentUser(c *gin.Context) auth.User { return c.MustGet("user").(auth.User) }

// fail maps an error to a response, hiding the detail of unexpected ones.
func fail(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, auth.ErrNotFound), errors.Is(err, auth.ErrUnknownProvider):
		status = http.StatusNotFound
	case errors.Is(err, auth.ErrLastIdentity):
		status = http.StatusConflict
	}
	message := err.Error()
	var shown *apperr.Error
	if errors.As(err, &shown) {
		status = shown.Status
	}
	if status == http.StatusInternalServerError {
		slog.Error("request failed", "path", c.Request.URL.Path, "error", err)
		message = "internal error"
	}
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

// loginFailed returns the browser to the dashboard with a code it can explain.
func loginFailed(c *gin.Context, provider string, err error) {
	code := "login_failed"
	for target, name := range map[error]string{
		auth.ErrUnknownProvider: "unknown_provider",
		auth.ErrBadFlow:         "login_expired",
		auth.ErrSignupClosed:    "signup_closed",
		auth.ErrDisabled:        "account_disabled",
		auth.ErrIdentityInUse:   "identity_in_use",
	} {
		if errors.Is(err, target) {
			code = name
		}
	}
	slog.Warn("login failed", "provider", provider, "error", err)
	c.Redirect(http.StatusSeeOther, "/?error="+url.QueryEscape(code))
}

func (h *authHandler) login(c *gin.Context) {
	noStore(c)
	location, flow, err := h.svc.Begin(c.Param("provider"), "", h.base(c))
	if err != nil {
		loginFailed(c, c.Param("provider"), err)
		return
	}
	h.setCookie(c, flowCookie, flow, auth.FlowLifetime)
	c.Redirect(http.StatusSeeOther, location)
}

func (h *authHandler) link(c *gin.Context) {
	location, flow, err := h.svc.Begin(c.Param("provider"), currentUser(c).ID, h.base(c))
	if errors.Is(err, auth.ErrUnknownProvider) {
		fail(c, err)
		return
	}
	if err != nil {
		slog.Warn("login provider unavailable", "provider", c.Param("provider"), "error", err)
		c.JSON(http.StatusBadGateway, gin.H{"error": "the login provider is not responding"})
		return
	}
	h.setCookie(c, flowCookie, flow, auth.FlowLifetime)
	c.JSON(http.StatusOK, gin.H{"url": location})
}

func (h *authHandler) callback(c *gin.Context) {
	noStore(c)
	ctx, provider := c.Request.Context(), c.Param("provider")
	flow := h.cookie(c, flowCookie)
	h.setCookie(c, flowCookie, "", 0)

	previous, err := h.svc.Authenticate(ctx, h.cookie(c, sessionCookie))
	if err != nil && !errors.Is(err, auth.ErrNoSession) {
		loginFailed(c, provider, err)
		return
	}
	userID, linked, err := h.svc.Finish(ctx, provider, flow, c.Request.URL.Query(), previous.ID)
	if err != nil {
		loginFailed(c, provider, err)
		return
	}
	if linked {
		c.Redirect(http.StatusSeeOther, "/")
		return
	}
	token, err := h.svc.StartSession(ctx, userID, c.Request.UserAgent(), c.ClientIP())
	if err != nil {
		loginFailed(c, provider, err)
		return
	}
	if previous.SessionID != "" { // replaced by the new one
		if err := h.svc.RevokeSession(ctx, previous.ID, previous.SessionID); err != nil && !errors.Is(err, auth.ErrNotFound) {
			slog.Error("could not revoke the previous session", "error", err)
		}
	}
	h.setCookie(c, sessionCookie, token, h.settings.Get().SessionLifetime())
	slog.Info("signed in", "provider", provider, "user", userID)
	c.Redirect(http.StatusSeeOther, "/")
}

func (h *authHandler) logout(c *gin.Context) {
	u := currentUser(c)
	if err := h.svc.RevokeSession(c.Request.Context(), u.ID, u.SessionID); err != nil && !errors.Is(err, auth.ErrNotFound) {
		fail(c, err)
		return
	}
	h.setCookie(c, sessionCookie, "", 0)
	c.Status(http.StatusNoContent)
}

func (h *authHandler) approveCLI(c *gin.Context) {
	var req struct{ Request, Name string }
	if !bind(c, &req) {
		return
	}
	err := h.svc.ApproveCLI(c.Request.Context(), currentUser(c).ID, req.Request, req.Name)
	if errors.Is(err, auth.ErrBadFlow) {
		err = apperr.Invalid("this request is not valid; run harbour login again")
	}
	respond(c, nil, err)
}

func (h *authHandler) collectCLI(c *gin.Context) {
	var req struct{ Secret string }
	if !bind(c, &req) {
		return
	}
	token, user, err := h.svc.CollectCLI(c.Request.Context(), req.Secret, c.ClientIP())
	if errors.Is(err, auth.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "not approved yet"})
		return
	}
	if err == nil {
		slog.Info("signed in with the command", "user", user.ID)
	}
	respond(c, gin.H{"token": token, "user": user}, err)
}

func (h *authHandler) identities(c *gin.Context) {
	list, err := h.svc.Identities(c.Request.Context(), currentUser(c).ID)
	respond(c, list, err)
}

func (h *authHandler) sessions(c *gin.Context) {
	list, err := h.svc.Sessions(c.Request.Context(), currentUser(c))
	respond(c, list, err)
}

func (h *authHandler) unlink(c *gin.Context) {
	respond(c, nil, h.svc.Unlink(c.Request.Context(), currentUser(c).ID, c.Param("id")))
}

func (h *authHandler) revokeSession(c *gin.Context) {
	respond(c, nil, h.svc.RevokeSession(c.Request.Context(), currentUser(c).ID, c.Param("id")))
}

func respond(c *gin.Context, body any, err error) {
	switch {
	case err != nil:
		fail(c, err)
	case body == nil:
		c.Status(http.StatusNoContent)
	default:
		c.JSON(http.StatusOK, body)
	}
}
