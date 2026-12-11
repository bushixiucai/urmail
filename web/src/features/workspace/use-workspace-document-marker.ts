import { useLayoutEffect } from "react";

/**
 * 在 /workspace 期间给 <html> 打上 `data-ws-surface`，供 theme-default.css 里的
 * 工作台表单控件规则使用（WorkspaceShell 与独立渲染的 WebmailNextWorkbench 都会调用）。
 *
 * 取代原先的 `body:has([data-um-workspace])`：:has() 挂在 body 上会让页面中任意
 * DOM 变更都触发大范围样式失效，属性选择器没有这个代价。
 *
 * 邮件工作台通常嵌在 WorkspaceShell 里（两者同时挂载），因此用引用计数：
 * 只有最后一个使用者卸载时才移除属性。
 */
let activeUsers = 0;

export function useWorkspaceDocumentMarker(): void {
  useLayoutEffect(() => {
    const root = document.documentElement;
    activeUsers += 1;
    root.setAttribute("data-ws-surface", "");
    return () => {
      activeUsers -= 1;
      if (activeUsers <= 0) {
        activeUsers = 0;
        root.removeAttribute("data-ws-surface");
      }
    };
  }, []);
}
