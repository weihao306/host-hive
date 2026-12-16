package types

// Agent 任务的下发方式。所有任务经控制中心统一的创建通道入队，
// 下发方式决定 Agent 何时领取任务：
const (
	// AgentTaskDispatchImmediate 即时任务：入队后立即唤醒该节点长轮询中的领取请求，
	// 并优先于后台任务被领取，适合需要短时间拿到结果的操作（Nginx 服务操作、网站配置下发）。
	AgentTaskDispatchImmediate = "immediate"
	// AgentTaskDispatchBackground 后台任务：不唤醒 Agent，随长轮询周期自然领取，
	// 排队时给即时任务让位；执行结果由 Agent 自动上报到任务记录，控制中心不等待。
	AgentTaskDispatchBackground = "background"
	// AgentTaskDispatchScheduled 定时任务：到达 run_at 时间后才可被领取。
	// 目前仅模型级预留，尚未开放创建入口，也没有到期唤醒调度器。
	AgentTaskDispatchScheduled = "scheduled"
)

// Agent 任务的状态机：入队为 queued，被领取时置为 running，Agent 或本机执行器只
// 上报 succeeded/failed 终态；超时未结束的任务由管理员显式标记为 failed，不会自动
// 变成 expired。expired 是历史遗留取值，没有写入路径，只保留在列表筛选的取值表中。
const (
	AgentTaskStatusQueued    = "queued"
	AgentTaskStatusRunning   = "running"
	AgentTaskStatusSucceeded = "succeeded"
	AgentTaskStatusFailed    = "failed"
	AgentTaskStatusExpired   = "expired"
)
