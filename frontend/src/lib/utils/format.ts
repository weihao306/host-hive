// 与旧前端一致的展示格式化；对缺失、非有限和非法数值返回占位符。

export function formatBytes(value: number | undefined | null): string {
  if (
    value === undefined ||
    value === null ||
    !Number.isFinite(value) ||
    value <= 0
  )
    return "—";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let amount = value;
  let unit = 0;
  while (amount >= 1024 && unit < units.length - 1) {
    amount /= 1024;
    unit += 1;
  }
  return `${amount >= 10 || unit === 0 ? amount.toFixed(0) : amount.toFixed(1)} ${units[unit]}`;
}

export function formatUptime(seconds: number | undefined | null): string {
  if (
    seconds === undefined ||
    seconds === null ||
    !Number.isFinite(seconds) ||
    seconds < 0
  )
    return "—";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  return `${days ? `${days} 天 ` : ""}${hours} 小时 ${minutes} 分钟`;
}

export function formatTime(date: Date): string {
  return new Intl.DateTimeFormat("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  }).format(date);
}

// 日期时间的统一展示格式：接受 ISO 字符串、毫秒时间戳或 Date；
// 对缺失、非法与不可解析的值返回占位符。需要只取日期时可 .slice(0, 10)。
export function formatDateTime(
  value: string | number | Date | undefined | null,
): string {
  if (value === undefined || value === null || value === "") return "—";
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return date.toLocaleString("zh-CN", { hour12: false });
}

// 计数展示：0、缺失或非法值返回占位符 “—”，其余按原值显示（不补零）。
export function formatCount(value: number | undefined | null): string {
  if (
    value === undefined ||
    value === null ||
    !Number.isFinite(value) ||
    value <= 0
  )
    return "—";
  return String(value);
}

// 百分比用量；总量缺失或为 0 时返回 0，避免除零和非法值。
export function usagePercent(
  used: number | undefined,
  total: number | undefined,
): number {
  if (!total || !Number.isFinite(total) || total <= 0) return 0;
  if (used === undefined || !Number.isFinite(used) || used <= 0) return 0;
  return Math.min(100, (used / total) * 100);
}

// 处理器卡片说明文案：去掉型号自带的主频后缀（如 “@ 3.00GHz”），
// 统一以采集到的主频（MHz）拼接为 “型号 · X.XX GHz”。
// 型号缺失时返回占位文案；主频无法确定时只显示型号。
export function cpuModelCaption(
  model: string | undefined | null,
  mhz: number | undefined | null,
): string {
  const modelText = (model || "")
    .replace(/\s*@\s*\d+(?:\.\d+)?\s*GHz\s*$/i, "")
    .trim();
  if (!modelText) return "处理器型号暂不可用";
  const frequency = Number(mhz);
  if (Number.isFinite(frequency) && frequency > 0) {
    return `${modelText} · ${(frequency / 1000).toFixed(2)} GHz`;
  }
  return modelText;
}
