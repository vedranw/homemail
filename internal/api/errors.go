package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// errorResponse is the body of every error answer, e.g. {"error":"not found"}.
// An error a person may see in the interface also has a code, such as
// {"error":"wrong username or password","code":"wrong_login"}, and what
// else it says in params: the interface shows the text it has for the
// code (error.<code> in web/i18n), in the reader's language. Scripts and
// curl read the English error.
type errorResponse struct {
	Error  string         `json:"error"`
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// abortWithError answers with status and a message meant for the client, and
// stops the rest of the chain. Internal details belong in the log, not here.
func abortWithError(c *gin.Context, status int, msg string) {
	c.AbortWithStatusJSON(status, errorResponse{Error: msg})
}

// abortWithCode is abortWithError for an error the interface shows: code
// names it for translation, params fills in its text; nil for none.
func abortWithCode(c *gin.Context, status int, code, msg string, params map[string]any) {
	c.AbortWithStatusJSON(status, errorResponse{Error: msg, Code: code, Params: params})
}

// internalError logs err with what was being done and answers 500 with a
// generic message, so database details never reach the client.
func (h *handler) internalError(c *gin.Context, doing string, err error) {
	h.log.Error(doing, "err", err, "path", c.Request.URL.Path)
	abortWithCode(c, http.StatusInternalServerError, "internal_error", "internal error", nil)
}
