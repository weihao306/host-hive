package server

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type envelope struct {
	Data  any            `json:"data"`
	Error *apiError      `json:"error"`
	Meta  map[string]any `json:"meta"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func ok(c *gin.Context, data any, meta map[string]any) {
	respond(c, http.StatusOK, data, nil, meta)
}

func fail(c *gin.Context, status int, code, message string, details any) {
	respond(c, status, nil, &apiError{Code: code, Message: message, Details: details}, nil)
}

func respond(c *gin.Context, status int, data any, err *apiError, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	c.JSON(status, envelope{Data: data, Error: err, Meta: meta})
}
