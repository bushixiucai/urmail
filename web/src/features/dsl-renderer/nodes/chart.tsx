import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import type { ChartNode } from "@urmail/dsl";
import { formatNumber } from "@urmail/dsl";
import { toNumber, toText } from "../eval";
import type { DslRow } from "../host";
import { useRuntime, useText } from "../runtime";
import { DefaultEmpty, SourceGate } from "./shared";

/** Series colours come from design tokens; extra series reuse them with lower opacity. */
const PALETTE = [
  "var(--primary)",
  "var(--um-success-text)",
  "var(--um-warning-text)",
  "var(--um-danger-text)",
  "var(--muted-foreground)",
];

function paint(i: number): { fill: string; opacity: number } {
  return {
    fill: PALETTE[i % PALETTE.length],
    opacity: i < PALETTE.length ? 1 : 0.55,
  };
}

const W = 480;
const H = 220;
const PAD = { top: 12, right: 12, bottom: 44, left: 44 };
const MAX_POINTS = 60;

interface Point {
  category: string;
  values: number[];
}

function niceMax(max: number): number {
  if (max <= 0) return 1;
  const pow = Math.pow(10, Math.floor(Math.log10(max)));
  const n = max / pow;
  const step = n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10;
  return step * pow;
}

function fmt(n: number): string {
  return formatNumber(n, Number.isInteger(n) ? 0 : 2, true);
}

export function ChartView({ node }: { node: ChartNode }) {
  const rt = useRuntime();
  const state = rt.sources[node.source];
  return (
    <div data-dsl="chart" data-variant={node.variant}>
      <SourceGate name={node.source} state={state} empty={<DefaultEmpty />}>
        {(s) => <ChartBody node={node} rows={s.items} />}
      </SourceGate>
    </div>
  );
}

function ChartBody({ node, rows }: { node: ChartNode; rows: DslRow[] }) {
  const { t } = useTranslation();
  const rt = useRuntime();
  const text = useText();
  const series = useMemo(
    () => (Array.isArray(node.series) ? node.series : []),
    [node.series],
  );
  const labels = series.map((s) => text(s.label));
  const points: Point[] = useMemo(
    () =>
      rows.slice(0, MAX_POINTS).map((row) => ({
        category: toText(rt.resolve(node.category, { row })),
        values: series.map((s) => toNumber(rt.resolve(s.value, { row }))),
      })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [rows, series, node.category, rt.state],
  );

  const summary = points
    .map((p) => `${p.category}: ${p.values.map(fmt).join(" / ")}`)
    .join("; ");

  let graphic: React.ReactNode = null;
  if (node.variant === "pie") {
    graphic = <PieGraphic points={points} />;
  } else {
    graphic = (
      <AxisGraphic
        points={points}
        variant={node.variant}
        seriesCount={series.length}
      />
    );
  }

  return (
    <figure className="space-y-2">
      <svg
        role="img"
        aria-label={`${t("dsl.chart.label")}: ${summary}`}
        viewBox={`0 0 ${W} ${H}`}
        className="h-auto w-full max-w-2xl"
        data-testid="dsl-chart-svg"
      >
        {graphic}
      </svg>
      {(node.variant === "pie" ? points.length > 0 : labels.length > 0) && (
        <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
          {(node.variant === "pie"
            ? points.map((p) => p.category)
            : labels
          ).map((label, i) => (
            <li key={i} className="inline-flex items-center gap-1.5">
              <span
                aria-hidden="true"
                className="inline-block h-2.5 w-2.5 rounded-sm"
                style={{
                  background: paint(i).fill,
                  opacity: paint(i).opacity,
                }}
              />
              {label}
            </li>
          ))}
        </ul>
      )}
      <table className="sr-only" data-testid="dsl-chart-table">
        <caption>{t("dsl.chart.label")}</caption>
        <thead>
          <tr>
            <th scope="col">{t("dsl.chart.category")}</th>
            {labels.map((l, i) => (
              <th key={i} scope="col">
                {l}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {points.map((p, i) => (
            <tr key={i}>
              <th scope="row">{p.category}</th>
              {p.values.map((v, j) => (
                <td key={j}>{fmt(v)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </figure>
  );
}

function AxisGraphic({
  points,
  variant,
  seriesCount,
}: {
  points: Point[];
  variant: "bar" | "line" | "pie";
  seriesCount: number;
}) {
  const plotW = W - PAD.left - PAD.right;
  const plotH = H - PAD.top - PAD.bottom;
  const max = niceMax(Math.max(0, ...points.flatMap((p) => p.values)));
  const y = (v: number) => PAD.top + plotH - (Math.max(0, v) / max) * plotH;
  const band = points.length ? plotW / points.length : plotW;
  const ticks = [0, 0.25, 0.5, 0.75, 1];
  const skip = Math.ceil(points.length / 8);
  return (
    <g>
      {ticks.map((tick) => {
        const ty = PAD.top + plotH - tick * plotH;
        return (
          <g key={tick}>
            <line
              x1={PAD.left}
              x2={W - PAD.right}
              y1={ty}
              y2={ty}
              stroke="var(--border)"
              strokeWidth={1}
            />
            <text
              x={PAD.left - 6}
              y={ty + 3}
              textAnchor="end"
              fontSize="10"
              fill="var(--muted-foreground)"
            >
              {fmt(max * tick)}
            </text>
          </g>
        );
      })}
      {points.map((p, i) =>
        i % skip === 0 ? (
          <text
            key={i}
            x={PAD.left + band * i + band / 2}
            y={H - PAD.bottom + 16}
            textAnchor="middle"
            fontSize="10"
            fill="var(--muted-foreground)"
          >
            {p.category.length > 10 ? `${p.category.slice(0, 9)}…` : p.category}
          </text>
        ) : null,
      )}
      {variant === "bar" &&
        points.map((p, i) => {
          const groupW = band * 0.72;
          const barW = groupW / Math.max(1, seriesCount);
          const x0 = PAD.left + band * i + (band - groupW) / 2;
          return p.values.map((v, j) => (
            <rect
              key={`${i}-${j}`}
              x={x0 + barW * j}
              y={y(v)}
              width={Math.max(1, barW - 1)}
              height={Math.max(0, PAD.top + plotH - y(v))}
              fill={paint(j).fill}
              opacity={paint(j).opacity}
              rx={2}
            />
          ));
        })}
      {variant === "line" &&
        Array.from({ length: seriesCount }, (_, j) => {
          const coords = points.map((p, i) => [
            PAD.left + band * i + band / 2,
            y(p.values[j] ?? 0),
          ]);
          return (
            <g key={j}>
              <polyline
                fill="none"
                stroke={paint(j).fill}
                strokeOpacity={paint(j).opacity}
                strokeWidth={2}
                strokeLinejoin="round"
                points={coords.map((c) => c.join(",")).join(" ")}
              />
              {coords.map((c, i) => (
                <circle
                  key={i}
                  cx={c[0]}
                  cy={c[1]}
                  r={3}
                  fill={paint(j).fill}
                  opacity={paint(j).opacity}
                />
              ))}
            </g>
          );
        })}
    </g>
  );
}

function PieGraphic({ points }: { points: Point[] }) {
  const values = points.map((p) => Math.max(0, p.values[0] ?? 0));
  const total = values.reduce((a, b) => a + b, 0);
  const cx = W / 2;
  const cy = H / 2;
  const r = H / 2 - 16;
  if (total <= 0) return null;
  let angle = -Math.PI / 2;
  return (
    <g>
      {values.map((v, i) => {
        if (v <= 0) return null;
        const frac = v / total;
        if (frac >= 0.9999) {
          return (
            <circle
              key={i}
              cx={cx}
              cy={cy}
              r={r}
              fill={paint(i).fill}
              opacity={paint(i).opacity}
            />
          );
        }
        const start = angle;
        angle += frac * Math.PI * 2;
        const large = frac > 0.5 ? 1 : 0;
        const d = [
          `M ${cx} ${cy}`,
          `L ${cx + r * Math.cos(start)} ${cy + r * Math.sin(start)}`,
          `A ${r} ${r} 0 ${large} 1 ${cx + r * Math.cos(angle)} ${cy + r * Math.sin(angle)}`,
          "Z",
        ].join(" ");
        return (
          <path
            key={i}
            d={d}
            fill={paint(i).fill}
            opacity={paint(i).opacity}
            stroke="var(--background)"
            strokeWidth={1}
          />
        );
      })}
    </g>
  );
}
