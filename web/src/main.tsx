import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { installPreloadErrorRecovery } from "@/app/app-error-boundary";
import { App } from "@/App";
import { loadWorkspaceShell } from "@/app/surface-prefetch";
import { warmInitialRoute } from "@/app/workspace-route-prefetch";
import "@/index.css";
import "@/features/webmail-next/theme-default.css";

installPreloadErrorRecovery();

// Start fetching the workspace shell + current page chunk now rather than after
// the auth probe resolves and the guard renders (removes a cold-start waterfall).
warmInitialRoute(window.location.pathname, loadWorkspaceShell);

const container = document.getElementById("root");
if (!container) {
  throw new Error("root element is missing from index.html");
}

// Tell the index.html boot-failure watchdog that the module graph survived
// (vendor chunks loaded, React mounted). See the inline script in index.html.
declare global {
  interface Window {
    __urmailBooted?: boolean;
  }
}
window.__urmailBooted = true;

createRoot(container).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
