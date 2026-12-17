"use client";

import { useEffect, useRef, useState } from "react";
import { fmt, niceTicks, type Series, type Unit } from "@/lib/chart";

// Hand-rolled SVG charts (ADR-017 §6) following the dataviz method: one
// axis, 2px lines, ≥8px end-dots with a 2px surface ring, hairline grid,
// fixed series order, a legend for ≥2 series, direct end labels when ≤4,
// a crosshair tooltip that keyboard arrows also drive, and a table view
// rendered by the page. Series colors come from literal classes (the CSP
// blocks server-rendered style attributes).

const STROKE = ["stroke-[var(--series-1)]", "stroke-[var(--series-2)]", "stroke-[var(--series-3)]", "stroke-[var(--series-4)]",
  "stroke-[var(--series-5)]", "stroke-[var(--series-6)]", "stroke-[var(--series-7)]", "stroke-[var(--series-8)]"];
const FILL = ["fill-[var(--series-1)]", "fill-[var(--series-2)]", "fill-[var(--series-3)]", "fill-[var(--series-4)]",
  "fill-[var(--series-5)]", "fill-[var(--series-6)]", "fill-[var(--series-7)]", "fill-[var(--series-8)]"];
const BG = ["bg-[var(--series-1)]", "bg-[var(--series-2)]", "bg-[var(--series-3)]", "bg-[var(--series-4)]",
  "bg-[var(--series-5)]", "bg-[var(--series-6)]", "bg-[var(--series-7)]", "bg-[var(--series-8)]"];

const H = 240, ML = 52, MR = 96, MT = 12, MB = 28;

// useWidth tracks the frame's width so one SVG unit is one CSS pixel: text
// stays at its set size instead of scaling with the page.
function useWidth(ref: React.RefObject<HTMLElement | null>): number {
  const [w, setW] = useState(760);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setW(Math.max(320, Math.round(e!.contentRect.width))));
    ro.observe(el);
    return () => ro.disconnect();
  }, [ref]);
  return w;
}

function Legend({ series }: { series: Series[] }) {
  if (series.length < 2) return null;
  return (
    <ul className="mb-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted" aria-label="Legend">
      {series.map((s, i) => (
        <li key={s.name} className="flex items-center gap-1.5"><span aria-hidden="true" className={`inline-block h-0.5 w-3 rounded ${BG[i]}`} />{s.name}</li>
      ))}
    </ul>
  );
}

export function LineChart({ title, labels, series, unit }: { title: string; labels: string[]; series: Series[]; unit: Unit }) {
  const [hover, setHover] = useState<number | null>(null);
  const tip = useRef<HTMLDivElement>(null);
  const box = useRef<HTMLDivElement>(null);
  const W = useWidth(box);
  const max = Math.max(0, ...series.flatMap((s) => s.values.map((v) => v ?? 0)));
  const ticks = niceTicks(unit === "percent" ? Math.min(1, Math.max(max, 0.01)) : max);
  const top = ticks.at(-1)!;
  const n = labels.length;
  const x = (i: number) => ML + (n <= 1 ? (W - ML - MR) / 2 : (i * (W - ML - MR)) / (n - 1));
  const y = (v: number) => MT + (H - MT - MB) * (1 - v / top);
  const path = (vals: (number | null)[]) =>
    vals.map((v, i) => (v === null ? null : `${x(i)},${y(v)}`)).reduce<string>((d, p, i, arr) => {
      if (!p) return d;
      return d + (i === 0 || arr[i - 1] === null ? ` M${p}` : ` L${p}`);
    }, "");
  const xTicks = n <= 6 ? labels.map((_, i) => i) : Array.from({ length: 6 }, (_, k) => Math.round((k * (n - 1)) / 5));
  // Direct end labels for ≤4 series, only when they don't collide.
  const ends = series.map((s, i) => {
    const last = [...s.values].reverse().findIndex((v) => v !== null);
    const idx = last < 0 ? -1 : s.values.length - 1 - last;
    return { i, idx, y: idx < 0 ? 0 : y(s.values[idx]!) };
  });
  const sortedY = ends.filter((e) => e.idx >= 0).map((e) => e.y).sort((a, b) => a - b);
  const labelsFit = series.length <= 4 && sortedY.every((v, k) => k === 0 || v - sortedY[k - 1]! >= 14);

  function move(i: number, clientX?: number) {
    setHover(i);
    const el = tip.current, frame = box.current;
    if (!el || !frame) return;
    const rect = frame.getBoundingClientRect();
    const px = clientX !== undefined ? clientX - rect.left : (x(i) / W) * rect.width;
    // Keep the tooltip on the far side of the crosshair from the data it reads.
    const left = px > rect.width / 2 ? px - 12 - 192 : px + 12;
    el.style.left = `${Math.min(Math.max(left, 0), rect.width - 192)}px`;
    el.style.top = "8px";
  }
  function onPointer(e: React.PointerEvent<SVGSVGElement>) {
    const rect = e.currentTarget.getBoundingClientRect();
    const sx = ((e.clientX - rect.left) / rect.width) * W;
    const i = n <= 1 ? 0 : Math.round(((sx - ML) / (W - ML - MR)) * (n - 1));
    move(Math.max(0, Math.min(n - 1, i)), e.clientX);
  }
  function onKey(e: React.KeyboardEvent) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
    e.preventDefault();
    const i = hover === null ? (e.key === "ArrowLeft" ? n - 1 : 0) : Math.max(0, Math.min(n - 1, hover + (e.key === "ArrowLeft" ? -1 : 1)));
    move(i);
  }

  return (
    <figure className="relative">
      <figcaption className="mb-1 text-sm font-medium">{title}</figcaption>
      <Legend series={series} />
      <div ref={box} className="relative">
        <svg viewBox={`0 0 ${W} ${H}`} className="h-auto w-full touch-none select-none focus:outline-none focus-visible:ring-2 focus-visible:ring-accent"
          role="img" aria-label={`${title}. Use the left and right arrow keys to read values; the table below lists them all.`} tabIndex={0}
          onPointerMove={onPointer} onPointerLeave={() => setHover(null)} onKeyDown={onKey} onBlur={() => setHover(null)}>
          {ticks.map((t) => (
            <g key={t}>
              <line x1={ML} x2={W - MR} y1={y(t)} y2={y(t)} className="stroke-[var(--chart-grid)]" strokeWidth={1} />
              <text x={ML - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-muted text-[11px]">{fmt(t, unit)}</text>
            </g>
          ))}
          {xTicks.map((i) => (
            <text key={i} x={x(i)} y={H - 8} textAnchor="middle" className="fill-muted text-[11px]">{labels[i]}</text>
          ))}
          {series.map((s, si) => (
            <path key={s.name} d={path(s.values)} fill="none" strokeWidth={2} strokeLinejoin="round" strokeLinecap="round" className={STROKE[si]} />
          ))}
          {ends.map(({ i, idx, y: ey }) => idx < 0 ? null : (
            <g key={series[i]!.name}>
              <circle cx={x(idx)} cy={ey} r={6} className="fill-[var(--chart-surface)]" />
              <circle cx={x(idx)} cy={ey} r={4} className={FILL[i]} />
              {labelsFit && series.length > 1 ? <text x={x(idx) + 10} y={ey} dy="0.32em" className="fill-fg text-[11px]">{series[i]!.name}</text> : null}
            </g>
          ))}
          {hover !== null ? (
            <g>
              <line x1={x(hover)} x2={x(hover)} y1={MT} y2={H - MB} className="stroke-muted" strokeWidth={1} />
              {series.map((s, si) => s.values[hover] === null ? null : (
                <g key={s.name}>
                  <circle cx={x(hover)} cy={y(s.values[hover]!)} r={6} className="fill-[var(--chart-surface)]" />
                  <circle cx={x(hover)} cy={y(s.values[hover]!)} r={4} className={FILL[si]} />
                </g>
              ))}
            </g>
          ) : null}
        </svg>
        <div ref={tip} role="status" aria-live="polite" hidden={hover === null}
          className="pointer-events-none absolute z-10 w-48 rounded-2xl border border-border bg-panel-2 p-2 text-xs shadow-lg">
          {hover !== null ? (
            <>
              <p className="mb-1 text-muted">{labels[hover]}</p>
              <ul className="space-y-0.5">
                {series.map((s, si) => (
                  <li key={s.name} className="flex items-center justify-between gap-2">
                    <span className="flex items-center gap-1.5 text-muted"><span aria-hidden="true" className={`inline-block h-0.5 w-3 rounded ${BG[si]}`} />{s.name}</span>
                    <span className="font-medium text-fg">{fmt(s.values[hover], unit)}</span>
                  </li>
                ))}
              </ul>
            </>
          ) : null}
        </div>
      </div>
    </figure>
  );
}

// BarChart is a single-series column chart (no legend: the title names it).
export function BarChart({ title, labels, values, unit }: { title: string; labels: string[]; values: number[]; unit: Unit }) {
  const [hover, setHover] = useState<number | null>(null);
  const box = useRef<HTMLDivElement>(null);
  const W = useWidth(box);
  const top = niceTicks(Math.max(0, ...values)).at(-1)!;
  const n = values.length;
  const band = (W - ML - 16) / Math.max(n, 1);
  const bw = Math.min(24, band - 2);
  const y = (v: number) => MT + (H - MT - MB) * (1 - v / top);
  const step = Math.max(1, Math.ceil(n / Math.max(2, Math.floor(W / 90))));
  const r = (v: number) => Math.min(4, (H - MB) - y(v));
  return (
    <figure>
      <figcaption className="mb-1 text-sm font-medium">{title}</figcaption>
      <div ref={box}>
      <svg viewBox={`0 0 ${W} ${H}`} className="h-auto w-full" role="img" aria-label={`${title}. The table below lists every value.`}>
        {niceTicks(Math.max(0, ...values)).map((t) => (
          <g key={t}>
            <line x1={ML} x2={W - 16} y1={y(t)} y2={y(t)} className="stroke-[var(--chart-grid)]" strokeWidth={1} />
            <text x={ML - 8} y={y(t)} dy="0.32em" textAnchor="end" className="fill-muted text-[11px]">{fmt(t, unit)}</text>
          </g>
        ))}
        {values.map((v, i) => {
          const cx = ML + band * i + band / 2;
          const h = (H - MB) - y(v);
          return (
            <g key={i} onPointerEnter={() => setHover(i)} onPointerLeave={() => setHover(null)}>
              {/* The hit target is the whole band, bigger than the bar. */}
              <rect x={cx - band / 2} y={MT} width={band} height={H - MT - MB} className="fill-transparent" />
              {h > 0 ? (
                <path className={hover === i ? "fill-[var(--series-1)] opacity-80" : "fill-[var(--series-1)]"}
                  d={`M${cx - bw / 2},${H - MB} V${y(v) + r(v)} Q${cx - bw / 2},${y(v)} ${cx - bw / 2 + r(v)},${y(v)} H${cx + bw / 2 - r(v)} Q${cx + bw / 2},${y(v)} ${cx + bw / 2},${y(v) + r(v)} V${H - MB} Z`} />
              ) : null}
              {i % step === 0 ? <text x={cx} y={H - 8} textAnchor="middle" className="fill-muted text-[11px]">{labels[i]}</text> : null}
              {hover === i ? <text x={cx} y={Math.max(y(v) - 6, MT + 10)} textAnchor="middle" className="fill-fg text-[11px]">{fmt(v, unit)}</text> : null}
            </g>
          );
        })}
      </svg>
      </div>
    </figure>
  );
}
