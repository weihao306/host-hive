// Package schema defines shared HTTP documentation schemas without handlers.
package schema

// Error is the common API error response.
type Error struct {
	Error string `json:"error" example:"错误说明"`
} // @name server.apiError
