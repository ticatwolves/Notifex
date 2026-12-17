// The console's colour theme preference (ADR-017 amendment 2026-12-17).
export const THEME_COOKIE = "nfx_theme";
export type Theme = "light" | "dark" | "system";

// themeOf accepts only the three known values; anything else is "system".
export function themeOf(v: string | undefined): Theme {
  return v === "light" || v === "dark" ? v : "system";
}
