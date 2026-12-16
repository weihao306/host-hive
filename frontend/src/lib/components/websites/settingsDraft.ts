// 「代理配置」分区的共享草稿：类型、默认值、记录填充、提交转换与本地校验。
// 页面与分区组件都从这里取用，保证草稿形状与校验规则只有一份实现。
import type { Website, WebsiteSettings } from "../../types/website";

// SettingsDraft 是「代理配置」分区的页面草稿：字段全部有定义值，输入框可以直接双向绑定；
// 提交时由 settingsPayload 转换回服务端的 WebsiteSettings（字段留空表示使用默认值）。
export interface SettingsDraft {
  cacheEnabled: boolean;
  cacheKey: string;
  cacheZoneSize: string;
  cacheMaxSize: string;
  cacheInactive: string;
  cacheValid: string;
  cachePath: string;
  cacheStaticExpires: string;
  gzipEnabled: boolean;
  gzipLevel: number;
  gzipMinLength: string;
  authEnabled: boolean;
  authRealm: string;
  webSocketEnabled: boolean;
  webSocketReadTimeout: number;
  webSocketSendTimeout: number;
}

// SettingsUserDraft 是页面编辑中的认证账号：密码框始终是字符串（空串表示沿用已保存的密码），
// has_password 来自服务端响应，用于提示该账号是否已设置密码。
export interface SettingsUserDraft {
  username: string;
  password: string;
  has_password: boolean;
}

// 列表字段以文本形式编辑：缓存的短列表用 | 分隔，MIME 类型与访问控制列表每行一条。
export interface SettingsLists {
  ignoreHeaders: string;
  staticExtensions: string;
  gzipTypes: string;
  deny: string;
  allow: string;
}

// 「代理配置」分区草稿的默认取值，与服务端 pkg/types 的默认常量保持一致：
// 页面展示的就是保存后会渲染进 Nginx 的取值。
export const gzipDefaultLevel = 5;
export const webSocketDefaultTimeout = 3600;

// SettingsStore 是分区共享草稿在页面侧的持有形状：跨分区切换保留。
// filledSignal 由页面在每次重新读取网站记录时递增，组件据此决定重新填充草稿；
// appliedSignal 记录组件已处理的填充信号，组件重新挂载（切换分区）不会重置草稿。
export type SettingsStore = {
  filledSignal: number;
  appliedSignal: number;
  draft: SettingsDraft;
  users: SettingsUserDraft[];
  lists: SettingsLists;
  error: string;
  notice: string;
};

export function createSettingsStore(): SettingsStore {
  return {
    filledSignal: 0,
    appliedSignal: 0,
    draft: defaultSettingsDraft(),
    users: [],
    lists: {
      ignoreHeaders: "",
      staticExtensions: "",
      gzipTypes: "",
      deny: "",
      allow: "",
    },
    error: "",
    notice: "",
  };
}

// defaultSettingsDraft 返回全部能力关闭、数值字段取默认值的草稿：
// 此时渲染出的 Nginx 配置与未启用「代理配置」分区时完全一致。
export function defaultSettingsDraft(): SettingsDraft {
  return {
    cacheEnabled: false,
    cacheKey: "",
    cacheZoneSize: "",
    cacheMaxSize: "",
    cacheInactive: "",
    cacheValid: "",
    cachePath: "",
    cacheStaticExpires: "",
    gzipEnabled: false,
    gzipLevel: gzipDefaultLevel,
    gzipMinLength: "",
    authEnabled: false,
    authRealm: "",
    webSocketEnabled: false,
    webSocketReadTimeout: webSocketDefaultTimeout,
    webSocketSendTimeout: webSocketDefaultTimeout,
  };
}

// settingsFromSite 从网站记录生成草稿：留空的数值字段填入实际生效的默认值，
// 列表字段展开为文本框内容；服务端不返回密码哈希，账号只保留用户名与
// 「是否已设置密码」，密码框始终为空（留空表示沿用已保存的密码）。
export function settingsFromSite(site: Website): {
  draft: SettingsDraft;
  users: SettingsUserDraft[];
  lists: SettingsLists;
} {
  const cache = site.settings?.cache;
  const gzip = site.settings?.gzip;
  const access = site.settings?.access;
  const auth = site.settings?.auth;
  const webSocket = site.settings?.websocket;
  return {
    draft: {
      cacheEnabled: cache?.enabled ?? false,
      cacheKey: cache?.key ?? "",
      cacheZoneSize: cache?.zone_size ?? "",
      cacheMaxSize: cache?.max_size ?? "",
      cacheInactive: cache?.inactive ?? "",
      cacheValid: cache?.valid ?? "",
      cachePath: cache?.path ?? "",
      cacheStaticExpires: cache?.static_expires ?? "",
      gzipEnabled: gzip?.enabled ?? false,
      gzipLevel: gzip?.level || gzipDefaultLevel,
      gzipMinLength: gzip?.min_length ?? "",
      authEnabled: auth?.enabled ?? false,
      authRealm: auth?.realm ?? "",
      webSocketEnabled: webSocket?.enabled ?? false,
      webSocketReadTimeout: webSocket?.read_timeout || webSocketDefaultTimeout,
      webSocketSendTimeout: webSocket?.send_timeout || webSocketDefaultTimeout,
    },
    users: (auth?.users ?? []).map((user) => ({
      username: user.username,
      password: "",
      has_password: user.has_password ?? false,
    })),
    lists: {
      ignoreHeaders: (cache?.ignore_headers ?? []).join(" | "),
      staticExtensions: (cache?.static_extensions ?? []).join(" | "),
      gzipTypes: (gzip?.types ?? []).join("\n"),
      deny: (access?.deny ?? []).join("\n"),
      allow: (access?.allow ?? []).join("\n"),
    },
  };
}

// splitList 把文本框内容拆成列表：支持 |、逗号和换行分隔，去空白并丢弃空条目。
export function splitList(value: string): string[] {
  return value
    .split(/[|\n,]/)
    .map((item) => item.trim())
    .filter((item) => item !== "");
}

// settingsPayload 把草稿转换为提交的设置对象：文本框拆回列表，认证账号只在新输入密码时
// 携带明文（留空表示沿用该用户名已保存的密码）；密码哈希与密码文件路径都不提交。
export function settingsPayload(store: SettingsStore): WebsiteSettings {
  const draft = store.draft;
  const lists = store.lists;
  return {
    cache: {
      enabled: draft.cacheEnabled,
      key: draft.cacheKey.trim(),
      zone_size: draft.cacheZoneSize.trim(),
      max_size: draft.cacheMaxSize.trim(),
      inactive: draft.cacheInactive.trim(),
      valid: draft.cacheValid.trim(),
      path: draft.cachePath.trim(),
      static_expires: draft.cacheStaticExpires.trim(),
      ignore_headers: splitList(lists.ignoreHeaders),
      static_extensions: splitList(lists.staticExtensions),
    },
    gzip: {
      enabled: draft.gzipEnabled,
      level: draft.gzipLevel,
      min_length: draft.gzipMinLength.trim(),
      types: splitList(lists.gzipTypes),
    },
    access: { deny: splitList(lists.deny), allow: splitList(lists.allow) },
    auth: {
      enabled: draft.authEnabled,
      realm: draft.authRealm.trim(),
      users: store.users
        .filter((user) => user.username.trim() !== "")
        .map((user) =>
          user.password === ""
            ? { username: user.username.trim() }
            : { username: user.username.trim(), password: user.password },
        ),
    },
    websocket: {
      enabled: draft.webSocketEnabled,
      read_timeout: draft.webSocketReadTimeout,
      send_timeout: draft.webSocketSendTimeout,
    },
  };
}

// 「代理配置」分区的本地校验规则，与服务端 system.validateWebsiteSettings 保持一致；
// 页面先拦下明显错误，服务端仍会完整校验后才写入 Nginx。
const sizePattern = /^\d{1,8}[kKmMgG]?$/;
const timePattern = /^\d{1,8}(?:ms|[smhdwyM])?$/;
const mimePattern = /^[a-z0-9][a-z0-9!#$&^_.+-]*\/[a-z0-9][a-z0-9!#$&^_.+-]*$/;
const extensionPattern = /^[a-z0-9]{1,16}$/;
const usernamePattern = /^[A-Za-z0-9._@-]{1,64}$/;
const ignoreHeaderOptions = [
  "X-Accel-Redirect",
  "X-Accel-Expires",
  "X-Accel-Limit-Rate",
  "X-Accel-Buffering",
  "X-Accel-Charset",
  "Expires",
  "Cache-Control",
  "Set-Cookie",
  "Vary",
];

// validAccessEntry 轻量校验一条访问控制规则：IPv4 逐段检查，IPv6 只检查字符集，
// 严格校验由服务端完成。
function validAccessEntry(value: string): boolean {
  const parts = value.split("/");
  if (parts.length > 2) return false;
  if (parts.length === 2 && !/^\d{1,3}$/.test(parts[1])) return false;
  const address = parts[0];
  if (address.includes(":")) return /^[0-9a-fA-F:.]+$/.test(address);
  const segments = address.split(".");
  return (
    segments.length === 4 &&
    segments.every(
      (segment) => /^\d{1,3}$/.test(segment) && Number(segment) <= 255,
    )
  );
}

// validateSettingsDraft 返回第一条本地校验错误，全部通过时返回空串。
export function validateSettingsDraft(store: SettingsStore): string {
  const settings = settingsPayload(store);
  const cache = settings.cache;
  if (cache.enabled) {
    const sizes: Array<[string, string]> = [
      ["共享内存大小", cache.zone_size ?? ""],
      ["容量上限", cache.max_size ?? ""],
    ];
    for (const [label, value] of sizes) {
      if (value !== "" && !sizePattern.test(value))
        return `缓存：${label}「${value}」无效，应形如 10m 或 1g。`;
    }
    const times: Array<[string, string]> = [
      ["闲置过期时间", cache.inactive ?? ""],
      ["缓存时长", cache.valid ?? ""],
      ["浏览器缓存时长", cache.static_expires ?? ""],
    ];
    for (const [label, value] of times) {
      if (value !== "" && !timePattern.test(value))
        return `缓存：${label}「${value}」无效，应形如 10m、1h 或 7d。`;
    }
    if ((cache.path ?? "") !== "" && !cache.path!.startsWith("/"))
      return "缓存：缓存目录必须是绝对路径，留空表示使用默认目录。";
    const unknownHeader = (cache.ignore_headers ?? []).find(
      (header) =>
        !ignoreHeaderOptions.some(
          (option) => option.toLowerCase() === header.toLowerCase(),
        ),
    );
    if (unknownHeader) return `缓存：不支持忽略响应头「${unknownHeader}」。`;
    // 服务端会先把后缀与 MIME 类型转小写再校验，这里同样按小写比较，
    // 否则 CSS、Application/JSON 这类写法会在页面上被误拦。
    const badExtension = (cache.static_extensions ?? []).find(
      (item) => !extensionPattern.test(item.toLowerCase()),
    );
    if (badExtension)
      return `缓存：静态资源后缀「${badExtension}」无效，应为不含点的字母或数字。`;
  }
  const gzip = settings.gzip;
  if (gzip.enabled) {
    const level = gzip.level ?? 0;
    if (level < 0 || level > 9) return "压缩：压缩档位应在 1 到 9 之间。";
    if ((gzip.min_length ?? "") !== "" && !sizePattern.test(gzip.min_length!))
      return `压缩：最小压缩长度「${gzip.min_length}」无效，应形如 1k。`;
    const badType = (gzip.types ?? []).find(
      (item) => !mimePattern.test(item.toLowerCase()),
    );
    if (badType)
      return `压缩：MIME 类型「${badType}」无效，应形如 application/json。`;
  }
  const lists: Array<[string, string[]]> = [
    ["黑名单", settings.access.deny ?? []],
    ["白名单", settings.access.allow ?? []],
  ];
  for (const [label, entries] of lists) {
    const invalid = entries.find((entry) => !validAccessEntry(entry));
    if (invalid) return `${label}：「${invalid}」不是有效的 IP 地址或网段。`;
  }
  const auth = settings.auth;
  if (auth.enabled) {
    // 已保存账号的密码不在页面中，是否已设置密码取自 has_password。
    const users = store.users
      .map((user) => ({
        username: user.username.trim(),
        password: user.password,
        has_password: user.has_password,
      }))
      .filter((user) => user.username !== "");
    if (users.length === 0) return "认证：启用 HTTP 认证时至少需要一个账号。";
    for (const user of users) {
      if (!usernamePattern.test(user.username))
        return `认证：用户名「${user.username}」无效，只能包含字母、数字和 . _ @ -。`;
      if (!user.password && !user.has_password)
        return `认证：请为账号「${user.username}」设置密码。`;
    }
    const duplicate = users.find(
      (user, index) =>
        users.findIndex((item) => item.username === user.username) !== index,
    );
    if (duplicate) return `认证：用户名「${duplicate.username}」重复。`;
    if ((auth.realm ?? "").includes('"')) return "认证：领域名不能包含引号。";
  }
  const webSocket = settings.websocket;
  if (webSocket.enabled) {
    const timeouts: Array<[string, number]> = [
      ["读取超时", webSocket.read_timeout ?? 0],
      ["发送超时", webSocket.send_timeout ?? 0],
    ];
    for (const [label, value] of timeouts) {
      if (value < 0 || value > 86400)
        return `WebSocket：${label}应为 1 到 86400 之间的秒数。`;
    }
  }
  return "";
}
