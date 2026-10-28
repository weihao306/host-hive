import { writable } from "svelte/store";

export type ThemePreference = "system" | "light" | "dark";
export type ResolvedTheme = "light" | "dark";

// 主题协议与旧前端保持一致：localStorage key 为 host-hive-theme，值为 system/light/dark。
const STORAGE_KEY = "host-hive-theme";

function readStoredPreference(): ThemePreference {
  try {
    const stored = localStorage.getItem(STORAGE_KEY);
    if (stored === "light" || stored === "dark" || stored === "system") {
      return stored;
    }
  } catch {
    // localStorage 不可用时按跟随系统处理。
  }
  return "system";
}

export function resolveTheme(
  preference: ThemePreference,
  prefersDark: boolean,
): ResolvedTheme {
  if (preference === "system") {
    return prefersDark ? "dark" : "light";
  }
  return preference;
}

export const themePreference = writable<ThemePreference>(
  readStoredPreference(),
);

export function setThemePreference(preference: ThemePreference): void {
  try {
    localStorage.setItem(STORAGE_KEY, preference);
  } catch {
    // 存储失败时仍应用本次选择。
  }
  themePreference.set(preference);
}

// initTheme 应用当前主题并监听系统外观变化，返回清理函数；组件销毁时必须调用返回值。
export function initTheme(): () => void {
  const media = window.matchMedia("(prefers-color-scheme: dark)");
  const apply = (preference: ThemePreference) => {
    const resolved = resolveTheme(preference, media.matches);
    document.documentElement.dataset.theme = resolved;
    document.documentElement.style.colorScheme = resolved;
  };
  const unsubscribe = themePreference.subscribe(apply);
  const onMediaChange = () => {
    if (readStoredPreference() === "system") {
      apply("system");
    }
  };
  media.addEventListener("change", onMediaChange);
  return () => {
    unsubscribe();
    media.removeEventListener("change", onMediaChange);
  };
}
