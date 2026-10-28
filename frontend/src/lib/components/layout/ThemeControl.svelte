<script lang="ts">
  import {
    setThemePreference,
    themePreference,
    type ThemePreference,
  } from "../../stores/theme";

  const options: Array<{
    value: ThemePreference;
    icon: string;
    label: string;
    ariaLabel: string;
  }> = [
    { value: "system", icon: "◐", label: "自动", ariaLabel: "跟随系统" },
    { value: "light", icon: "☀", label: "白天", ariaLabel: "白天模式" },
    { value: "dark", icon: "☾", label: "黑夜", ariaLabel: "黑夜模式" },
  ];
</script>

<div class="theme-control" role="group" aria-label="外观">
  {#each options as option (option.value)}
    <button
      class="theme-option"
      class:active={$themePreference === option.value}
      type="button"
      aria-label={option.ariaLabel}
      aria-pressed={$themePreference === option.value}
      title={option.ariaLabel}
      onclick={() => setThemePreference(option.value)}
    >
      <span aria-hidden="true">{option.icon}</span>
      <span class="theme-option-label">{option.label}</span>
    </button>
  {/each}
</div>
