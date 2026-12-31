package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hhhug000/harbour/internal/apps"
)

type adminHandler struct{ Deps }

func requireAdmin(c *gin.Context) {
	if !currentUser(c).IsAdmin {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "only administrators can do this"})
	}
}

func (h *adminHandler) register(r *gin.RouterGroup) {
	a := h.Apps
	r.POST("/nodes", func(c *gin.Context) {
		var req struct {
			Name      string `json:"name"`
			IsBuilder bool   `json:"isBuilder"`
		}
		if bind(c, &req) {
			token, err := a.CreateNode(c.Request.Context(), req.Name, req.IsBuilder)
			respond(c, gin.H{"token": token}, err)
		}
	})
	r.PATCH("/nodes/:id", func(c *gin.Context) {
		var req struct {
			IsBuilder bool `json:"isBuilder"`
		}
		if bind(c, &req) {
			respond(c, nil, a.SetBuilder(c.Request.Context(), c.Param("id"), req.IsBuilder))
		}
	})
	r.POST("/nodes/:id/token", func(c *gin.Context) {
		token, err := a.RotateNodeToken(c.Request.Context(), c.Param("id"))
		respond(c, gin.H{"token": token}, err)
	})
	r.DELETE("/nodes/:id", func(c *gin.Context) { respond(c, nil, a.DeleteNode(c.Request.Context(), c.Param("id"))) })

	r.GET("/users", func(c *gin.Context) { v, err := a.Users(c.Request.Context()); respond(c, v, err) })
	r.PATCH("/users/:id", func(c *gin.Context) {
		var req struct {
			IsAdmin  bool `json:"isAdmin"`
			Disabled bool `json:"disabled"`
		}
		if bind(c, &req) {
			respond(c, nil, a.UpdateUser(c.Request.Context(), currentUser(c), c.Param("id"), req.IsAdmin, req.Disabled))
		}
	})

	r.GET("/grants", func(c *gin.Context) { v, err := a.Grants(c.Request.Context()); respond(c, v, err) })
	r.POST("/grants", func(c *gin.Context) {
		var g apps.Grant
		if bind(c, &g) {
			respond(c, nil, a.CreateGrant(c.Request.Context(), currentUser(c), g))
		}
	})
	r.DELETE("/grants/:id", func(c *gin.Context) { respond(c, nil, a.DeleteGrant(c.Request.Context(), c.Param("id"))) })

	r.GET("/reserved", func(c *gin.Context) { v, err := a.Reserved(c.Request.Context()); respond(c, v, err) })
	r.POST("/reserved", func(c *gin.Context) {
		var req struct {
			Label string `json:"label"`
		}
		if bind(c, &req) {
			respond(c, nil, a.Reserve(c.Request.Context(), req.Label))
		}
	})
	r.DELETE("/reserved/:label", func(c *gin.Context) { respond(c, nil, a.Unreserve(c.Request.Context(), c.Param("label"))) })

	r.POST("/orgs", func(c *gin.Context) {
		var req struct {
			Name string `json:"name"`
		}
		if bind(c, &req) {
			respond(c, nil, a.CreateOrg(c.Request.Context(), req.Name))
		}
	})
	r.DELETE("/orgs/:id", func(c *gin.Context) { respond(c, nil, a.DeleteOrg(c.Request.Context(), c.Param("id"))) })
	r.PUT("/orgs/:id/members/:user", func(c *gin.Context) {
		var req struct {
			Role string `json:"role"`
		}
		if bind(c, &req) {
			respond(c, nil, a.SetMember(c.Request.Context(), c.Param("id"), c.Param("user"), req.Role))
		}
	})
	r.DELETE("/orgs/:id/members/:user", func(c *gin.Context) {
		respond(c, nil, a.RemoveMember(c.Request.Context(), c.Param("id"), c.Param("user")))
	})
}
