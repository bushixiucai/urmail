import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown, ShieldAlert, ShieldCheck } from "lucide-react";
import { formatH23DateTime } from "@/lib/format-h23";
import type { MessageDetail } from "./mailbox-api";

type Props = {
  authentication: MessageDetail["authentication"];
  score?: number;
  riskLevel?: MessageDetail["risk_level"];
  indicators?: MessageDetail["indicators"];
};

export function isHighPhishingRisk(
  score: number | undefined,
  level: Props["riskLevel"],
) {
  return score !== undefined
    ? score >= 0.6
    : level === "high" || level === "critical";
}

export function MailboxSecurityDetails({
  authentication,
  score,
  riskLevel,
  indicators,
}: Props) {
  const { t } = useTranslation();
  const id = useId();
  const [expanded, setExpanded] = useState(false);
  const containerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!expanded) return;
    const onPointerDown = (event: MouseEvent) => {
      if (
        containerRef.current &&
        !containerRef.current.contains(event.target as Node)
      ) {
        setExpanded(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        setExpanded(false);
      }
    };
    window.addEventListener("mousedown", onPointerDown, true);
    window.addEventListener("keydown", onKeyDown, true);
    return () => {
      window.removeEventListener("mousedown", onPointerDown, true);
      window.removeEventListener("keydown", onKeyDown, true);
    };
  }, [expanded]);
  const record =
    authentication?.source === "urmail-receive-dkim"
      ? authentication
      : undefined;
  const reason =
    record?.reason ??
    (authentication?.reason === "receive_proof_invalid" ||
    authentication?.reason === "receive_proof_content_changed"
      ? authentication.reason
      : "receive_proof_missing");
  const highRisk = isHighPhishingRisk(score, riskLevel);
  const failed = record?.status === "fail";
  const proofProblem =
    reason === "receive_proof_content_changed" ||
    reason === "receive_proof_invalid";
  const warnings: string[] = [];
  if (failed) warnings.push(t("page.webmail.auth_dkim_fail"));
  else if (proofProblem) warnings.push(t(`page.webmail.auth_reason_${reason}`));
  if (highRisk) warnings.push(t("page.webmail.security_high_risk"));
  const alert = warnings.length > 0;
  const label = alert
    ? warnings.join(" · ")
    : t(
        record?.status === "pass"
          ? "page.webmail.auth_dkim_pass"
          : "page.webmail.auth_details",
      );
  const detailRiskLevel = highRisk
    ? riskLevel === "critical"
      ? "critical"
      : "high"
    : riskLevel === "low" || riskLevel === "medium"
      ? riskLevel
      : undefined;

  return (
    <div ref={containerRef} className="relative inline-block min-w-0 text-xs">
      <button
        type="button"
        data-testid="security-badge-button"
        aria-expanded={expanded}
        aria-controls={id}
        onClick={() => setExpanded(!expanded)}
        className={`inline-flex items-center gap-1 rounded px-1.5 py-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring ${alert ? "bg-destructive/10 text-destructive font-semibold" : record?.status === "pass" ? "bg-emerald-500/10 text-emerald-700 dark:text-emerald-400" : "text-muted-foreground hover:underline"}`}
      >
        {alert ? (
          <ShieldAlert className="size-3.5" aria-hidden />
        ) : record?.status === "pass" ? (
          <ShieldCheck className="size-3.5" aria-hidden />
        ) : null}
        {label}
        <ChevronDown
          className={`size-3 ${expanded ? "rotate-180" : ""}`}
          aria-hidden
        />
      </button>
      {expanded && (
        <div
          id={id}
          data-testid="security-details-popover"
          className="absolute left-0 top-full mt-1.5 z-30 w-72 max-w-[calc(100vw-2rem)] space-y-1 rounded-lg border border-[var(--vellum-border,var(--border))] bg-[var(--vellum-surface,var(--background))] p-2.5 text-muted-foreground shadow-lg break-words"
        >
          {record && (
            <div>
              <div>{t("page.webmail.auth_receiver_source")}</div>
              <div>{t(`page.webmail.auth_dkim_${record.status}`)}</div>
              {record.domain && (
                <div>
                  {t("page.webmail.auth_domain")} · {record.domain}
                </div>
              )}
              {record.checked_at && (
                <div>
                  {t("page.webmail.auth_checked_at")} ·{" "}
                  <time dateTime={record.checked_at}>
                    {formatH23DateTime(record.checked_at)}
                  </time>
                </div>
              )}
            </div>
          )}
          <div>
            {t(`page.webmail.auth_reason_${reason}`, {
              defaultValue: t("page.webmail.auth_dkim_unknown"),
            })}
          </div>
          <div>{t("page.webmail.auth_spf_unknown")}</div>
          {detailRiskLevel && (
            <div>{t(`page.webmail.security_risk_${detailRiskLevel}`)}</div>
          )}
          {score !== undefined && (
            <div>
              {t("webmail_next.ai_phishing_score", { score: score.toFixed(2) })}
            </div>
          )}
          {indicators && indicators.length > 0 && (
            <ul className="list-disc list-inside">
              {indicators.map((indicator, i) => (
                <li key={i}>
                  {t(`page.webmail.security_indicator_${indicator.type}`, {
                    defaultValue: t("page.webmail.security_indicator_other"),
                  })}
                  {indicator.evidence && ` · ${indicator.evidence}`}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
