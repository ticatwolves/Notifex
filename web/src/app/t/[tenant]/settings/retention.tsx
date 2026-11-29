"use client";

import { useState } from "react";

// The payload retention slider (ADR-006: 1–7 days, tenant policy only).
export function RetentionSlider({ initial }: { initial: number }) {
  const [days, setDays] = useState(initial);
  return (
    <div className="space-y-1">
      <label htmlFor="f-retention" className="block text-sm font-medium">Payload retention</label>
      <div className="flex items-center gap-4">
        <input id="f-retention" name="payload_retention_days" type="range" min={1} max={7} step={1} value={days}
          onChange={(e) => setDays(Number(e.target.value))} aria-describedby="f-retention-hint" aria-valuetext={`${days} days`} className="w-64" />
        <output htmlFor="f-retention" className="w-16 text-sm">{days} {days === 1 ? "day" : "days"}</output>
      </div>
      <p id="f-retention-hint" className="text-xs text-muted">
        Recipients, rendered content and payloads are erased this long after each notification finishes. Delivery metadata stays 90 days.
      </p>
    </div>
  );
}
