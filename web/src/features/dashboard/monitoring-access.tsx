import "@/features/webmail-next/theme-vellum.css";
import { useEffect, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { composeAbortSignal, getSessionToken } from "@/lib/api/client";
import { getMailboxToken } from "@/features/webmail/mailbox-api";
import {
  grafanaEntry,
  isGrafanaEntry,
  monitoringTarget,
} from "./monitoring-target";

type Access =
  "checking" | "login" | "ready" | "relogin" | "denied" | "mailbox" | "failed";

async function checkAccess(signal: AbortSignal): Promise<Access> {
  const panel = getSessionToken();
  const mailbox = getMailboxToken();
  const probe = (path: string, token: string | null, method = "GET") =>
    fetch(path, {
      method,
      signal,
      cache: "no-store",
      credentials: "same-origin",
      redirect: "error",
      headers: token ? { Authorization: "Bearer " + token } : {},
    });
  const checkMailbox = async () => {
    const response = await probe("/api/v1/mailbox/session", mailbox, "HEAD");
    if (response.status === 204) return "mailbox";
    if (response.status === 401 || response.status === 403) return "login";
    return "failed";
  };

  if (!panel && mailbox) {
    const result = await checkMailbox();
    if (result !== "login") return result;
  }
  const response = await probe("/api/v1/auth/dashboard", panel);
  if (response.status === 401)
    return panel && mailbox ? checkMailbox() : "login";
  if (response.status === 403) return "denied";
  if (
    response.status === 503 &&
    (await response.json()).error?.code === "FEATURE_UNAVAILABLE"
  ) {
    return panel && mailbox ? checkMailbox() : "login";
  }
  if (response.status !== 200) return "failed";
  const { browser_session_ready: ready } = await response.json();
  if (ready === true) return "ready";
  return ready === false ? "relogin" : "failed";
}

export function MonitoringAccessPage() {
  const location = useLocation();
  const navigate = useNavigate();
  const { t } = useTranslation();
  const [access, setAccess] = useState<Access>("checking");
  const [attempt, setAttempt] = useState(0);
  const target = monitoringTarget(
    location.pathname + location.search + location.hash,
  );
  const login = "/login?" + new URLSearchParams({ returnTo: target });
  const interrupted = isGrafanaEntry(location.search);
  const afterLogin = location.state?.dashboardLogin === true;

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    const timeout = composeAbortSignal(10_000, controller.signal);
    async function check() {
      try {
        const result = await checkAccess(timeout.signal);
        if (!active) return;
        if (result === "ready") {
          // A marked request that returned the shell already tried Grafana.
          // Wait for an explicit retry before issuing another document request.
          if (!interrupted) window.location.replace(grafanaEntry(target));
          else if (attempt === 0) setAccess("relogin");
          else window.location.reload();
        } else if (result === "login") {
          if (afterLogin) setAccess("relogin");
          else navigate(login, { replace: true });
        } else {
          setAccess(result);
        }
      } catch {
        if (active) setAccess("failed");
      } finally {
        timeout.cleanup();
      }
    }
    void check();
    return () => {
      active = false;
      controller.abort();
      timeout.cleanup();
    };
  }, [afterLogin, attempt, interrupted, login, navigate, target]);

  return (
    <main className="vellum-shell mx-auto flex min-h-screen max-w-md flex-col justify-center gap-4 bg-background px-6 text-foreground">
      <h1 className="text-xl font-semibold">{t("monitoring.title")}</h1>
      <p role="status" aria-live="polite">
        {t("monitoring." + access)}
      </p>
      {(access === "denied" || access === "mailbox") && (
        <Link to="/webmail" className="font-medium text-primary underline">
          {t("monitoring.webmail")}
        </Link>
      )}
      {(access === "mailbox" || access === "relogin") && (
        <Link to={login} className="font-medium text-primary underline">
          {t("monitoring.sign_in")}
        </Link>
      )}
      {(access === "failed" || access === "relogin") && (
        <Button
          onClick={() => {
            setAccess("checking");
            setAttempt((n) => n + 1);
          }}
        >
          {t("monitoring.retry")}
        </Button>
      )}
    </main>
  );
}
