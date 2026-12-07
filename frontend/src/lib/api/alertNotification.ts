import { apiFetch } from "./client";
import type {
  AlertNotification,
  AlertNotificationList,
  AlertNotificationQuery,
} from "../types/alertNotification";

// 时间窗口取值与服务端 storage.AlertNotificationWindow 一致，服务端缺省 7d。
const RANGES = ["24h", "7d", "30d"];

// 通知日志挂在告警邮件接口下：日志本身就保存在该节点自己的数据库里，
// Agent 节点由控制中心通过 pull channel 在目标节点上查询。
function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/alert-emails/notifications`;
}

export function listAlertNotifications(
  nodeId: string,
  query: AlertNotificationQuery,
  signal?: AbortSignal,
): Promise<AlertNotificationList> {
  const params = new URLSearchParams();
  const range = query.range || "";
  if (range) params.set("range", RANGES.includes(range) ? range : "7d");
  if (query.event) params.set("event", query.event);
  if (query.status) params.set("status", query.status);
  if (query.search) params.set("search", query.search);
  if (query.config_id) params.set("config_id", query.config_id);
  if (query.page) params.set("page", String(query.page));
  if (query.page_size) params.set("page_size", String(query.page_size));
  const search = params.toString();
  return apiFetch<AlertNotificationList>(
    `${base(nodeId)}${search ? `?${search}` : ""}`,
    { signal },
  );
}

export function getAlertNotification(
  nodeId: string,
  id: string,
  signal?: AbortSignal,
): Promise<AlertNotification> {
  return apiFetch<AlertNotification>(
    `${base(nodeId)}/${encodeURIComponent(id)}`,
    { signal },
  );
}
