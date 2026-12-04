import { useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import { AlertCircle, AlertTriangle, CheckCircle2, X } from "lucide-react";
import { cn } from "@/lib/utils";

export type ToastVariant = "default" | "success" | "warning" | "destructive";

export interface ToastOptions {
  title?: string;
  description?: string;
  variant?: ToastVariant;
  duration?: number;
}

export interface ToastItem {
  id: string;
  title?: string;
  description?: string;
  variant: ToastVariant;
  duration: number;
}

const DEFAULT_DURATION = 4000;
const MAX_TOASTS = 5;

let counter = 0;
let toasts: ToastItem[] = [];
const listeners = new Set<() => void>();
const timers = new Map<string, ReturnType<typeof setTimeout>>();

function emit() {
  for (const listener of listeners) {
    listener();
  }
}

function dismissToast(id?: string) {
  if (!id) {
    for (const timer of timers.values()) clearTimeout(timer);
    timers.clear();
    toasts = [];
    emit();
    return;
  }
  const timer = timers.get(id);
  if (timer) {
    clearTimeout(timer);
    timers.delete(id);
  }
  const next = toasts.filter((item) => item.id !== id);
  if (next.length !== toasts.length) {
    toasts = next;
    emit();
  }
}

function addToast(input: ToastOptions | string): string {
  const opts: ToastOptions =
    typeof input === "string" ? { title: input } : input;
  const id = `toast-${++counter}`;
  const duration = opts.duration ?? DEFAULT_DURATION;
  const item: ToastItem = {
    id,
    title: opts.title,
    description: opts.description,
    variant: opts.variant ?? "default",
    duration,
  };
  toasts = [...toasts, item].slice(-MAX_TOASTS);
  emit();

  if (duration > 0) {
    const timer = setTimeout(() => dismissToast(id), duration);
    timers.set(id, timer);
  }
  return id;
}

export const toast = Object.assign(addToast, {
  success: (title: string, description?: string) =>
    addToast({ title, description, variant: "success" }),
  warning: (title: string, description?: string) =>
    addToast({ title, description, variant: "warning" }),
  error: (title: string, description?: string) =>
    addToast({ title, description, variant: "destructive" }),
  dismiss: dismissToast,
});

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

function getSnapshot() {
  return toasts;
}

export function useToast() {
  const items = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
  return {
    toasts: items,
    toast,
    dismiss: dismissToast,
  };
}

const variantClasses: Record<ToastVariant, string> = {
  default: "border-border bg-popover text-popover-foreground",
  success:
    "border-[var(--vellum-success-border)] bg-popover text-popover-foreground",
  warning:
    "border-[var(--vellum-warning-border)] bg-popover text-popover-foreground",
  destructive:
    "border-[var(--vellum-danger-border)] bg-popover text-popover-foreground",
};

function ToastIcon({ variant }: { variant: ToastVariant }) {
  if (variant === "success") {
    return (
      <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-[var(--vellum-success-text)]" />
    );
  }
  if (variant === "warning") {
    return (
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-[var(--vellum-warning-text)]" />
    );
  }
  if (variant === "destructive") {
    return (
      <AlertCircle className="mt-0.5 h-4 w-4 shrink-0 text-[var(--vellum-danger-text)]" />
    );
  }
  return null;
}

export function Toaster() {
  const { t } = useTranslation();
  const { toasts: items, dismiss } = useToast();

  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      aria-atomic="false"
      className="pointer-events-none fixed bottom-4 right-4 z-50 flex w-full max-w-sm flex-col gap-2 px-4 sm:px-0"
    >
      {items.map((item) => (
        <div
          key={item.id}
          role="status"
          className={cn(
            "pointer-events-auto flex items-start gap-2.5 rounded-lg border p-3.5 shadow-[var(--elev-toast,0_8px_20px_rgba(24,24,27,0.18))] animate-in fade-in-0 slide-in-from-bottom-2",
            variantClasses[item.variant],
          )}
        >
          <ToastIcon variant={item.variant} />
          <div className="min-w-0 flex-1">
            {item.title && (
              <p className="text-sm font-medium leading-snug">{item.title}</p>
            )}
            {item.description && (
              <p className="mt-0.5 text-xs text-muted-foreground">
                {item.description}
              </p>
            )}
          </div>
          <button
            type="button"
            onClick={() => dismiss(item.id)}
            aria-label={t("action.close")}
            className="rounded-sm p-0.5 text-muted-foreground opacity-70 transition-opacity hover:opacity-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      ))}
    </div>
  );
}
