// Package respond 是控制台 API 处理器写响应的共用小工具：统一错误响应的形状
// （{"error": 文案}）、读取 JSON 请求体时的常见失败响应，以及各功能包重复写的
// 「取路径里的目标节点」守卫。状态码与文案仍由各个处理器按自己的接口决定，这里
// 不引入状态码策略，也不改变任何接口的响应结构。
package respond

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// Error 写出 {"error": text} 响应。
func Error(c *gin.Context, status int, text string) {
	c.JSON(status, gin.H{"error": text})
}

// ReadJSON 绑定请求体到 target；失败时写出 400「请求格式无效」并返回 false，调用方
// 直接返回。绑定成功返回 true。
func ReadJSON(c *gin.Context, target any) bool {
	if err := c.ShouldBindJSON(target); err != nil {
		Error(c, http.StatusBadRequest, "请求格式无效")
		return false
	}
	return true
}

// NodeStore 是读取一个节点所需的最小存储能力，各功能包的 Store 接口都已包含它。
type NodeStore interface {
	GetNode(ctx context.Context, id string) (types.Node, error)
}

// Node 读取路径里的目标节点：节点不存在写 404「节点不存在」，其他读取失败写 500
// 「无法读取节点数据」并记一条日志（原来这几份重复的守卫都是静默的 500）。成功时
// 返回节点与 true；功能包自己的额外限制（例如某类节点不支持该功能）在调用之后检查。
func Node(c *gin.Context, store NodeStore, logger *slog.Logger, id string) (types.Node, bool) {
	node, err := store.GetNode(c.Request.Context(), id)
	if err == nil {
		return node, true
	}
	if errors.Is(err, storage.ErrNodeNotFound) {
		Error(c, http.StatusNotFound, "节点不存在")
		return types.Node{}, false
	}
	if logger != nil {
		logger.Error("read node failed", "node_id", id, "error", err)
	}
	Error(c, http.StatusInternalServerError, "无法读取节点数据")
	return types.Node{}, false
}
