import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { ImageOff } from "lucide-react";
import type {
  AlertNode,
  BadgeNode,
  DividerNode,
  EmptyNode,
  ImageNode,
  LinkNode,
  MarkdownNode,
  TextNode,
} from "@urmail/dsl";
import { EmptyState } from "@/components/ui/empty-state";
import { MarkdownPreview } from "@/features/workspace/notes/markdown-preview";
import { cn } from "@/lib/utils";
import { isInternalRoute, parseExternalUrl } from "../eval";
import { useDslHost } from "../host";
import { useResolve, useRuntime, useText } from "../runtime";
import { asTone, ToneBadge, toneBox, type NodeProps } from "./shared";

const TEXT_VARIANT = {
  body: "text-sm",
  muted: "text-sm text-muted-foreground",
  title: "text-lg font-semibold tracking-tight",
  caption: "text-xs text-muted-foreground",
} as const;

export function TextView({ node }: { node: TextNode }) {
  const text = useText();
  const variant = node.variant ?? "body";
  const Tag = variant === "title" ? "h2" : "p";
  return (
    <Tag
      data-dsl="text"
      className={cn(
        "whitespace-pre-wrap break-words",
        TEXT_VARIANT[variant as keyof typeof TEXT_VARIANT] ?? TEXT_VARIANT.body,
      )}
    >
      {text(node.value)}
    </Tag>
  );
}

/** Routes a clicked href from content: in-app paths navigate, external ones ask first. */
export function useHrefHandler() {
  const rt = useRuntime();
  return (href: string) => {
    if (isInternalRoute(href)) rt.host.navigate(href);
    else rt.openExternal(href);
  };
}

export function MarkdownView({ node }: { node: MarkdownNode }) {
  const text = useText();
  const onHref = useHrefHandler();
  return (
    <div data-dsl="markdown">
      <MarkdownPreview strict content={text(node.value)} onLink={onHref} />
    </div>
  );
}

export function BadgeView({ node }: { node: BadgeNode }) {
  const text = useText();
  return <ToneBadge text={text(node.text)} tone={asTone(node.tone)} />;
}

export function LinkView({ node }: { node: LinkNode }) {
  const { t } = useTranslation();
  const text = useText();
  const onHref = useHrefHandler();
  const label = text(node.label);
  const url = text(node.url);
  const internal = isInternalRoute(url);
  const external = !internal && parseExternalUrl(url) !== null;
  if (!internal && !external) {
    // javascript:, data:, protocol-relative and any other target stay inert text.
    return (
      <span
        data-dsl="link"
        data-inert="true"
        className="text-sm text-muted-foreground"
      >
        {label}
      </span>
    );
  }
  return (
    <button
      type="button"
      role="link"
      data-dsl="link"
      data-external={external ? "true" : undefined}
      aria-label={external ? `${label} (${t("dsl.external.aria")})` : undefined}
      onClick={() => onHref(url)}
      className="inline text-left text-sm font-medium text-foreground underline underline-offset-4 hover:no-underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
    >
      {label}
    </button>
  );
}

export function DividerView(_props: { node: DividerNode }) {
  return <hr data-dsl="divider" className="border-t border-border" />;
}

export function EmptyView({ node, path }: NodeProps<EmptyNode>) {
  const rt = useRuntime();
  const { t } = useTranslation();
  const text = useText();
  return (
    <div data-dsl="empty">
      <EmptyState
        title={text(node.title) || t("dsl.empty")}
        description={text(node.description) || undefined}
        action={
          node.action ? rt.renderNode(node.action, `${path}/action`) : undefined
        }
      />
    </div>
  );
}

export function AlertView({ node }: { node: AlertNode }) {
  const text = useText();
  const tone = asTone(node.tone === undefined ? "info" : node.tone);
  const title = text(node.title);
  return (
    <div
      data-dsl="alert"
      role={tone === "danger" || tone === "warning" ? "alert" : "status"}
      className={cn("rounded-md px-3 py-2 text-sm", toneBox(tone))}
    >
      {title && <p className="font-medium">{title}</p>}
      <p className="whitespace-pre-wrap break-words">{text(node.text)}</p>
    </div>
  );
}

/**
 * Images come from a collection attachment or an approved resource, never from
 * a URL. The host turns the reference into a local `blob:` URL.
 */
export function ImageView({ node }: { node: ImageNode }) {
  const { t } = useTranslation();
  const host = useDslHost();
  const resolve = useResolve();
  const text = useText();
  const alt = text(node.alt);
  const src = node.src;
  const recordId =
    src.kind === "attachment" ? String(resolve(src.record) ?? "") : "";
  const [url, setUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const refKey =
    src.kind === "attachment"
      ? `a:${src.collection}:${src.field}:${recordId}`
      : `r:${src.id}`;

  useEffect(() => {
    if (src.kind === "attachment" && !recordId) {
      setFailed(true);
      return;
    }
    const controller = new AbortController();
    setUrl(null);
    setFailed(false);
    const ref =
      src.kind === "attachment"
        ? ({
            kind: "attachment",
            collection: src.collection,
            field: src.field,
            record: recordId,
          } as const)
        : ({ kind: "resource", id: src.id } as const);
    host
      .resolveImage(ref, controller.signal)
      .then((u) => {
        if (controller.signal.aborted) return;
        // Only local object URLs may reach <img>.
        if (typeof u === "string" && u.startsWith("blob:")) setUrl(u);
        else setFailed(true);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => controller.abort();
    // `refKey` captures the reference fields.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [host, refKey]);

  if (failed || !url) {
    return (
      <div
        data-dsl="image"
        role="img"
        aria-label={alt || t("dsl.image.unavailable")}
        className="flex h-24 w-full max-w-xs items-center justify-center rounded-md border border-dashed border-border text-muted-foreground"
      >
        <ImageOff className="h-5 w-5" aria-hidden="true" />
        <span className="sr-only">{t("dsl.image.unavailable")}</span>
      </div>
    );
  }
  return (
    <img
      data-dsl="image"
      src={url}
      alt={alt}
      loading="lazy"
      referrerPolicy="no-referrer"
      className={cn(
        "max-h-80 max-w-full rounded-md border border-border",
        node.fit === "cover" ? "object-cover" : "object-contain",
      )}
    />
  );
}
