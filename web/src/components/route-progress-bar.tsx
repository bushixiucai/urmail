import { useEffect, useRef, useState } from "react";
import { useLocation } from "react-router-dom";
import { useTranslation } from "react-i18next";

let activeFallbackCount = 0;
const listeners = new Set<() => void>();

function notifyListeners() {
  for (const listener of listeners) {
    listener();
  }
}

export function RouteProgressFallback() {
  const { t } = useTranslation();

  useEffect(() => {
    activeFallbackCount += 1;
    notifyListeners();
    return () => {
      activeFallbackCount = Math.max(0, activeFallbackCount - 1);
      notifyListeners();
    };
  }, []);

  return (
    <div className="min-h-[40vh] flex items-center justify-center text-sm text-muted-foreground">
      {t("state.loading")}
    </div>
  );
}

export function RouteProgressBar() {
  const location = useLocation();
  const prevPathRef = useRef(location.pathname);
  const [fallbackActive, setFallbackActive] = useState(
    () => activeFallbackCount > 0,
  );
  const [routeAnimating, setRouteAnimating] = useState(false);

  useEffect(() => {
    const sync = () => {
      setFallbackActive(activeFallbackCount > 0);
    };
    listeners.add(sync);
    sync();
    return () => {
      listeners.delete(sync);
    };
  }, []);

  useEffect(() => {
    if (prevPathRef.current === location.pathname) {
      return;
    }
    prevPathRef.current = location.pathname;
    setRouteAnimating(true);
    const timer = window.setTimeout(() => {
      setRouteAnimating(false);
    }, 150);
    return () => window.clearTimeout(timer);
  }, [location.pathname]);

  const active = fallbackActive || routeAnimating;

  if (!active) {
    return null;
  }

  return (
    <div
      aria-hidden="true"
      data-testid="route-progress-bar"
      className="fixed inset-x-0 top-0 z-50 h-[2px] pointer-events-none overflow-hidden"
    >
      <div className="h-full w-full bg-primary animate-in fade-in slide-in-from-left duration-150" />
    </div>
  );
}
