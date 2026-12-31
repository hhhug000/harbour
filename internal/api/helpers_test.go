package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func ginContext(w http.ResponseWriter) *gin.Context {
	c, _ := gin.CreateTestContext(w)
	return c
}
