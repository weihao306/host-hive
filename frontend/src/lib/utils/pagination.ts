/** Return a bounded window of page numbers around the current 1-based page. */
export function pageWindow(
  page: number,
  pageCount: number,
  width = 5,
): number[] {
  const count = Math.max(1, Math.floor(pageCount));
  const size = Math.max(1, Math.floor(width));
  const half = Math.floor(size / 2);
  const start = Math.min(
    Math.max(1, Math.floor(page) - half),
    Math.max(1, count - size + 1),
  );
  const end = Math.min(count, start + size - 1);
  return Array.from({ length: end - start + 1 }, (_, index) => start + index);
}
