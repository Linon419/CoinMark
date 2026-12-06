import { useEffect, useRef, useState } from "react";
import { Button, InputNumber, Message, Modal, Radio, Space, Tag, Typography } from "@arco-design/web-react";
import EtfFlowsPanel from "../components/EtfFlowsPanel";
import { API_BASE, fetchJson, isAbortError } from "../utils/http";

const { Title, Text } = Typography;

type ReservePoint = { ts: number; balance: number };
type ReserveCard = {
  id: string;
  exchange: string;
  exchange_name: string;
  symbol: string;
  title: string;
  unit: string;
  count_unit: string;
  is_stablecoin: boolean;
  default_threshold_1h: number;
  source_label: string;
  status: string;
  current_balance: number | null;
  latest_ts: number | null;
  price_usd: number | null;
  delta_short: number | null;
  short_window_label: string;
  delta_24h: number | null;
  delta_7d: number | null;
  is_anomaly: boolean;
  anomaly_reason?: string;
  threshold_1h: number;
  series: ReservePoint[];
  extra: Record<string, any>;
};

type DashboardPayload = {
  server_ts: number;
  days: number;
  is_syncing: boolean;
  cards: ReserveCard[];
};

function fmtInt(n: number) {
  return Math.round(n).toLocaleString("en-US");
}

function fmtReserve(val: number | null, card: ReserveCard) {
  if (val == null || !Number.isFinite(val)) return "--";
  const abs = Math.abs(val);
  if (card.is_stablecoin) {
    if (abs >= 1e8) return `${(val / 1e8).toFixed(2)} 亿`;
    if (abs >= 1e4) return `${(val / 1e4).toFixed(1)} 万`;
    return fmtInt(val);
  }
  if (abs >= 1e8) return `${(val / 1e8).toFixed(2)} 亿${card.count_unit}`;
  if (abs >= 1e6) return `${(val / 1e4).toFixed(1)} 万${card.count_unit}`;
  if (abs >= 1e4) return `${(val / 1e4).toFixed(2)} 万${card.count_unit}`;
  return `${val.toLocaleString("en-US", { maximumFractionDigits: 1 })} ${card.count_unit}`;
}

function getToneColor(delta: number | null, isStablecoin: boolean) {
  if (delta == null || !Number.isFinite(delta)) return "var(--cm-muted)";
  if (isStablecoin) return delta >= 0 ? "var(--cm-success)" : "var(--cm-danger)";
  return delta > 0 ? "var(--cm-danger)" : "var(--cm-success)";
}

function fmtDeltaHeadline(delta: number | null, card: ReserveCard) {
  if (delta == null || !Number.isFinite(delta)) return `${card.short_window_label} 数据准备中`;
  const abs = Math.abs(delta);
  const isZero = abs < (card.is_stablecoin ? 1 : 0.05);
  const dirWord = isZero ? "持平" : delta > 0 ? "净流入" : "净流出";
  let amt = "0";
  if (card.is_stablecoin) {
    if (abs >= 1e8) amt = `${(abs / 1e8).toFixed(2)}亿`;
    else if (abs >= 1e4) amt = `${Math.round(abs / 1e4).toLocaleString("en-US")}万`;
    else amt = fmtInt(abs);
  } else if (abs >= 100) amt = fmtInt(abs);
  else if (abs >= 1) amt = abs.toLocaleString("en-US", { maximumFractionDigits: 1 });
  else if (!isZero) amt = abs.toFixed(2);
  return `${card.short_window_label} ${dirWord} ${amt} ${card.unit}`;
}

function fmtDeltaCompact(delta: number | null, card: ReserveCard) {
  if (delta == null || !Number.isFinite(delta)) return "--";
  const sign = delta > 0 ? "+" : delta < 0 ? "-" : "";
  const abs = Math.abs(delta);
  if (card.is_stablecoin) {
    if (abs >= 1e8) return `${sign}${(abs / 1e8).toFixed(2)} 亿`;
    if (abs >= 1e4) return `${sign}${Math.round(abs / 1e4).toLocaleString("en-US")} 万`;
    return `${sign}${fmtInt(abs)}`;
  }
  if (abs >= 100) return `${sign}${fmtInt(abs)} ${card.count_unit}`;
  return `${sign}${abs.toLocaleString("en-US", { maximumFractionDigits: 1 })} ${card.count_unit}`;
}

function fmtUsdShort(usd: number) {
  if (!usd || !Number.isFinite(usd)) return "";
  if (usd >= 1e9) return `$${(usd / 1e9).toFixed(2)}B`;
  if (usd >= 1e6) return `$${(usd / 1e6).toFixed(1)}M`;
  return `$${fmtInt(usd)}`;
}

function Sparkline({ card }: { card: ReserveCard }) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const series = card.series || [];
  if (series.length < 2) {
    return <div style={{ height: 74, display: "flex", alignItems: "center", justifyContent: "center" }} className="cm-muted">同步历史数据中...</div>;
  }
  const W = 400;
  const H = 74;
  const padT = 8;
  const padB = 4;
  const padR = 6;
  const vals = series.map((p) => p.balance);
  let minV = Math.min(...vals);
  let maxV = Math.max(...vals);
  if (maxV - minV < 1e-9) {
    minV -= 1;
    maxV += 1;
  } else {
    const margin = (maxV - minV) * 0.12;
    minV -= margin;
    maxV += margin;
  }
  const t0 = series[0].ts;
  const t1 = series[series.length - 1].ts;
  const spanT = Math.max(1, t1 - t0);
  const pts = series.map((p) => {
    const x = ((p.ts - t0) / spanT) * (W - padR);
    const y = padT + (1 - (p.balance - minV) / (maxV - minV)) * (H - padT - padB);
    return [x, y] as const;
  });
  const lineD = pts.map(([x, y], i) => `${i === 0 ? "M" : "L"}${x.toFixed(1)},${y.toFixed(1)}`).join(" ");
  const areaD = `${lineD} L${pts[pts.length - 1][0].toFixed(1)},${H} L0,${H} Z`;
  const last = pts[pts.length - 1];
  const color = getToneColor(card.delta_short, card.is_stablecoin);
  const safeId = card.id.replace(/[^a-zA-Z0-9_-]/g, "_");
  const gradId = `rg-${safeId}`;

  const onMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const relX = ((e.clientX - rect.left) / Math.max(1, rect.width)) * W;
    let best = 0;
    let bestD = Infinity;
    for (let i = 0; i < pts.length; i++) {
      const d = Math.abs(pts[i][0] - relX);
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    }
    setHoverIdx(best);
  };

  const hp = hoverIdx != null && series[hoverIdx] ? series[hoverIdx] : null;
  const hpt = hoverIdx != null && pts[hoverIdx] ? pts[hoverIdx] : null;
  const fmtHoverTime = (ts: number) => {
    const d = new Date(ts * 1000);
    return `${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  };

  return (
    <div style={{ position: "relative" }}>
      {hp && (
        <div
          style={{
            position: "absolute",
            top: 0,
            left: 4,
            fontSize: 11,
            padding: "1px 6px",
            borderRadius: 4,
            background: "rgba(8, 16, 28, 0.88)",
            border: "1px solid var(--cm-border)",
            pointerEvents: "none",
            zIndex: 2,
          }}
        >
          <span className="cm-muted">{fmtHoverTime(hp.ts)}</span>{" "}
          <b>{fmtReserve(hp.balance, card)}</b>
        </div>
      )}
      <svg
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        style={{ width: "100%", height: 74, display: "block", cursor: "crosshair" }}
        onMouseMove={onMove}
        onMouseLeave={() => setHoverIdx(null)}
      >
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={color} stopOpacity="0.28" />
            <stop offset="100%" stopColor={color} stopOpacity="0.01" />
          </linearGradient>
        </defs>
        <path d={areaD} fill={`url(#${gradId})`} />
        <path d={lineD} fill="none" stroke={color} strokeWidth="2.1" strokeLinecap="round" strokeLinejoin="round" />
        {hpt ? (
          <>
            <line x1={hpt[0]} y1={0} x2={hpt[0]} y2={H} stroke="rgba(148,163,184,0.45)" strokeDasharray="3 3" strokeWidth="1" />
            <circle cx={hpt[0]} cy={hpt[1]} r="4" fill={color} stroke="#0b1220" strokeWidth="1.5" />
          </>
        ) : (
          <circle cx={last[0]} cy={last[1]} r="3.5" fill={color} />
        )}
      </svg>
    </div>
  );
}

export default function ReservesPage() {
  const [days, setDays] = useState(7);
  const [exchange, setExchange] = useState<"all" | "binance" | "hyperliquid">("all");
  const [data, setData] = useState<DashboardPayload | null>(null);
  const [refreshing, setRefreshing] = useState(false);
  const [savingThresholds, setSavingThresholds] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [thresholds, setThresholds] = useState<Record<string, number>>({});

  const daysRef = useRef(days);
  daysRef.current = days;
  const abortRef = useRef<AbortController | null>(null);
  const timersRef = useRef<number[]>([]);

  const clearPendingTimers = () => {
    for (const id of timersRef.current) window.clearTimeout(id);
    timersRef.current = [];
  };

  const load = async (d = daysRef.current) => {
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    try {
      const json = await fetchJson<DashboardPayload>(`${API_BASE}/api/reserves/dashboard?days=${d}`, {
        signal: ctrl.signal,
      });
      setData(json);
    } catch (e) {
      if (!isAbortError(e)) {
        // silent on background poll
      }
    }
  };

  useEffect(() => {
    load(days);
    const t = window.setInterval(() => load(daysRef.current), 30000);
    return () => {
      window.clearInterval(t);
      abortRef.current?.abort();
      clearPendingTimers();
    };
  }, [days]);

  const handleRefresh = async () => {
    setRefreshing(true);
    try {
      await fetchJson(`${API_BASE}/api/reserves/refresh`, { method: "POST" });
      Message.info("已触发后台全量同步（DeFiLlama + Hyperliquid）");
      timersRef.current.push(window.setTimeout(() => load(daysRef.current), 2500));
    } catch (e: any) {
      Message.error(`刷新请求失败：${e?.message || e}`);
    } finally {
      timersRef.current.push(window.setTimeout(() => setRefreshing(false), 1200));
    }
  };

  const openThresholdModal = async () => {
    try {
      const j = await fetchJson<{ thresholds: Record<string, number> }>(`${API_BASE}/api/reserves/thresholds`);
      setThresholds(j.thresholds || {});
      setModalOpen(true);
    } catch (e: any) {
      Message.error(`读取阈值失败：${e?.message || e}`);
    }
  };

  const saveThresholds = async () => {
    setSavingThresholds(true);
    try {
      await fetchJson(`${API_BASE}/api/reserves/thresholds`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ thresholds }),
      });
      Message.success("异动阈值已保存");
      setModalOpen(false);
      load(daysRef.current);
    } catch (e: any) {
      Message.error(`保存失败：${e?.message || e}`);
    } finally {
      setSavingThresholds(false);
    }
  };

  const cards = (data?.cards || []).filter((c) => exchange === "all" || c.exchange === exchange);

  return (
    <div className="cm-page">
      <div className="cm-sectionHeader">
        <div>
          <Title heading={5} style={{ margin: 0 }}>
            交易所存量监控（币安 & Hyperliquid）
          </Title>
          <Text className="cm-muted" style={{ fontSize: 12 }}>
            风险资产（BTC/ETH）净流入珊瑚红=潜在抛压，净流出薄荷绿=提币囤币；稳定币净流入薄荷绿=场内子弹增加、资金进场。标“实时”的卡片每 3 分钟读一次链上余额，其余来自 DeFiLlama（约每天一个点）
          </Text>
        </div>
        <Space wrap>
          <Radio.Group type="button" size="small" value={exchange} onChange={(v) => setExchange(v)}>
            <Radio value="all">全部</Radio>
            <Radio value="binance">币安</Radio>
            <Radio value="hyperliquid">Hyperliquid</Radio>
          </Radio.Group>
          <Radio.Group type="button" size="small" value={days} onChange={(v) => setDays(Number(v))}>
            <Radio value={1}>1D</Radio>
            <Radio value={7}>7D</Radio>
            <Radio value={14}>14D</Radio>
            <Radio value={30}>30D</Radio>
            <Radio value={90}>90D</Radio>
          </Radio.Group>
          <Button size="small" onClick={openThresholdModal}>异动阈值</Button>
          <Button size="small" type="primary" loading={refreshing || data?.is_syncing} onClick={handleRefresh}>
            同步数据
          </Button>
        </Space>
      </div>

      <div className="cm-reserveGrid">
        {cards.map((card) => {
          const usdVal = card.current_balance && card.price_usd ? card.current_balance * card.price_usd : 0;
          const headlineColor = getToneColor(card.delta_short, card.is_stablecoin);
          const arbPulse = typeof card.extra?.arb_bridge2_usdc === "number" ? card.extra.arb_bridge2_usdc : null;
          const stables = card.extra?.stable_breakdown as Record<string, number> | undefined;
          return (
            <div key={card.id} className={`cm-card cm-reserveCard ${card.is_anomaly ? "cm-reserveCard--anomaly" : ""}`}>
              <div className="cm-reserveTop">
                <Space size={6}>
                  <Tag size="small" color={card.exchange === "binance" ? "arcoblue" : "cyan"}>{card.exchange_name}</Tag>
                  <Text bold style={{ fontSize: 15 }}>{card.title}</Text>
                </Space>
                {card.is_anomaly && (
                  <Tag size="small" color="gold" title={card.anomaly_reason}>异动</Tag>
                )}
              </div>

              <div className="cm-reserveMain">
                <span className="cm-reserveNum">{fmtReserve(card.current_balance, card)}</span>
                {usdVal > 0 && <span className="cm-muted" style={{ fontSize: 13 }}>≈ {fmtUsdShort(usdVal)}</span>}
              </div>

              <div style={{ color: headlineColor, fontWeight: 600, fontSize: 13, marginBottom: 6 }}>
                {fmtDeltaHeadline(card.delta_short, card)}
              </div>

              <Sparkline card={card} />

              <div className="cm-reserveFoot">
                <div>
                  <span className="cm-muted">24H </span>
                  <span style={{ color: getToneColor(card.delta_24h, card.is_stablecoin), fontWeight: 600 }}>
                    {fmtDeltaCompact(card.delta_24h, card)}
                  </span>
                </div>
                <div>
                  <span className="cm-muted">7D </span>
                  <span style={{ color: getToneColor(card.delta_7d, card.is_stablecoin), fontWeight: 600 }}>
                    {fmtDeltaCompact(card.delta_7d, card)}
                  </span>
                </div>
                <div className="cm-muted" style={{ fontSize: 11 }}>
                  {arbPulse != null ? `Arb实时 ${fmtUsdShort(arbPulse)}` : card.source_label}
                </div>
              </div>
              {stables && (
                <div className="cm-muted" style={{ fontSize: 11, marginTop: 6 }}>
                  {Object.entries(stables)
                    .filter(([, v]) => v > 0)
                    .map(([k, v]) => `${k} ${fmtUsdShort(v)}`)
                    .join(" · ")}
                </div>
              )}
              {card.anomaly_reason && (
                <div style={{ fontSize: 11, color: "var(--cm-warning)", marginTop: 6 }}>{card.anomaly_reason}</div>
              )}
            </div>
          );
        })}
      </div>

      <EtfFlowsPanel />

      <Modal
        title="自定义 1H 存量异动阈值"
        visible={modalOpen}
        confirmLoading={savingThresholds}
        onOk={saveThresholds}
        onCancel={() => setModalOpen(false)}
        okText="保存"
        cancelText="取消"
      >
        <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
          {(data?.cards || []).map((c) => (
            <div key={c.id} style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 12 }}>
              <div>
                <Text bold>{c.exchange_name} · {c.symbol}</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>默认 {c.default_threshold_1h.toLocaleString()} {c.unit}</div>
              </div>
              <InputNumber
                style={{ width: 170 }}
                min={1}
                value={thresholds[c.id] ?? c.threshold_1h}
                onChange={(v) => {
                  if (typeof v === "number" && v > 0) setThresholds((prev) => ({ ...prev, [c.id]: v }));
                }}
              />
            </div>
          ))}
        </div>
      </Modal>
    </div>
  );
}
