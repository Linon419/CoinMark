export const API_BASE = (import.meta as any).env?.VITE_API_BASE || "";

export async function fetchJson<T = any>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, init);
  const ct = (res.headers.get("content-type") || "").toLowerCase();
  const isJson = ct.includes("application/json");
  let data: any = null;
  if (isJson) {
    data = await res.json();
  } else {
    const txt = await res.text();
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}${txt ? `: ${txt.slice(0, 120)}` : ""}`);
    }
    try {
      data = JSON.parse(txt);
    } catch {
      throw new Error("服务返回非 JSON 响应");
    }
  }
  if (!res.ok) {
    throw new Error(data?.error || `HTTP ${res.status}`);
  }
  return data as T;
}

export function isAbortError(err: unknown): boolean {
  return Boolean(err && typeof err === "object" && (err as any).name === "AbortError");
}

export function fmtNum(v: number | null | undefined, digits = 2, fallback = "—"): string {
  if (typeof v !== "number" || !Number.isFinite(v)) return fallback;
  return v.toFixed(digits);
}

export function fmtSigned(v: number | null | undefined, prefix = "$", digits = 2): string {
  if (typeof v !== "number" || !Number.isFinite(v)) return "—";
  const sign = v > 0 ? "+" : v < 0 ? "-" : "";
  return `${sign}${prefix}${Math.abs(v).toLocaleString("en-US", {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })}`;
}

export function fmtPrice(v: number | null | undefined, digits = 2): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v <= 0) return "—";
  return `$${v.toLocaleString("en-US", { maximumFractionDigits: digits })}`;
}

export function fmtUsdCompact(v: number | null | undefined): string {
  if (typeof v !== "number" || !Number.isFinite(v)) return "—";
  const abs = Math.abs(v);
  const sign = v < 0 ? "-" : v > 0 ? "+" : "";
  if (abs >= 1e9) return `${sign}$${(abs / 1e9).toFixed(2)}B`;
  if (abs >= 1e6) return `${sign}$${(abs / 1e6).toFixed(2)}M`;
  if (abs >= 1e3) return `${sign}$${(abs / 1e3).toFixed(1)}K`;
  return `${sign}$${abs.toFixed(0)}`;
}

export function fmtUsdUnsigned(v: number | null | undefined): string {
  if (typeof v !== "number" || !Number.isFinite(v) || v < 0) return "—";
  if (v >= 1e9) return `$${(v / 1e9).toFixed(2)}B`;
  if (v >= 1e6) return `$${(v / 1e6).toFixed(2)}M`;
  if (v >= 1e3) return `$${(v / 1e3).toFixed(1)}K`;
  return `$${v.toFixed(0)}`;
}
