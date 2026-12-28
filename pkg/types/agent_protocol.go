package types

// 控制中心与 Agent 之间各条通道（证书文件、监控历史、告警邮件的 pull channel，
// 文件与终端的 WSS 通道）在两端必须一致的协议常量：任一侧单独调整，另一侧的
// 校验或截断就会错位，所以两侧都引用这里的同一份取值。

// SSLCertFileMaxBytes 是单个证书或私钥文件的字节上限：控制中心读取本机文件、校验
// Agent 回报，以及 Agent 读取本机文件时都用它。证书与私钥都是 KB 级文本，1 MiB
// 足够宽松，同时挡住误填的路径。
const SSLCertFileMaxBytes = 1 << 20

// AgentMonitoringMaxSamples 是单个趋势回报允许携带的样本数上限。控制中心用它截断
// Agent 回报，Agent 用它限制自己读取的历史行数，两端必须一致：它要高于完整 raw
// 窗口的样本数（24 小时 @30 秒 = 2880），否则 raw 趋势会出现空档，而小时聚合行
// 不会触发截断；1h/6h/24h raw 与任一小时趋势都远低于它。
const AgentMonitoringMaxSamples = 4000

// AgentFileChannelReadLimit 是节点文件 WSS 通道单条消息的字节上限：JSON 包一个
// 4 MiB 上传分块，Base64 后约 5.33 MiB；属性、stat 与删除/传输响应在 32 项批次
// 下最大约 1 MiB。两端必须设置同一个值，否则一端发送、另一端直接断线。
const AgentFileChannelReadLimit = 8 << 20

// AgentTerminalMaxMessageBytes 是终端通道单条 JSON 消息的字节上限（输入、调整
// 大小与心跳），控制中心与 Agent 两端一致。
const AgentTerminalMaxMessageBytes = 64 * 1024

// AgentCapabilityFirewall 是心跳上报 capabilities 中标识「支持防火墙管理」的能力名。
// 控制中心据此区分新旧 Agent：不支持该能力的旧版 Agent 在防火墙接口上返回
// 501「版本过旧」，而不是把请求下发到无法执行的节点。
const AgentCapabilityFirewall = "firewall"

// AgentCapabilityFirewallState 是心跳上报 capabilities 中标识「支持 firewalld
// 启停」的独立能力名。控制中心只有同时具备 firewall 和该能力的 Agent 才下发启停，
// 只具备 firewall 的旧版 Agent 仍可查看和编辑规则。
const AgentCapabilityFirewallState = "firewall-state"

// AgentCapabilityFirewallView 是心跳上报 capabilities 中标识「支持状态与规则
// 分离查询」的能力名。具备该能力的 Agent 对 view=state 只回报最新状态观测，对
// view=rules 实时读取区域与规则；不具备的旧版 Agent 忽略 view 参数按旧契约回报
// 完整状态，控制中心据此避免把旧 Agent 的空规则当成真实空规则。
const AgentCapabilityFirewallView = "firewall-view"

// AgentCapabilityFirewallStateFresh 是心跳上报 capabilities 中标识「支持状态
// 实时核验」的能力名。具备该能力的 Agent 对 view=state&fresh=1 绕过观测缓存
// 实时探测状态；不具备的旧版 Agent 只回报缓存观测，控制中心据此拒绝实时核验
// 查询而不是把缓存结果当成实时核验。
const AgentCapabilityFirewallStateFresh = "firewall-state-fresh"
