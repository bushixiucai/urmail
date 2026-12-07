import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { installPreloadErrorRecovery } from "@/app/app-error-boundary";
import { WebmailApp } from "./WebmailApp";
import "@/index.css";

installPreloadErrorRecovery();

const container = document.getElementById("root");
if (!container) {
  throw new Error("root element is missing from index.html");
}

declare global {
  interface Window {
    __urmailBooted?: boolean;
  }
}
window.__urmailBooted = true;

createRoot(container).render(
  <StrictMode>
    <WebmailApp />
  </StrictMode>,
);
