package agent

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	fileapi "host-hive/internal/server/files"
	"host-hive/pkg/types"
)

func runAgentFiles(ctx context.Context, base, credential string, logger *slog.Logger) {
	endpoint := strings.Replace(strings.Replace(base, "https://", "wss://", 1), "http://", "ws://", 1) + "/api/agent/files"
	backoff := time.Second
	for ctx.Err() == nil {
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, endpoint, http.Header{"Authorization": {"Bearer " + credential}})
		if err != nil {
			logger.Warn("agent file channel failed", "error", err, "retry_in", backoff)
			if !agentSleep(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		runAgentFileConnection(ctx, conn)
		if !agentSleep(ctx, backoff) {
			return
		}
	}
}

func runAgentFileConnection(ctx context.Context, conn *websocket.Conn) {
	defer conn.Close()
	handler := fileapi.NewAgentFileHandler()
	defer handler.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()
	conn.SetReadLimit(types.AgentFileChannelReadLimit)
	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPingHandler(func(data string) error {
		conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		return conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(5*time.Second))
	})
	for {
		var request types.FileChannelRequest
		if conn.ReadJSON(&request) != nil {
			return
		}
		response := handler.Execute(ctx, request)
		response.ID = request.ID
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if conn.WriteJSON(response) != nil {
			return
		}
	}
}
