<script lang="ts">
  import { onMount } from "svelte";
  import { logout } from "../../api/auth";

  let open = $state(false);
  let busy = $state(false);
  let trigger: HTMLButtonElement | undefined = $state();
  let container: HTMLSpanElement | undefined = $state();

  function close(focusTrigger = false) {
    open = false;
    if (focusTrigger) {
      trigger?.focus();
    }
  }

  async function handleLogout() {
    if (busy) {
      return;
    }
    busy = true;
    try {
      await logout();
    } finally {
      // 与旧前端一致：无论注销请求成功与否都回到登录页。
      window.location.assign("/login");
    }
  }

  onMount(() => {
    const onDocumentClick = (event: MouseEvent) => {
      if (
        container &&
        event.target instanceof Node &&
        !container.contains(event.target)
      ) {
        close();
      }
    };
    const onKeydown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        close(true);
      }
    };
    document.addEventListener("click", onDocumentClick);
    document.addEventListener("keydown", onKeydown);
    return () => {
      document.removeEventListener("click", onDocumentClick);
      document.removeEventListener("keydown", onKeydown);
    };
  });
</script>

<span bind:this={container}>
  <button
    bind:this={trigger}
    class="avatar account-trigger"
    type="button"
    aria-label="管理员菜单"
    aria-haspopup="menu"
    aria-expanded={open}
    title="管理员菜单"
    disabled={busy}
    onclick={() => (open = !open)}
  >
    管
  </button>
  {#if open}
    <div class="account-menu" role="menu">
      <button type="button" role="menuitem" onclick={handleLogout}
        >退出登录</button
      >
    </div>
  {/if}
</span>
