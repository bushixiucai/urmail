import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { PluginSlotHost } from "./plugin-slot-host";

describe("PluginSlotHost declarative rendering", () => {
  it("renders declarative banner blocks natively without iframe", () => {
    const queryClient = new QueryClient();
    render(
      <QueryClientProvider client={queryClient}>
        <PluginSlotHost
          slot="workspace.mail.message.banner@1"
          slots={[
            {
              plugin_id: "demo-dlp",
              id: "dlp-banner",
              slot: "workspace.mail.message.banner@1",
              kind: "declarative",
              blocks: [
                {
                  type: "banner",
                  tone: "warning",
                  title: "DLP Warning",
                  description: "External recipient detected",
                },
              ],
            },
          ]}
        />
      </QueryClientProvider>,
    );

    expect(screen.getByText("DLP Warning")).toBeTruthy();
    expect(screen.getByText("External recipient detected")).toBeTruthy();
    expect(document.querySelector("iframe")).toBeNull();
  });
});
