<script lang="ts">
  import { login } from "../lib/api/auth";
  import { ApiError } from "../lib/api/client";

  let username = $state("");
  let password = $state("");
  let passwordVisible = $state(false);
  let errorMessage = $state("");
  let submitting = $state(false);
  let passwordInput: HTMLInputElement | undefined = $state();

  function togglePassword() {
    passwordVisible = !passwordVisible;
    passwordInput?.focus();
  }

  async function handleSubmit(event: SubmitEvent) {
    event.preventDefault();
    errorMessage = "";
    submitting = true;
    try {
      await login(username, password);
      window.location.assign("/");
    } catch (error) {
      if (error instanceof ApiError && error.status !== 0) {
        errorMessage =
          error.status === 401
            ? "用户名或密码不正确，请重试。"
            : "暂时无法登录，请稍后重试。";
        if (error.status === 401) {
          passwordInput?.select();
        }
      } else {
        errorMessage = "无法连接到控制中心，请检查网络后重试。";
      }
    } finally {
      submitting = false;
    }
  }
</script>

<div class="login-page">
  <aside class="brand-panel" aria-label="Host Hive 产品介绍">
    <a class="login-brand" href="/login" aria-label="Host Hive 登录页">
      <span class="login-brand-mark" aria-hidden="true">h</span>
      <span
        ><span class="login-brand-name">Host Hive</span><span
          class="login-brand-caption">SERVER CONTROL</span
        ></span
      >
    </a>
    <div class="orb" aria-hidden="true"></div>
    <div class="glow" aria-hidden="true"></div>
    <section class="panel-copy">
      <div class="login-eyebrow">SERVER MANAGEMENT</div>
      <h1>让服务器管理<br />清晰而简单</h1>
      <p>在一个安全、直观的控制台中，查看主机状态并管理你的基础设施。</p>
    </section>
    <div class="security-note">
      <span class="security-icon" aria-hidden="true">
        <svg viewBox="0 0 24 24" fill="none">
          <path
            d="M12 3 5 6v5c0 4.7 2.9 8.2 7 10 4.1-1.8 7-5.3 7-10V6l-7-3Z"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linejoin="round"
          />
          <path
            d="m9 12 2 2 4-4"
            stroke="currentColor"
            stroke-width="1.6"
            stroke-linecap="round"
            stroke-linejoin="round"
          />
        </svg>
      </span>
      <span>安全连接 · 仅限授权管理员访问</span>
    </div>
  </aside>
  <main class="login-main">
    <div class="login-wrap">
      <a class="login-brand mobile-brand" href="/login">
        <span class="login-brand-mark" aria-hidden="true">h</span>
        <span
          ><span class="login-brand-name">Host Hive</span><span
            class="login-brand-caption">SERVER CONTROL</span
          ></span
        >
      </a>
      <header class="login-heading">
        <div class="login-eyebrow">欢迎回来</div>
        <h2>登录控制台</h2>
        <p>输入管理员凭证以继续访问 Host Hive。</p>
      </header>
      <section class="login-card" aria-label="管理员登录">
        <form onsubmit={handleSubmit} novalidate>
          <div class="field">
            <label for="username">用户名</label>
            <div class="input-wrap">
              <!-- svelte-ignore a11y_autofocus -- 与旧登录页一致：打开页面即聚焦用户名输入框 -->
              <input
                id="username"
                name="username"
                autocomplete="username"
                autocapitalize="none"
                spellcheck="false"
                placeholder="请输入管理员用户名"
                required
                autofocus
                bind:value={username}
              />
            </div>
          </div>
          <div class="field">
            <label for="password">密码</label>
            <div class="input-wrap">
              <input
                bind:this={passwordInput}
                id="password"
                name="password"
                type={passwordVisible ? "text" : "password"}
                autocomplete="current-password"
                placeholder="请输入登录密码"
                required
                bind:value={password}
              />
              <button
                class="password-toggle"
                type="button"
                aria-label={passwordVisible ? "隐藏密码" : "显示密码"}
                aria-pressed={passwordVisible}
                onclick={togglePassword}
              >
                <svg viewBox="0 0 24 24" fill="none" aria-hidden="true">
                  <path
                    d="M3 12s3.2-6 9-6 9 6 9 6-3.2 6-9 6-9-6-9-6Z"
                    stroke="currentColor"
                    stroke-width="1.6"
                  />
                  <circle
                    cx="12"
                    cy="12"
                    r="2.5"
                    stroke="currentColor"
                    stroke-width="1.6"
                  />
                </svg>
              </button>
            </div>
            <div class="field-help">
              <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
                <rect
                  x="3"
                  y="7"
                  width="10"
                  height="7"
                  rx="2"
                  stroke="currentColor"
                  stroke-width="1.3"
                />
                <path
                  d="M5.5 7V5a2.5 2.5 0 0 1 5 0v2"
                  stroke="currentColor"
                  stroke-width="1.3"
                  stroke-linecap="round"
                />
              </svg>
              <span>登录信息仅用于验证管理员身份</span>
            </div>
          </div>
          <p
            class="login-error"
            role="alert"
            aria-live="polite"
            hidden={errorMessage === ""}
          >
            {errorMessage}
          </p>
          <button class="submit" type="submit" disabled={submitting}>
            <span>{submitting ? "正在验证…" : "登录控制台"}</span>
            <svg viewBox="0 0 20 20" fill="none" aria-hidden="true">
              <path
                d="M4 10h11m-4-4 4 4-4 4"
                stroke="currentColor"
                stroke-width="1.6"
                stroke-linecap="round"
                stroke-linejoin="round"
              />
            </svg>
          </button>
        </form>
        <div class="card-foot">
          <svg viewBox="0 0 16 16" fill="none" aria-hidden="true">
            <path
              d="M8 1.8 3.2 3.9v3.4c0 3.2 2 5.6 4.8 6.9 2.8-1.3 4.8-3.7 4.8-6.9V3.9L8 1.8Z"
              stroke="currentColor"
              stroke-width="1.2"
            />
            <path
              d="m6 7.8 1.3 1.3L10 6.4"
              stroke="currentColor"
              stroke-width="1.2"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
          </svg>
          <span>凭证经过加密验证，不会在浏览器中保存</span>
        </div>
      </section>
      <footer class="page-foot">Host Hive · Server Control</footer>
    </div>
  </main>
</div>

<style>
  .login-page {
    display: grid;
    grid-template-columns: minmax(250px, 34%) 1fr;
    min-height: 100vh;
    background: #f5f8f6;
  }

  .brand-panel {
    position: relative;
    display: flex;
    min-height: 100vh;
    flex-direction: column;
    justify-content: space-between;
    overflow: hidden;
    padding: 34px 38px;
    background: #142a29;
    color: #f2fbf8;
  }

  .login-brand {
    position: relative;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: 12px;
    text-decoration: none;
    color: inherit;
  }

  .login-brand-mark {
    display: grid;
    width: 42px;
    height: 42px;
    place-items: center;
    border-radius: 13px;
    background: linear-gradient(145deg, #67e8c2, #21b894);
    color: #12332e;
    font-size: 25px;
    font-weight: 800;
    line-height: 1;
  }

  .login-brand-name {
    display: block;
    font-size: 17px;
    font-weight: 700;
    letter-spacing: -0.3px;
  }

  .login-brand-caption {
    display: block;
    margin-top: 3px;
    color: #86a19a;
    font-size: 10px;
    letter-spacing: 1.5px;
  }

  .panel-copy {
    position: relative;
    z-index: 1;
    max-width: 380px;
    margin: -40px auto 0;
  }

  .login-eyebrow {
    display: flex;
    align-items: center;
    gap: 9px;
    color: #75d9b8;
    font-size: 11px;
    font-weight: 700;
    letter-spacing: 1.4px;
    text-transform: uppercase;
  }

  .login-eyebrow::before {
    width: 20px;
    height: 1px;
    background: #53c9a5;
    content: "";
  }

  .panel-copy h1 {
    max-width: 360px;
    margin: 21px 0 14px;
    font-size: clamp(30px, 4vw, 46px);
    line-height: 1.2;
    letter-spacing: -1.4px;
  }

  .panel-copy p {
    max-width: 330px;
    margin: 0;
    color: #a4b8b2;
    font-size: 15px;
    line-height: 1.9;
  }

  .security-note {
    position: relative;
    z-index: 1;
    display: flex;
    align-items: center;
    gap: 11px;
    color: #8da49d;
    font-size: 12px;
  }

  .security-icon {
    display: grid;
    width: 34px;
    height: 34px;
    place-items: center;
    border: 1px solid #34504a;
    border-radius: 10px;
    color: #73d7b7;
  }

  .security-icon svg {
    width: 17px;
    height: 17px;
  }

  .orb {
    position: absolute;
    width: 330px;
    height: 330px;
    right: -155px;
    top: 25%;
    border: 1px solid rgba(103, 232, 194, 0.13);
    border-radius: 50%;
  }

  .orb::before,
  .orb::after {
    position: absolute;
    border: 1px solid rgba(103, 232, 194, 0.09);
    border-radius: 50%;
    content: "";
  }

  .orb::before {
    inset: 34px;
  }

  .orb::after {
    inset: 74px;
  }

  .glow {
    position: absolute;
    width: 240px;
    height: 240px;
    right: -95px;
    top: 34%;
    border-radius: 50%;
    background: #21b894;
    filter: blur(125px);
    opacity: 0.18;
  }

  .login-main {
    display: grid;
    min-width: 0;
    place-items: center;
    padding: 48px 28px;
  }

  .login-wrap {
    width: min(100%, 430px);
  }

  .mobile-brand {
    display: none;
  }

  .login-heading {
    margin-bottom: 28px;
  }

  .login-heading .login-eyebrow {
    color: #279b7d;
    letter-spacing: 1.15px;
  }

  .login-heading h2 {
    margin: 14px 0 8px;
    font-size: 27px;
    letter-spacing: -0.65px;
  }

  .login-heading p {
    margin: 0;
    color: #82928f;
    font-size: 14px;
    line-height: 1.7;
  }

  .login-card {
    padding: 32px;
    border: 1px solid #e8efec;
    border-radius: 16px;
    background: #fff;
    box-shadow: 0 12px 34px rgba(24, 58, 54, 0.07);
  }

  .field {
    display: grid;
    gap: 8px;
    margin-bottom: 19px;
  }

  .field label {
    color: #344945;
    font-size: 13px;
    font-weight: 600;
  }

  .input-wrap {
    position: relative;
  }

  .field input {
    width: 100%;
    height: 48px;
    padding: 0 14px;
    border: 1px solid #dfe8e4;
    border-radius: 9px;
    outline: none;
    background: #fbfcfb;
    color: #1c302e;
    font: inherit;
    font-size: 14px;
    transition:
      border-color 0.16s,
      box-shadow 0.16s,
      background 0.16s;
  }

  .field input::placeholder {
    color: #aab7b3;
  }

  .field input:hover {
    border-color: #b8cbc4;
  }

  .field input:focus {
    border-color: #34b58d;
    background: #fff;
    box-shadow: 0 0 0 3px rgba(39, 185, 143, 0.13);
  }

  .field-help {
    display: flex;
    align-items: center;
    gap: 6px;
    color: #98a6a2;
    font-size: 11px;
  }

  .field-help svg {
    width: 13px;
    height: 13px;
    flex: none;
  }

  .password-toggle {
    position: absolute;
    top: 50%;
    right: 12px;
    display: grid;
    width: 30px;
    height: 30px;
    transform: translateY(-50%);
    place-items: center;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: #82928f;
    cursor: pointer;
  }

  .password-toggle:hover {
    background: #f0f5f2;
    color: #347762;
  }

  .password-toggle svg {
    width: 17px;
    height: 17px;
  }

  .login-error {
    margin: 0 0 16px;
    padding: 10px 12px;
    border: 1px solid #f0d4d0;
    border-radius: 8px;
    background: #fff6f4;
    color: #ad4036;
    font-size: 13px;
    line-height: 1.5;
  }

  .login-error[hidden] {
    display: none;
  }

  .submit {
    display: flex;
    width: 100%;
    height: 48px;
    align-items: center;
    justify-content: center;
    gap: 9px;
    margin-top: 7px;
    border: 0;
    border-radius: 9px;
    background: #173e37;
    color: #f4fffc;
    font: inherit;
    font-size: 14px;
    font-weight: 650;
    cursor: pointer;
    box-shadow: 0 4px 10px rgba(23, 62, 55, 0.13);
    transition:
      background 0.16s,
      transform 0.16s,
      box-shadow 0.16s;
  }

  .submit:hover {
    transform: translateY(-1px);
    background: #205448;
    box-shadow: 0 7px 15px rgba(23, 62, 55, 0.17);
  }

  .submit:focus-visible,
  .password-toggle:focus-visible {
    outline: 3px solid rgba(39, 185, 143, 0.35);
    outline-offset: 2px;
  }

  .submit:disabled {
    transform: none;
    opacity: 0.7;
    cursor: wait;
  }

  .submit svg {
    width: 16px;
    height: 16px;
  }

  .card-foot {
    display: flex;
    align-items: center;
    justify-content: center;
    gap: 7px;
    margin-top: 21px;
    color: #93a19d;
    font-size: 11px;
  }

  .card-foot svg {
    width: 14px;
    height: 14px;
    color: #329879;
  }

  .page-foot {
    margin-top: 24px;
    text-align: center;
    color: #a0ada9;
    font-size: 11px;
  }

  :global(html[data-theme="dark"]) .login-page {
    background: #111a18;
  }

  :global(html[data-theme="dark"]) .login-card {
    background: #1a2522;
    border-color: #2c3a36;
  }

  :global(html[data-theme="dark"]) .login-heading h2,
  :global(html[data-theme="dark"]) .field label {
    color: #e1ece8;
  }

  :global(html[data-theme="dark"]) .field input {
    background: #202d29;
    color: #e1ece8;
    border-color: #364640;
  }

  :global(html[data-theme="dark"]) .field input:focus {
    background: #202d29;
  }

  :global(html[data-theme="dark"]) .login-error {
    background: #382522;
    border-color: #633b33;
    color: #f0aaa0;
  }

  @media (max-width: 760px) {
    .login-page {
      grid-template-columns: 1fr;
    }

    .brand-panel {
      display: none;
    }

    .login-main {
      min-height: 100vh;
      padding: 34px 20px;
    }

    .mobile-brand {
      display: flex;
      align-items: center;
      gap: 10px;
      margin-bottom: 42px;
    }

    .mobile-brand .login-brand-mark {
      width: 36px;
      height: 36px;
      border-radius: 11px;
      font-size: 22px;
    }

    .mobile-brand .login-brand-name {
      font-size: 16px;
    }

    .mobile-brand .login-brand-caption {
      font-size: 9px;
    }

    .login-wrap {
      width: min(100%, 420px);
    }

    .login-heading h2 {
      font-size: 25px;
    }
  }

  @media (max-width: 420px) {
    .login-main {
      padding: 25px 16px;
    }

    .mobile-brand {
      margin-bottom: 34px;
    }

    .login-card {
      padding: 24px 20px;
      border-radius: 13px;
    }

    .login-heading {
      margin-bottom: 22px;
    }
  }
</style>
