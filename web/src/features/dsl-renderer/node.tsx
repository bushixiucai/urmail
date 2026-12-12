import { Component, type ErrorInfo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { AlertTriangle } from "lucide-react";
import type { DslNode } from "@urmail/dsl";
import { ButtonView, MenuView } from "./nodes/actions";
import { BoardView } from "./nodes/board";
import { ChartView } from "./nodes/chart";
import {
  AlertView,
  BadgeView,
  DividerView,
  EmptyView,
  ImageView,
  LinkView,
  MarkdownView,
  TextView,
} from "./nodes/content";
import {
  DetailView,
  ListView,
  StatView,
  TableView,
  TimelineView,
} from "./nodes/data";
import { FormView } from "./nodes/form";
import {
  CardView,
  GridView,
  SectionView,
  SplitView,
  StackView,
  TabsView,
} from "./nodes/layout";
import { useResolve } from "./runtime";

/** Replaces a node the renderer does not know (a newer DSL minor) without failing the page. */
export function DegradedCard({ type }: { type?: string }) {
  const { t } = useTranslation();
  return (
    <div
      role="note"
      data-testid="dsl-degraded"
      data-node-type={typeof type === "string" ? type.slice(0, 64) : undefined}
      className="flex items-start gap-2 rounded-md border border-dashed border-border bg-muted/30 px-3 py-2 text-sm text-muted-foreground"
    >
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
      <div>
        <p className="font-medium text-foreground">
          {t("dsl.unsupported.title")}
        </p>
        <p className="text-xs">{t("dsl.unsupported.description")}</p>
      </div>
    </div>
  );
}

function NodeCrash() {
  const { t } = useTranslation();
  return (
    <div
      role="alert"
      data-testid="dsl-node-error"
      className="rounded-md border border-[var(--um-danger-border)] bg-[var(--um-danger-fill)] px-3 py-2 text-sm text-[var(--um-danger-text)]"
    >
      {t("dsl.node_error")}
    </div>
  );
}

/** A node that throws while rendering only loses itself, never the whole view. */
class NodeBoundary extends Component<
  { children: ReactNode },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidCatch(_error: Error, _info: ErrorInfo) {
    // The content is untrusted; nothing from it is logged.
  }
  render() {
    return this.state.failed ? <NodeCrash /> : this.props.children;
  }
}

function NodeSwitch({ node, path }: { node: DslNode; path: string }) {
  switch (node.type) {
    case "stack":
      return <StackView node={node} path={path} />;
    case "grid":
      return <GridView node={node} path={path} />;
    case "tabs":
      return <TabsView node={node} path={path} />;
    case "split":
      return <SplitView node={node} path={path} />;
    case "card":
      return <CardView node={node} path={path} />;
    case "section":
      return <SectionView node={node} path={path} />;
    case "list":
      return <ListView node={node} path={path} />;
    case "table":
      return <TableView node={node} path={path} />;
    case "detail":
      return <DetailView node={node} path={path} />;
    case "stat":
      return <StatView node={node} />;
    case "chart":
      return <ChartView node={node} />;
    case "board":
      return <BoardView node={node} path={path} />;
    case "timeline":
      return <TimelineView node={node} path={path} />;
    case "form":
      return <FormView node={node} path={path} />;
    case "text":
      return <TextView node={node} />;
    case "markdown":
      return <MarkdownView node={node} />;
    case "badge":
      return <BadgeView node={node} />;
    case "link":
      return <LinkView node={node} />;
    case "divider":
      return <DividerView node={node} />;
    case "empty":
      return <EmptyView node={node} path={path} />;
    case "alert":
      return <AlertView node={node} />;
    case "image":
      return <ImageView node={node} />;
    case "button":
      return <ButtonView node={node} path={path} />;
    case "menu":
      return <MenuView node={node} path={path} />;
    default:
      return (
        <DegradedCard
          type={(node as unknown as { type?: string } | null)?.type}
        />
      );
  }
}

export function RenderNode({ node, path }: { node: DslNode; path: string }) {
  const resolve = useResolve();
  if (!node || typeof node !== "object") return <DegradedCard />;
  if (node.visible !== undefined && !resolve(node.visible)) return null;
  return (
    <NodeBoundary>
      <NodeSwitch node={node} path={path} />
    </NodeBoundary>
  );
}
