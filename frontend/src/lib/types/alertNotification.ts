// 告警通知日志：一次告警邮件发送（无论成功失败）一行，按节点保留最近 30 天。
// status 为 sent 或 failed；detail 在失败时是失败原因原文，成功时是发送结果说明；
// summary 是通知内容摘要。事件名称是写入时的快照，邮件配置改名后仍按当时名称显示。
export interface AlertNotification {
  id: string;
  event: string;
  event_label: string;
  config_id?: string;
  config_name?: string;
  recipients?: string;
  object?: string;
  triggered_at: string;
  attempts: number;
  status: string;
  detail: string;
  summary: string;
  created_at: string;
}

// 某节点日志里出现过的事件选项，供事件筛选下拉使用；未出现过的事件不会出现。
export interface AlertNotificationOption {
  event: string;
  label: string;
  count: number;
}

export interface AlertNotificationList {
  logs: AlertNotification[];
  total: number;
  page: number;
  page_size: number;
  retention_days: number;
  events: AlertNotificationOption[];
}

// range 取 24h、7d、30d（服务端缺省 7d）；status 取 sent 或 failed；
// search 匹配事件名称、收件人、说明和摘要；config_id 只看某个邮件配置的发送记录。
export interface AlertNotificationQuery {
  range?: string;
  event?: string;
  status?: string;
  search?: string;
  config_id?: string;
  page?: number;
  page_size?: number;
}
