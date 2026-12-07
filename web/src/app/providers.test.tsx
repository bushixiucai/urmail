import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { useTranslation } from "react-i18next";

function TranslatedProbe() {
  const { t, i18n } = useTranslation();
  return (
    <div data-testid="i18n-probe">
      {i18n.isInitialized ? "init" : "uninit"}:{t("state.loading")}
    </div>
  );
}

describe("I18nProvider", () => {
  beforeEach(() => {
    vi.resetModules();
  });

  it("initializes i18next even when the catalogue fetch fails", async () => {
    vi.doMock("@/lib/api/client", () => ({
      request: vi.fn().mockRejectedValue(new Error("502 Bad Gateway")),
    }));

    const { I18nProvider } = await import("./providers");

    render(
      <I18nProvider>
        <TranslatedProbe />
      </I18nProvider>,
    );

    await waitFor(() => {
      expect(screen.getByTestId("i18n-probe").textContent).toContain(
        "init:state.loading",
      );
    });
  });
});
