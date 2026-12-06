import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { TgApp } from "./TgApp";
import "@/index.css";

const container = document.getElementById("root");
if (!container) {
  throw new Error("root element is missing from index.html");
}

createRoot(container).render(
  <StrictMode>
    <TgApp />
  </StrictMode>,
);
