<script lang="ts">
  import { onMount } from "svelte";
  import { changeCredentials, getAuthStatus } from "../lib/api/auth";
  import { ApiError } from "../lib/api/client";
  import AppShell from "../lib/components/layout/AppShell.svelte";
  import PageHeading from "../lib/components/layout/PageHeading.svelte";

  let username = $state("");
  let currentPassword = $state("");
  let newUsername = $state("");
  let newPassword = $state("");
  let confirmPassword = $state("");
  let errorMessage = $state("");
  let saving = $state(false);

  onMount(async () => {
    try {
      const status = await getAuthStatus();
      username = status.username;
    } catch {
      // 401 时 apiFetch 已跳转到登录页；其他错误保持用户名为空，由表单必填校验兜底。
    }
  });

  async function handleSubmit(event: SubmitEvent) {
    event.preventDefault();
    errorMessage = "";
    if (newPassword !== confirmPassword) {
      errorMessage = "两次输入的新密码不一致";
      return;
    }
    saving = true;
    try {
      await changeCredentials({
        username,
        current_password: currentPassword,
        new_username: newUsername,
        new_password: newPassword,
      });
      window.location.assign("/login");
    } catch (error) {
      if (error instanceof ApiError && error.status !== 0) {
        errorMessage =
          error.status === 401
            ? "当前用户名或密码不正确。"
            : error.status === 400
              ? "用户名须为 8 位、密码须为 16 位，且只能包含 ASCII 字母或数字。"
              : error.status === 409
                ? "用户名已存在。"
                : "无法更新凭证，请稍后重试。";
      } else {
        errorMessage = "无法连接到控制中心，请检查网络后重试。";
      }
    } finally {
      saving = false;
    }
  }
</script>

<AppShell active="settings" breadcrumb={[{ label: "系统" }, { label: "设置" }]}>
  <div class="settings-content">
    <PageHeading
      eyebrow="HOST HIVE / SETTINGS"
      title="设置"
      subtitle="管理控制中心的管理员账号与安全选项"
    />
    <div class="section-title">
      <h2>管理员账号</h2>
    </div>
    <section class="settings-card">
      <h2>修改登录凭证</h2>
      <p>更新用户名和密码后，当前会话将结束。请妥善保管新的登录凭证。</p>
      <form class="settings-form" onsubmit={handleSubmit}>
        <label>
          当前用户名
          <input
            name="username"
            autocomplete="username"
            required
            bind:value={username}
          />
        </label>
        <label>
          当前密码
          <input
            name="current_password"
            type="password"
            autocomplete="current-password"
            required
            bind:value={currentPassword}
          />
        </label>
        <label>
          新用户名（8 位字母或数字）
          <input
            name="new_username"
            minlength="8"
            maxlength="8"
            required
            bind:value={newUsername}
          />
        </label>
        <label>
          新密码（16 位字母或数字）
          <input
            name="new_password"
            type="password"
            minlength="16"
            maxlength="16"
            autocomplete="new-password"
            required
            bind:value={newPassword}
          />
        </label>
        <label>
          确认新密码
          <input
            name="confirm_password"
            type="password"
            minlength="16"
            maxlength="16"
            required
            bind:value={confirmPassword}
          />
        </label>
        <p class="settings-error" role="alert" hidden={errorMessage === ""}>
          {errorMessage}
        </p>
        <div class="settings-actions">
          <a class="cancel" href="/">取消</a>
          <button class="save" type="submit" disabled={saving}
            >保存并重新登录</button
          >
        </div>
      </form>
    </section>
  </div>
</AppShell>

<style>
  .settings-content {
    max-width: 760px;
    margin: 0 auto;
  }

  .settings-card {
    padding: 26px;
    border: 1px solid #e8efec;
    border-radius: 13px;
    background: #fff;
    box-shadow: 0 5px 16px rgba(24, 58, 54, 0.04);
  }

  .settings-card h2 {
    margin: 0;
    font-size: 17px;
  }

  .settings-card > p {
    margin: 8px 0 22px;
    color: #82928f;
    font-size: 13px;
    line-height: 1.6;
  }

  .settings-form {
    display: grid;
    gap: 17px;
  }

  .settings-form label {
    display: grid;
    gap: 7px;
    color: #344945;
    font-size: 12px;
    font-weight: 600;
  }

  .settings-form input {
    height: 42px;
    padding: 0 12px;
    border: 1px solid #dfe8e4;
    border-radius: 7px;
    background: #fbfcfb;
    color: #1c302e;
    font: inherit;
    font-weight: 400;
    outline: none;
  }

  .settings-form input:focus {
    border-color: #34b58d;
    box-shadow: 0 0 0 3px rgba(39, 185, 143, 0.13);
  }

  .settings-actions {
    display: flex;
    justify-content: flex-end;
    gap: 10px;
    margin-top: 5px;
  }

  .settings-actions button {
    padding: 10px 15px;
    border: 0;
    border-radius: 7px;
    font: inherit;
    font-size: 12px;
    cursor: pointer;
  }

  .settings-actions .save {
    background: #173e37;
    color: #f4fffc;
    font-weight: 600;
  }

  .settings-actions .save:disabled {
    opacity: 0.6;
    cursor: wait;
  }

  .settings-actions .cancel {
    display: inline-flex;
    align-items: center;
    padding: 10px 15px;
    border-radius: 7px;
    background: #f1f5f3;
    color: #526662;
    text-decoration: none;
    font-size: 12px;
  }

  .settings-error {
    margin: 0;
    padding: 10px 12px;
    border: 1px solid #f0d4d0;
    border-radius: 7px;
    background: #fff6f4;
    color: #ad4036;
    font-size: 12px;
  }

  .settings-error[hidden] {
    display: none;
  }

  :global(html[data-theme="dark"]) .settings-card {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .settings-card > p {
    color: #9aaba5;
  }

  :global(html[data-theme="dark"]) .settings-form label {
    color: #c3d1cb;
  }

  :global(html[data-theme="dark"]) .settings-form input {
    background: #202d29;
    color: #e1ece8;
    border-color: #364640;
  }

  :global(html[data-theme="dark"]) .settings-actions .cancel {
    background: #202d29;
    color: #a3b4ae;
  }

  :global(html[data-theme="dark"]) .settings-error {
    background: #382522;
    border-color: #633b33;
    color: #f0aaa0;
  }
</style>
