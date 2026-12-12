import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ChevronDown } from "lucide-react";
import type { ButtonNode, MenuNode } from "@urmail/dsl";
import { Button } from "@/components/ui/button";
import { ConfirmDialog } from "@/components/ui/notice-dialog";
import { cn } from "@/lib/utils";
import { useResolve, useRunActions, useText } from "../runtime";
import type { NodeProps } from "./shared";

export function ButtonView({ node, path }: NodeProps<ButtonNode>) {
  const resolve = useResolve();
  const text = useText();
  const run = useRunActions();
  const [pending, setPending] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const label = text(node.label);
  const disabled = Boolean(resolve(node.disabled)) || pending;

  const exec = async () => {
    setPending(true);
    try {
      await run(node.on_click, `${path}/on_click`);
    } finally {
      setPending(false);
    }
  };

  return (
    <>
      <Button
        type="button"
        data-dsl="button"
        size="sm"
        variant={
          node.tone === "primary"
            ? "default"
            : node.tone === "danger"
              ? "destructive"
              : "outline"
        }
        disabled={disabled}
        aria-busy={pending || undefined}
        onClick={() => {
          if (node.confirm) setConfirming(true);
          else void exec();
        }}
      >
        {label}
      </Button>
      {node.confirm && (
        <ConfirmDialog
          open={confirming}
          onOpenChange={setConfirming}
          title={text(node.confirm.title) || label}
          description={text(node.confirm.text)}
          destructive={node.tone === "danger"}
          onConfirm={async () => {
            setConfirming(false);
            await exec();
          }}
        />
      )}
    </>
  );
}

export function MenuView({ node, path }: NodeProps<MenuNode>) {
  const { t } = useTranslation();
  const resolve = useResolve();
  const text = useText();
  const run = useRunActions();
  const id = useId();
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const items = Array.isArray(node.items) ? node.items : [];

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    document.addEventListener("mousedown", onDown);
    const first = rootRef.current?.querySelector<HTMLElement>(
      '[role="menuitem"]:not([disabled])',
    );
    first?.focus();
    return () => document.removeEventListener("mousedown", onDown);
  }, [open]);

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "Escape") {
      e.preventDefault();
      setOpen(false);
      rootRef.current?.querySelector<HTMLElement>("[aria-haspopup]")?.focus();
      return;
    }
    if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
    e.preventDefault();
    const nodes = Array.from(
      rootRef.current?.querySelectorAll<HTMLElement>(
        '[role="menuitem"]:not([disabled])',
      ) ?? [],
    );
    if (!nodes.length) return;
    const idx = nodes.indexOf(document.activeElement as HTMLElement);
    const next =
      e.key === "ArrowDown"
        ? (idx + 1) % nodes.length
        : (idx - 1 + nodes.length) % nodes.length;
    nodes[next].focus();
  };

  return (
    <div
      ref={rootRef}
      data-dsl="menu"
      className="relative inline-block"
      onKeyDown={onKeyDown}
    >
      <Button
        type="button"
        size="sm"
        variant="outline"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? `${id}-menu` : undefined}
        onClick={() => setOpen((v) => !v)}
      >
        {text(node.label) || t("dsl.menu.more")}
        <ChevronDown className="h-3.5 w-3.5" aria-hidden="true" />
      </Button>
      {open && (
        <div
          id={`${id}-menu`}
          role="menu"
          className="absolute right-0 z-30 mt-1 min-w-[10rem] rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-md"
        >
          {items.map((item, i) => {
            const disabled = Boolean(resolve(item.disabled));
            return (
              <button
                key={i}
                type="button"
                role="menuitem"
                disabled={disabled}
                onClick={() => {
                  setOpen(false);
                  void run(item.on_click, `${path}/items/${i}/on_click`);
                }}
                className={cn(
                  "flex w-full items-center rounded-sm px-2 py-1.5 text-left text-sm hover:bg-accent focus-visible:bg-accent focus-visible:outline-none disabled:pointer-events-none disabled:opacity-50",
                  item.danger && "text-[var(--um-danger-text)]",
                )}
              >
                {text(item.label)}
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}
