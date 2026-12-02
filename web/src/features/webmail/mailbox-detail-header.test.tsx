import { afterEach, describe, expect, it, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { MailboxDetailHeader } from "./mailbox-detail-header";
import type { MessageDetail } from "./mailbox-api";

vi.mock("react-i18next", () => ({
  useTranslation: () => ({
    t: (key: string, params?: { time?: string; score?: string }) =>
      params?.score
        ? `${key} ${params.score}`
        : params?.time
          ? `${key} [${params.time}]`
          : key,
    i18n: { language: "en" },
  }),
}));
afterEach(cleanup);
const message: MessageDetail = {
  uid: 1,
  uid_validity: 9,
  subject: "Mail",
  from: [{ email: "alice@example.test" }],
  date: "2026-10-30",
  flags: [],
  size: 1,
  attachments: [],
};

describe("receive authentication display", () => {
  it("keeps historical mail quiet and explains missing receiver evidence on request", () => {
    render(<MailboxDetailHeader message={message} dateText="2026-10-30" />);
    const details = screen.getByRole("button", {
      name: "page.webmail.auth_details",
    });
    expect(details.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByText("page.webmail.auth_dkim_unknown")).toBeNull();
    expect(
      screen.queryByText("page.webmail.auth_reason_receive_proof_missing"),
    ).toBeNull();
    fireEvent.click(details);
    expect(
      screen.getByText("page.webmail.auth_reason_receive_proof_missing"),
    ).toBeTruthy();
    expect(screen.getByText("page.webmail.auth_spf_unknown")).toBeTruthy();
  });
  it("keeps a high risk finding visible without a receiver record", () => {
    render(
      <MailboxDetailHeader
        message={{
          ...message,
          phishing: { score: 0.9, reasons: [], analyzed_at: "2026-10-30" },
        }}
        dateText="date"
      />,
    );
    const alert = screen.getByRole("button", {
      name: "page.webmail.security_high_risk",
    });
    expect(alert.className).toContain("text-destructive");
    fireEvent.click(alert);
    expect(
      screen.getByText("page.webmail.auth_reason_receive_proof_missing"),
    ).toBeTruthy();
  });
  it.each([
    { score: 0.6, highRisk: true },
    { score: 0.59, highRisk: false },
  ])(
    "keeps DKIM failure visible alongside a score-only phishing finding at $score",
    ({ score, highRisk }) => {
      render(
        <MailboxDetailHeader
          message={{
            ...message,
            authentication: {
              status: "fail",
              source: "urmail-receive-dkim",
              reason: "dkim_verification_failed",
            },
            phishing: { score },
          }}
          dateText="date"
        />,
      );
      const toggle = screen.getByRole("button", {
        name: /page.webmail.auth_dkim_fail/,
      });
      expect(
        toggle.textContent?.includes("page.webmail.security_high_risk"),
      ).toBe(highRisk);
      expect(toggle.className).toContain("text-destructive");
      fireEvent.click(toggle);
      const details = within(screen.getByTestId("security-details-popover"));
      expect(
        details.getByText("page.webmail.auth_reason_dkim_verification_failed"),
      ).toBeTruthy();
      expect(
        details.getByText(`webmail_next.ai_phishing_score ${score.toFixed(2)}`),
      ).toBeTruthy();
      expect(
        Boolean(details.queryByText("page.webmail.security_risk_high")),
      ).toBe(highRisk);
    },
  );
  it("does not accept an unsupported authentication source", () => {
    render(
      <MailboxDetailHeader
        message={{
          ...message,
          authentication: {
            status: "pass",
            source: "sender-header",
            reason: "dkim_verified",
          },
        }}
        dateText="date"
      />,
    );
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.auth_details" }),
    );
    expect(
      screen.getByText("page.webmail.auth_reason_receive_proof_missing"),
    ).toBeTruthy();
    expect(screen.queryByText("page.webmail.auth_dkim_pass")).toBeNull();
    expect(
      screen.queryByText("page.webmail.auth_reason_dkim_verified"),
    ).toBeNull();
  });

  it("renders checked_at through the shared h23 clock (QA P3-3)", () => {
    render(
      <MailboxDetailHeader
        message={{
          ...message,
          authentication: {
            status: "pass",
            source: "urmail-receive-dkim",
            reason: "dkim_verified",
            domain: "example.test",
            // Local-naive instant: deterministic across TZ setups.
            checked_at: "2026-10-30T08:00:00",
          },
        }}
        dateText="date"
      />,
    );
    fireEvent.click(
      screen.getByRole("button", { name: "page.webmail.auth_dkim_pass" }),
    );
    expect(screen.getByText("2026-10-30 08:00:00")).toBeTruthy();
    expect(screen.queryByText(/AM|PM/)).toBeNull();
  });

  it.each(["pass", "fail"] as const)(
    "shows the trusted DKIM %s result and its concrete evidence",
    (status) => {
      render(
        <MailboxDetailHeader
          message={{
            ...message,
            authentication: {
              status,
              source: "urmail-receive-dkim",
              reason:
                status === "pass"
                  ? "dkim_verified"
                  : "dkim_verification_failed",
              domain: "example.test",
              checked_at: "2026-10-30T08:00:00Z",
            },
          }}
          dateText="date"
        />,
      );
      expect(screen.getByText(`page.webmail.auth_dkim_${status}`)).toBeTruthy();
      fireEvent.click(
        screen.getByRole("button", {
          name: `page.webmail.auth_dkim_${status}`,
        }),
      );
      expect(
        screen.getByText(/example\.test$/, { selector: "div" }),
      ).toBeTruthy();
      expect(
        screen.getByText("page.webmail.auth_receiver_source"),
      ).toBeTruthy();
      expect(screen.getByText("page.webmail.auth_spf_unknown")).toBeTruthy();
    },
  );
});
