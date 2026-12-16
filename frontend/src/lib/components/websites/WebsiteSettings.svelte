<script lang="ts">
  // 代理配置分区：缓存、压缩、访问控制、HTTP 认证与 WebSocket 六个子面板共用一份草稿。
  // 草稿与提示保存在父页面的 store（跨分区切换保留），本组件持有面板选择等瞬时状态。
  import {
    updateWebsite,
    purgeWebsiteCache,
    websiteInputFrom,
  } from "../../api/websites";
  import type { Website } from "../../types/website";
  import {
    settingsFromSite,
    settingsPayload,
    validateSettingsDraft,
  } from "./settingsDraft";
  import type { SettingsStore } from "./settingsDraft";

  // busy 回传给父页面，用于页头「保存配置」按钮的禁用与文案。
  type SettingsMeta = { busy: boolean };

  // 代理配置分区的子面板：站点级能力各自一块，共用一份草稿和右上角的「保存配置」。
  type SettingsPanel =
    "cache" | "gzip" | "deny" | "allow" | "auth" | "websocket";
  const settingsPanels: Array<{
    key: SettingsPanel;
    label: string;
    title: string;
    desc: string;
  }> = [
    {
      key: "cache",
      label: "缓存",
      title: "缓存策略",
      desc: "缓存上游响应，减少回源；只缓存明确允许的响应，避免登录态和个性化内容被缓存。",
    },
    {
      key: "gzip",
      label: "内容压缩",
      title: "内容压缩",
      desc: "压缩文本类响应，减少传输体积；浏览器需要发送 Accept-Encoding: gzip。",
    },
    {
      key: "deny",
      label: "黑名单",
      title: "黑名单",
      desc: "拒绝指定 IP 或网段访问本站点，渲染为 deny 指令并排在白名单之前。",
    },
    {
      key: "allow",
      label: "白名单",
      title: "白名单",
      desc: "只允许指定 IP 或网段访问本站点，规则末尾自动追加 deny all。",
    },
    {
      key: "auth",
      label: "HTTP 认证",
      title: "HTTP 认证",
      desc: "为本站点开启 Basic 认证，密码以 $apr1$ 哈希保存在节点上的密码文件中。",
    },
    {
      key: "websocket",
      label: "WebSocket",
      title: "WebSocket",
      desc: "为代理请求附加升级头并延长读写超时，支持长连接与实时推送。",
    },
  ];

  let {
    nodeID,
    site,
    agentMode,
    store,
    meta,
    saveSignal,
    onUpdated,
    onNavigate,
  }: {
    nodeID: string;
    site: Website;
    agentMode: boolean;
    store: SettingsStore;
    meta: SettingsMeta;
    saveSignal: number;
    onUpdated: (site: Website) => void;
    onNavigate: (section: string) => void;
  } = $props();

  let settingsPanel = $state<SettingsPanel>(initialPanel());
  const settingsPanelMeta = $derived(
    settingsPanels.find((panel) => panel.key === settingsPanel) ??
      settingsPanels[0],
  );
  // 子面板同步到地址栏 ?panel=，与 ?tab=proxy 一起定位到具体能力。
  function initialPanel(): SettingsPanel {
    if (typeof window === "undefined") return "cache";
    const panel = new URLSearchParams(window.location.search).get("panel");
    return settingsPanels.some((item) => item.key === panel)
      ? (panel as SettingsPanel)
      : "cache";
  }

  // 面板切换后由父页面在离开「代理配置」分区时清掉 ?panel=。
  function switchPanel(key: SettingsPanel) {
    if (settingsPanel === key) return;
    settingsPanel = key;
    const url = new URL(window.location.href);
    if (key === "cache") url.searchParams.delete("panel");
    else url.searchParams.set("panel", key);
    window.history.replaceState({}, "", url);
  }

  // 分区草稿的占位提示：展示字段留空时节点使用的默认值，与 pkg/types 的默认常量一致。
  const cacheKeyPlaceholder = "$scheme$proxy_host$request_uri";
  const cacheZonePlaceholder = "10m";
  const cacheMaxPlaceholder = "1g";
  const cacheInactivePlaceholder = "10m";
  const cacheValidPlaceholder = "留空表示只缓存上游允许缓存的响应";
  const cacheExpiresPlaceholder = "7d";
  const cacheIgnorePlaceholder = "Set-Cookie | Cache-Control | Expires";
  const cacheExtensionsPlaceholder = "css | js | jpg | png | webp | svg | ico";
  const gzipMinLengthPlaceholder = "1k";
  const gzipTypesPlaceholder =
    "text/css\napplication/javascript\napplication/json";
  const accessDenyPlaceholder = "203.0.113.7\n198.51.100.0/24";
  const webSocketTimeoutPlaceholder = "3600";
  const cachePathPlaceholder = $derived(
    `留空默认使用 cache/host-hive/${site.domain}`,
  );
  const authFileName = $derived(`host-hive-${site.domain}.htpasswd`);
  // 清除缓存作用于已保存的设置：草稿里刚打开、尚未保存的缓存开关不能作为清除依据。
  const savedCacheEnabled = $derived(site.settings?.cache?.enabled ?? false);

  let saving = $state(false);
  let purging = $state(false);

  $effect(() => {
    meta.busy = saving;
  });

  // 页面每次重新读取网站记录都会递增 filledSignal；草稿落后于记录时重新填充。
  // 已处理信号保存在 store 里，切换分区重新挂载不会重置用户编辑中的草稿。
  $effect(() => {
    if (store.filledSignal > store.appliedSignal) {
      store.appliedSignal = store.filledSignal;
      fillFrom(site);
    }
  });

  // 页头「保存配置」通过递增的 saveSignal 触发保存。
  let handledSaveSignal = $state(0);
  $effect(() => {
    if (saveSignal > handledSaveSignal) {
      handledSaveSignal = saveSignal;
      void saveSettings();
    }
  });

  function fillFrom(updated: Website) {
    const filled = settingsFromSite(updated);
    store.draft = filled.draft;
    store.users = filled.users;
    store.lists = filled.lists;
  }

  function clearMessages() {
    store.error = "";
    store.notice = "";
  }

  function addAuthUser() {
    store.users = [
      ...store.users,
      { username: "", password: "", has_password: false },
    ];
  }

  function removeAuthUser(index: number) {
    store.users = store.users.filter((_, item) => item !== index);
  }

  // 提交整个「代理配置」分区：本机节点执行 nginx -t 并 reload，
  // Agent 节点排队 website.apply；成功后用服务端返回的记录刷新草稿。
  async function saveSettings() {
    if (!site || saving) return;
    const message = validateSettingsDraft(store);
    store.notice = "";
    if (message !== "") {
      store.error = message;
      return;
    }
    store.error = "";
    saving = true;
    try {
      const updated = await updateWebsite(
        nodeID,
        site.id,
        websiteInputFrom(site, undefined, undefined, settingsPayload(store)),
      );
      fillFrom(updated);
      store.notice = updated.task_id
        ? "已排队配置下发任务，Agent 受理后应用。"
        : "设置已通过 nginx -t 校验并应用。";
      // 自动生成的配置内容已变化：交还页面更新网站记录并失效配置文件分区的缓存。
      onUpdated(updated);
    } catch (error) {
      store.error =
        error instanceof Error ? error.message : "保存代理配置失败。";
    } finally {
      saving = false;
    }
  }

  // 清除已保存站点的代理缓存：本机节点立即执行，Agent 节点排队任务。
  async function purgeCache() {
    if (!site || purging) return;
    if (
      !window.confirm(
        `清除 ${site.domain} 的代理缓存？缓存目录内的文件会全部删除。`,
      )
    ) {
      return;
    }
    clearMessages();
    purging = true;
    try {
      const result = await purgeWebsiteCache(nodeID, site.id);
      store.notice = result.task_id
        ? "已排队清除缓存任务，Agent 受理后执行。"
        : `已删除 ${result.removed} 个缓存文件。`;
    } catch (error) {
      store.error = error instanceof Error ? error.message : "清除缓存失败。";
    } finally {
      purging = false;
    }
  }
</script>

<section class="editor-card settings-card" aria-label="代理配置">
  <header class="card-heading">
    <h2>{settingsPanelMeta.title}</h2>
    <p>{settingsPanelMeta.desc}</p>
  </header>

  {#if site.custom_config}
    <p class="custom-config-note" role="note">
      该站点正在使用「配置文件」分区保存的自定义配置；设置会保存到网站记录，
      但在配置文件分区恢复自动生成前不会写入 Nginx。
      <button
        type="button"
        class="link-button"
        onclick={() => onNavigate("config")}>前往配置文件</button
      >
    </p>
  {/if}

  <div class="settings-tabs" role="tablist" aria-label="代理配置子面板">
    {#each settingsPanels as panel (panel.key)}
      <button
        type="button"
        role="tab"
        class="settings-tab"
        class:active={settingsPanel === panel.key}
        aria-selected={settingsPanel === panel.key}
        aria-controls="settings-panel-{panel.key}"
        onclick={() => switchPanel(panel.key)}>{panel.label}</button
      >
    {/each}
  </div>

  {#if settingsPanel === "cache"}
    <div
      class="settings-panel"
      id="settings-panel-cache"
      role="tabpanel"
      aria-label="缓存"
    >
      <div class="settings-field">
        <span class="settings-label" id="cache-enabled-label">缓存开关</span>
        <div class="settings-control">
          <div class="settings-switch">
            <button
              type="button"
              class="switch"
              class:on={store.draft.cacheEnabled}
              role="switch"
              aria-checked={store.draft.cacheEnabled}
              aria-labelledby="cache-enabled-label"
              onclick={() =>
                (store.draft.cacheEnabled = !store.draft.cacheEnabled)}
            >
              <span class="knob"></span>
            </button>
            <span class="enabled-label"
              >{store.draft.cacheEnabled ? "已开启" : "已关闭"}</span
            >
            <button
              type="button"
              class="ghost-button"
              disabled={!savedCacheEnabled || purging}
              title={savedCacheEnabled
                ? "删除缓存目录内的全部文件"
                : "该站点尚未保存并启用代理缓存"}
              onclick={() => void purgeCache()}
            >
              {purging ? "正在清除…" : "清除缓存"}
            </button>
          </div>
          <small
            >关闭时不渲染任何缓存指令。清除缓存作用于已保存的缓存目录，保留目录本身。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <label for="cache-key">缓存键</label>
        <div class="settings-control">
          <input
            id="cache-key"
            class="mono"
            placeholder={cacheKeyPlaceholder}
            disabled={!store.draft.cacheEnabled}
            bind:value={store.draft.cacheKey}
          />
          <small>只能使用普通字符和 $变量；留空表示使用默认缓存键。</small>
        </div>
      </div>

      <div class="settings-field">
        <span class="settings-label">缓存容量</span>
        <div class="settings-control">
          <div class="settings-grid">
            <div class="settings-cell">
              <label for="cache-zone-size">共享内存</label>
              <input
                id="cache-zone-size"
                class="mono"
                placeholder={cacheZonePlaceholder}
                disabled={!store.draft.cacheEnabled}
                bind:value={store.draft.cacheZoneSize}
              />
            </div>
            <div class="settings-cell">
              <label for="cache-max-size">磁盘上限</label>
              <input
                id="cache-max-size"
                class="mono"
                placeholder={cacheMaxPlaceholder}
                disabled={!store.draft.cacheEnabled}
                bind:value={store.draft.cacheMaxSize}
              />
            </div>
          </div>
          <small
            >写法形如 10m、1g；超出磁盘上限后按 LRU 淘汰最久未使用的缓存。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <span class="settings-label">过期策略</span>
        <div class="settings-control">
          <div class="settings-grid">
            <div class="settings-cell">
              <label for="cache-inactive">闲置过期</label>
              <input
                id="cache-inactive"
                class="mono"
                placeholder={cacheInactivePlaceholder}
                disabled={!store.draft.cacheEnabled}
                bind:value={store.draft.cacheInactive}
              />
            </div>
            <div class="settings-cell">
              <label for="cache-valid">缓存时长</label>
              <input
                id="cache-valid"
                class="mono"
                placeholder={cacheValidPlaceholder}
                disabled={!store.draft.cacheEnabled}
                bind:value={store.draft.cacheValid}
              />
            </div>
          </div>
          <small
            >缓存时长留空表示只缓存上游明确允许缓存的响应（200、301、302）。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <label for="cache-path">缓存目录</label>
        <div class="settings-control">
          <input
            id="cache-path"
            class="mono"
            placeholder={cachePathPlaceholder}
            disabled={!store.draft.cacheEnabled}
            bind:value={store.draft.cachePath}
          />
          <small
            >留空使用 Nginx prefix
            下按域名派生的目录；填写时必须是节点上的绝对路径。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <label for="cache-ignore-headers">忽略响应头</label>
        <div class="settings-control">
          <input
            id="cache-ignore-headers"
            class="mono"
            placeholder={cacheIgnorePlaceholder}
            disabled={!store.draft.cacheEnabled}
            bind:value={store.lists.ignoreHeaders}
          />
          <small
            >用 | 分隔，最多 16
            个。可选值：X-Accel-Redirect、X-Accel-Expires、X-Accel-Limit-Rate、X-Accel-Buffering、X-Accel-Charset、Expires、Cache-Control、Set-Cookie、Vary。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <span class="settings-label">静态资源</span>
        <div class="settings-control">
          <input
            id="cache-static-extensions"
            class="mono"
            placeholder={cacheExtensionsPlaceholder}
            disabled={!store.draft.cacheEnabled}
            aria-label="静态资源后缀"
            bind:value={store.lists.staticExtensions}
          />
          <div class="settings-grid settings-grid-tight">
            <div class="settings-cell">
              <label for="cache-static-expires">浏览器缓存</label>
              <input
                id="cache-static-expires"
                class="mono"
                placeholder={cacheExpiresPlaceholder}
                disabled={!store.draft.cacheEnabled}
                bind:value={store.draft.cacheStaticExpires}
              />
            </div>
          </div>
          <small
            >后缀不含点，用 | 分隔；非空时生成一个按扩展名匹配的 location 并下发
            expires。</small
          >
        </div>
      </div>

      <div class="settings-warning" role="note">
        <strong>安全提示</strong>
        <p>
          开启缓存前请确认上游不会返回用户私密数据；缓存内容对所有命中同一缓存键的请求可见。
        </p>
      </div>
    </div>
  {:else if settingsPanel === "gzip"}
    <div
      class="settings-panel"
      id="settings-panel-gzip"
      role="tabpanel"
      aria-label="内容压缩"
    >
      <div class="settings-field">
        <span class="settings-label" id="gzip-enabled-label">压缩开关</span>
        <div class="settings-control">
          <div class="settings-switch">
            <button
              type="button"
              class="switch"
              class:on={store.draft.gzipEnabled}
              role="switch"
              aria-checked={store.draft.gzipEnabled}
              aria-labelledby="gzip-enabled-label"
              onclick={() =>
                (store.draft.gzipEnabled = !store.draft.gzipEnabled)}
            >
              <span class="knob"></span>
            </button>
            <span class="enabled-label"
              >{store.draft.gzipEnabled ? "已开启" : "已关闭"}</span
            >
          </div>
          <small
            >只压缩代理响应（gzip_proxied any）；text/html 由 Nginx 始终压缩。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <span class="settings-label">压缩参数</span>
        <div class="settings-control">
          <div class="settings-grid">
            <div class="settings-cell">
              <label for="gzip-level">压缩档位</label>
              <select
                id="gzip-level"
                disabled={!store.draft.gzipEnabled}
                bind:value={store.draft.gzipLevel}
              >
                {#each [1, 2, 3, 4, 5, 6, 7, 8, 9] as level (level)}
                  <option value={level}>{level}</option>
                {/each}
              </select>
            </div>
            <div class="settings-cell">
              <label for="gzip-min-length">最小长度</label>
              <input
                id="gzip-min-length"
                class="mono"
                placeholder={gzipMinLengthPlaceholder}
                disabled={!store.draft.gzipEnabled}
                bind:value={store.draft.gzipMinLength}
              />
            </div>
          </div>
          <small
            >档位 1 最快、9 压缩比最高；最小长度留空使用默认的
            1k，短于该长度的响应不压缩。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <label for="gzip-types">MIME 类型</label>
        <div class="settings-control">
          <textarea
            id="gzip-types"
            class="settings-textarea"
            rows="6"
            placeholder={gzipTypesPlaceholder}
            disabled={!store.draft.gzipEnabled}
            bind:value={store.lists.gzipTypes}></textarea>
          <small
            >每行一个，最多 64
            个；留空使用默认列表：text/css、text/plain、text/xml、application/javascript、application/json、application/xml、image/svg+xml。</small
          >
        </div>
      </div>
    </div>
  {:else if settingsPanel === "deny" || settingsPanel === "allow"}
    <div
      class="settings-panel"
      id="settings-panel-{settingsPanel}"
      role="tabpanel"
      aria-label={settingsPanelMeta.title}
    >
      <div class="settings-field settings-field-top">
        <label for="access-deny">拒绝访问</label>
        <div class="settings-control">
          <textarea
            id="access-deny"
            class="settings-textarea"
            rows="6"
            placeholder={accessDenyPlaceholder}
            bind:value={store.lists.deny}></textarea>
          <small
            >每行一个 IP 地址或网段（如 203.0.113.7、198.51.100.0/24），最多 128
            条。</small
          >
        </div>
      </div>

      <div class="settings-field settings-field-top">
        <label for="access-allow">允许访问</label>
        <div class="settings-control">
          <textarea
            id="access-allow"
            class="settings-textarea"
            rows="6"
            placeholder="192.0.2.0/24&#10;2001:db8::/32"
            bind:value={store.lists.allow}></textarea>
          <small>非空时在规则末尾追加 deny all，只有列出的地址可以访问。</small>
        </div>
      </div>

      <div class="settings-warning" role="note">
        <strong>匹配顺序</strong>
        <p>
          deny 规则先于 allow 规则渲染；Nginx 按书写顺序匹配，先命中先生效。
        </p>
      </div>
    </div>
  {:else if settingsPanel === "auth"}
    <div
      class="settings-panel"
      id="settings-panel-auth"
      role="tabpanel"
      aria-label="HTTP 认证"
    >
      <div class="settings-field">
        <span class="settings-label" id="auth-enabled-label">认证开关</span>
        <div class="settings-control">
          <div class="settings-switch">
            <button
              type="button"
              class="switch"
              class:on={store.draft.authEnabled}
              role="switch"
              aria-checked={store.draft.authEnabled}
              aria-labelledby="auth-enabled-label"
              onclick={() =>
                (store.draft.authEnabled = !store.draft.authEnabled)}
            >
              <span class="knob"></span>
            </button>
            <span class="enabled-label"
              >{store.draft.authEnabled ? "已开启" : "已关闭"}</span
            >
          </div>
          <small
            >密码文件由节点在应用配置时写入：<span class="mono"
              >{authFileName}</span
            >。页面不保存明文密码，服务端哈希后丢弃。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <label for="auth-realm">领域名</label>
        <div class="settings-control">
          <input
            id="auth-realm"
            placeholder="Restricted"
            disabled={!store.draft.authEnabled}
            bind:value={store.draft.authRealm}
          />
          <small
            >浏览器认证弹窗显示的提示文字；留空使用默认值，不能包含引号。</small
          >
        </div>
      </div>

      <div class="settings-field settings-field-top">
        <span class="settings-label">认证账号</span>
        <div class="settings-control">
          <div class="settings-users">
            {#each store.users as user, index (index)}
              <div class="settings-user-row">
                <div class="settings-user-head">
                  <span>账号 {index + 1}</span>
                  <button
                    type="button"
                    class="danger-link"
                    disabled={!store.draft.authEnabled}
                    onclick={() => removeAuthUser(index)}>移除</button
                  >
                </div>
                <div class="settings-grid">
                  <div class="settings-cell">
                    <label for="auth-username-{index}">用户名</label>
                    <input
                      id="auth-username-{index}"
                      placeholder="ops"
                      disabled={!store.draft.authEnabled}
                      bind:value={user.username}
                    />
                  </div>
                  <div class="settings-cell">
                    <label for="auth-password-{index}">密码</label>
                    <input
                      id="auth-password-{index}"
                      type="password"
                      autocomplete="new-password"
                      placeholder={user.has_password
                        ? "已设置密码，留空表示不修改"
                        : "输入新密码"}
                      disabled={!store.draft.authEnabled}
                      bind:value={user.password}
                    />
                  </div>
                </div>
              </div>
            {/each}
            {#if store.users.length === 0}
              <div class="settings-empty">尚未添加认证账号</div>
            {/if}
          </div>
          <button
            type="button"
            class="link-button"
            disabled={!store.draft.authEnabled || saving}
            onclick={addAuthUser}>＋ 添加账号</button
          >
          <small
            >用户名只能包含字母、数字和 . _ @ -，最多 32 个账号且不能重复。</small
          >
        </div>
      </div>
    </div>
  {:else}
    <div
      class="settings-panel"
      id="settings-panel-websocket"
      role="tabpanel"
      aria-label="WebSocket"
    >
      <div class="settings-field">
        <span class="settings-label" id="websocket-enabled-label"
          >WebSocket 支持</span
        >
        <div class="settings-control">
          <div class="settings-switch">
            <button
              type="button"
              class="switch"
              class:on={store.draft.webSocketEnabled}
              role="switch"
              aria-checked={store.draft.webSocketEnabled}
              aria-labelledby="websocket-enabled-label"
              onclick={() =>
                (store.draft.webSocketEnabled = !store.draft.webSocketEnabled)}
            >
              <span class="knob"></span>
            </button>
            <span class="enabled-label"
              >{store.draft.webSocketEnabled ? "已开启" : "已关闭"}</span
            >
          </div>
          <small
            >开启后为每个代理 location 附加 Upgrade / Connection 头，并把 HTTP
            版本提升到 1.1。</small
          >
        </div>
      </div>

      <div class="settings-field">
        <span class="settings-label">连接超时</span>
        <div class="settings-control">
          <div class="settings-grid">
            <div class="settings-cell">
              <label for="websocket-read-timeout">读取超时（秒）</label>
              <input
                id="websocket-read-timeout"
                type="number"
                min="0"
                max="86400"
                placeholder={webSocketTimeoutPlaceholder}
                disabled={!store.draft.webSocketEnabled}
                bind:value={store.draft.webSocketReadTimeout}
              />
            </div>
            <div class="settings-cell">
              <label for="websocket-send-timeout">发送超时（秒）</label>
              <input
                id="websocket-send-timeout"
                type="number"
                min="0"
                max="86400"
                placeholder={webSocketTimeoutPlaceholder}
                disabled={!store.draft.webSocketEnabled}
                bind:value={store.draft.webSocketSendTimeout}
              />
            </div>
          </div>
          <small
            >填 0 表示使用默认值 {webSocketTimeoutPlaceholder}
            秒；取值范围 0 到 86400，空闲超过该时长的连接会被断开。</small
          >
        </div>
      </div>
    </div>
  {/if}

  <div class="proxy-hint" role="note">
    <strong>应用方式</strong>
    <p>
      设置随站点配置一起校验并应用：字段留空时使用默认值，关闭的能力不产生任何指令。
    </p>
    <p>
      {#if agentMode}
        Agent 节点：保存后排队 website.apply，由 Agent 在本机执行 nginx -t 并
        reload；写入缓存目录与密码文件需要 Agent 以 root 运行。
      {:else}
        本机节点：nginx -t 通过后 reload；失败时保留原配置并显示错误位置。
      {/if}
      {#if !site.enabled}
        站点已停用：保存的设置暂不写入 Nginx，重新启用后才会应用与校验。
      {/if}
    </p>
  </div>

  <p class="proxy-status" role="status" hidden={store.notice === ""}>
    {store.notice}
  </p>
  <p class="form-error" role="alert" hidden={store.error === ""}>
    {store.error}
  </p>
</section>

<style>
  /* 「代理配置」分区：子面板标签 + 统一的字段行布局；开关与提示样式随分区一并持有。 */
  .editor-card {
    padding: 24px 32px 28px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface, #fff);
    box-shadow: 0 5px 14px rgba(24, 58, 54, 0.04);
  }

  .card-heading {
    padding-bottom: 16px;
    border-bottom: 1px solid var(--line);
  }

  .card-heading h2 {
    margin: 0;
    font-size: 16px;
  }

  .card-heading p {
    margin: 5px 0 0;
    color: var(--muted);
    font-size: 11px;
  }

  .custom-config-note {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    margin: 16px 0 0;
    padding: 10px 12px;
    border: 1px solid #ecdcc2;
    border-radius: 7px;
    background: #fdf7ec;
    color: #806b4c;
    font-size: 11px;
    line-height: 1.6;
  }

  .link-button {
    padding: 0;
    border: 0;
    background: transparent;
    color: #228365;
    font: inherit;
    font-weight: 600;
    text-decoration: underline;
    cursor: pointer;
  }

  .link-button:disabled,
  .danger-link:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .danger-link {
    border: 0;
    background: none;
    color: #b36d64;
    cursor: pointer;
    font-size: 11px;
  }

  .form-error {
    margin: 14px 0 0;
    color: #a54c3c;
    font-size: 12px;
  }

  .settings-card {
    padding: 26px 32px;
  }

  .settings-tabs {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    margin-top: 20px;
    padding: 4px;
    border-radius: 8px;
    background: #f4f8f6;
  }

  .settings-tab {
    padding: 7px 15px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: #527168;
    font: inherit;
    font-size: 11px;
    white-space: nowrap;
    cursor: pointer;
  }

  .settings-tab.active {
    background: #228365;
    color: #f2fbf8;
    font-weight: 600;
    box-shadow: inset 0 -2px 0 #27b98f;
  }

  .settings-panel {
    margin-top: 22px;
  }

  .settings-field {
    display: grid;
    grid-template-columns: 150px minmax(0, 1fr);
    align-items: start;
    gap: 16px;
    margin-top: 20px;
  }

  .settings-field:first-child {
    margin-top: 0;
  }

  .settings-field-top {
    align-items: start;
  }

  .settings-field > label,
  .settings-label {
    padding-top: 9px;
    color: #38534c;
    font-size: 13px;
    font-weight: 600;
  }

  .settings-control {
    min-width: 0;
  }

  .settings-control small {
    display: block;
    margin-top: 7px;
    color: #82928f;
    font-size: 11px;
    line-height: 1.6;
  }

  .settings-control input,
  .settings-control select,
  .settings-control textarea {
    width: 100%;
    padding: 10px 11px;
    border: 1px solid #d2ded8;
    border-radius: 7px;
    background: #fafcfa;
    color: inherit;
    font: inherit;
    font-size: 12px;
  }

  .settings-control input:disabled,
  .settings-control select:disabled,
  .settings-control textarea:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .settings-control .mono,
  .settings-control input.mono {
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .settings-control input:focus,
  .settings-control select:focus,
  .settings-control textarea:focus {
    border-color: #54d6b0;
    outline: none;
    background: #fff;
  }

  .settings-textarea {
    resize: vertical;
    line-height: 1.7;
    font-family: ui-monospace, SFMono-Regular, Consolas, monospace;
  }

  .settings-switch {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
  }

  .settings-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
    gap: 12px;
  }

  .settings-grid-tight {
    max-width: 240px;
    margin-top: 12px;
  }

  .settings-cell label {
    display: block;
    margin-bottom: 6px;
    color: #82928f;
    font-size: 10px;
    font-weight: 500;
  }

  .settings-users {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .settings-user-row {
    padding: 14px 16px;
    border: 1px solid #e2ebe7;
    border-radius: 8px;
    background: #fafcfa;
  }

  .settings-user-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 10px;
    color: #527168;
    font-size: 11px;
    font-weight: 600;
  }

  .settings-empty {
    padding: 16px 18px;
    border: 1px dashed #dce6e1;
    border-radius: 8px;
    background: #fafcfa;
    color: #82928f;
    font-size: 12px;
  }

  .settings-warning {
    margin-top: 22px;
    padding: 14px 18px;
    border: 1px solid #f2dfc0;
    border-radius: 8px;
    background: #fff8eb;
  }

  .settings-warning strong {
    color: #a36c1b;
    font-size: 12px;
  }

  .settings-warning p {
    margin: 8px 0 0;
    color: #8a6a33;
    font-size: 12px;
    line-height: 1.6;
  }

  .switch {
    position: relative;
    width: 38px;
    height: 22px;
    flex: none;
    padding: 0;
    border: 0;
    border-radius: 11px;
    background: #cfdad6;
    cursor: pointer;
    transition: background 0.15s ease;
  }

  .switch.on {
    background: #27b98f;
  }

  .switch .knob {
    position: absolute;
    top: 3px;
    left: 3px;
    width: 16px;
    height: 16px;
    border-radius: 50%;
    background: #fff;
    transition: transform 0.15s ease;
  }

  .switch.on .knob {
    transform: translateX(16px);
  }

  .enabled-label {
    font-size: 12px;
  }

  .ghost-button {
    padding: 6px 14px;
    border: 1px solid #cfe0d8;
    border-radius: 7px;
    background: #fff;
    color: #38534c;
    font: inherit;
    font-size: 11px;
    cursor: pointer;
  }

  .ghost-button:disabled {
    opacity: 0.55;
    cursor: not-allowed;
  }

  .proxy-hint {
    margin-top: 20px;
    padding: 14px 18px;
    border: 1px solid #dceee6;
    border-radius: 8px;
    background: #f1f8f5;
  }

  .proxy-hint strong {
    color: #385e52;
    font-size: 12px;
  }

  .proxy-hint p {
    margin: 8px 0 0;
    color: #82928f;
    font-size: 12px;
    line-height: 1.6;
  }

  .proxy-status {
    margin: 16px 0 0;
    color: #228365;
    font-size: 12px;
  }

  @media (max-width: 760px) {
    .settings-card {
      padding: 18px;
    }

    .settings-field {
      grid-template-columns: minmax(0, 1fr);
      gap: 8px;
    }

    .settings-field > label,
    .settings-label {
      padding-top: 0;
    }
  }

  :global(html[data-theme="dark"]) .editor-card {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .card-heading {
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .card-heading h2 {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .custom-config-note {
    border-color: #633f24;
    background: #332619;
    color: #e0c79c;
  }

  :global(html[data-theme="dark"]) .settings-tabs {
    background: #16302c;
  }

  :global(html[data-theme="dark"]) .settings-tab {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .settings-tab.active {
    background: #1d6f57;
    color: #eafff7;
    box-shadow: inset 0 -2px 0 #2f9f7d;
  }

  :global(html[data-theme="dark"]) .settings-field > label,
  :global(html[data-theme="dark"]) .settings-label {
    color: #cfe0da;
  }

  :global(html[data-theme="dark"]) .settings-control small,
  :global(html[data-theme="dark"]) .settings-cell label {
    color: #7f928c;
  }

  :global(html[data-theme="dark"]) .settings-control input,
  :global(html[data-theme="dark"]) .settings-control select,
  :global(html[data-theme="dark"]) .settings-control textarea {
    border-color: #2c4a44;
    background: #10231f;
  }

  :global(html[data-theme="dark"]) .settings-control input:focus,
  :global(html[data-theme="dark"]) .settings-control select:focus,
  :global(html[data-theme="dark"]) .settings-control textarea:focus {
    border-color: #2f9f7d;
    background: #0d1c19;
  }

  :global(html[data-theme="dark"]) .settings-user-row,
  :global(html[data-theme="dark"]) .settings-empty {
    border-color: #26423c;
    background: #122723;
  }

  :global(html[data-theme="dark"]) .settings-empty {
    border-style: dashed;
  }

  :global(html[data-theme="dark"]) .settings-warning {
    border-color: #4a3c1f;
    background: #2a2113;
  }

  :global(html[data-theme="dark"]) .settings-warning strong {
    color: #f0c67a;
  }

  :global(html[data-theme="dark"]) .settings-warning p {
    color: #bda87f;
  }

  :global(html[data-theme="dark"]) .switch {
    background: #3a4a45;
  }

  :global(html[data-theme="dark"]) .switch.on {
    background: #27b98f;
  }

  :global(html[data-theme="dark"]) .ghost-button {
    border-color: #2c4a44;
    background: #122723;
    color: #cfe0da;
  }

  :global(html[data-theme="dark"]) .proxy-hint {
    background: #20352d;
    border-color: #315747;
  }

  :global(html[data-theme="dark"]) .proxy-hint strong {
    color: #9ce1c2;
  }

  :global(html[data-theme="dark"]) .proxy-status {
    color: #8ee2c4;
  }
</style>
