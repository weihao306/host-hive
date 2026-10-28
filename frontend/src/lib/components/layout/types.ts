export interface BreadcrumbItem {
  label: string;
  href?: string;
}

// 侧边栏当前高亮的主导航项。
export type MainNavKey = "overview" | "nodes" | "settings";
