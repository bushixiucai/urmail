import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { ConsoleApp } from "./ConsoleApp";
import "@/index.css";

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
    <ConsoleApp />
  </StrictMode>,
);
