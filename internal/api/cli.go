package api

import (
	_ "embed"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

// cliHandler offers the harbour command for download, so that it always
// matches this Harbour. Everybody may have it: it holds nothing secret.
type cliHandler struct {
	dir  string
	auth *authHandler
}

//go:embed install.sh
var installScript string

var cliFile = regexp.MustCompile(`^harbour-(linux|darwin|windows)-(amd64|arm64)(\.exe)?$`)

func (h *cliHandler) register(r *gin.Engine) {
	r.GET("/cli/install.sh", func(c *gin.Context) {
		// Only the configured addresses end up in the script, never the request's.
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/x-shellscript; charset=utf-8", []byte(strings.ReplaceAll(installScript, "@URL@", h.auth.base(c))))
	})
	r.GET("/cli/download/:file", func(c *gin.Context) {
		name := c.Param("file")
		path := filepath.Join(h.dir, name)
		if _, err := os.Stat(path); h.dir == "" || !cliFile.MatchString(name) || err != nil {
			c.String(http.StatusNotFound, "There is no such download.\n")
			return
		}
		c.Header("Cache-Control", "no-cache")
		c.FileAttachment(path, name)
	})
}
