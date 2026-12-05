import { useEffect, useMemo, useRef, useState } from "react";
import {
  Button,
  Drawer,
  Input,
  InputNumber,
  Message,
  Popconfirm,
  Progress,
  Radio,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from "@arco-design/web-react";
import type * as echarts from "echarts";
import EChart from "../components/EChart";
import { API_BASE, fetchJson, fmtNum, fmtSigned, isAbortError } from "../utils/http";

const { Title, Text } = Typography;

type LegDraft = {
  symbol?: string;
  expiry: string;
  strike?: number;
  type: "C" | "P";
  side: "buy" | "sell";
  quantity?: number;
  entry_price?: number;
};

type LegEval = {
  symbol?: string;
  expiry: string;
  strike: number;
  type: "C" | "P";
  side: "buy" | "sell";
  quantity: number;
  entry_price: number;
  contract_symbol: string;
  multiplier: number;
  dte: number;
  live_mark: number;
  bid: number;
  ask: number;
  iv: number;
  entry_cashflow_usd: number;
  current_value_usd: number;
  unrealized_pnl_usd: number;
  unrealized_pnl_pct: number;
  intrinsic_usd: number;
  time_value_usd: number;
  delta: number;
  gamma: number;
  theta_day_usd: number;
  vega_1pct_usd: number;
  price_source: string;
};

type PositionEval = {
  id: number;
  name: string;
  market: "crypto" | "us";
  underlying: string;
  strategy: string;
  notes: string;
  alert_take_profit: number | null;
  alert_stop_loss: number | null;
  alert_enabled: boolean;
  spot_price: number;
  is_cross_expiry: boolean;
  net_cost_usd: number;
  current_value_usd: number;
  net_pnl_usd: number;
  roi_pct: number;
  net_intrinsic_usd: number;
  net_time_value_usd: number;
  net_delta: number;
  net_gamma: number;
  net_theta_day_usd: number;
  net_vega_1pct_usd: number;
  effective_leverage: number;
  max_profit_usd: number | null;
  max_loss_usd: number | null;
  profit_progress_pct: number | null;
  breakevens: number[];
  legs: LegEval[];
  payoff_curve: Array<{ spot: number; expiry_pnl: number; now_pnl: number }>;
};

type LiveContract = {
  symbol: string;
  expiry: string;
  strike: number;
  type: "C" | "P";
  mark: number;
  bid: number;
  ask: number;
  iv: number;
  delta: number;
};

function fmtCostLabel(netCost: number) {
  if (!Number.isFinite(netCost)) return "—";
  if (netCost >= 0) return `净支出 $${netCost.toFixed(2)}`;
  return `净收租 $${Math.abs(netCost).toFixed(2)}`;
}

function PayoffChart({ pos }: { pos: PositionEval }) {
  const option = useMemo<echarts.EChartsOption>(() => {
    const pts = pos.payoff_curve || [];
    const digits = pos.spot_price >= 1000 ? 0 : 1;
    const labels = pts.map((p) => p.spot.toFixed(digits));

    // Find closest x-axis category to current spot_price for vertical reference markLine
    let spotIdx = -1;
    let bestDiff = Infinity;
    for (let i = 0; i < pts.length; i++) {
      const d = Math.abs(pts[i].spot - pos.spot_price);
      if (d < bestDiff) {
        bestDiff = d;
        spotIdx = i;
      }
    }

    const markLineData: any[] = [
      { yAxis: 0, lineStyle: { color: "rgba(148,163,184,0.6)", type: "dashed" }, label: { formatter: "$0 盈亏线", color: "#9aa6b2" } },
    ];
    if (spotIdx >= 0) {
      markLineData.push({
        xAxis: labels[spotIdx],
        lineStyle: { color: "#fbbf24", type: "solid", width: 1.5 },
        label: { formatter: `现价 $${pos.spot_price.toFixed(digits)}`, color: "#fbbf24", position: "insideEndTop" },
      });
    }

    return {
      backgroundColor: "transparent",
      tooltip: {
        trigger: "axis",
        formatter: (params: any) => {
          const arr = Array.isArray(params) ? params : [params];
          const spot = arr[0]?.axisValue;
          const lines = [`标的价 $${spot}`];
          for (const p of arr) {
            lines.push(`${p.seriesName}: <b>${fmtSigned(Number(p.value))}</b>`);
          }
          return lines.join("<br/>");
        },
      },
      legend: {
        data: [pos.is_cross_expiry ? "近腿到期理论盈亏" : "到期盈亏", "当前(T+0)理论盈亏"],
        textStyle: { color: "#9aa6b2" },
        top: 0,
      },
      grid: { left: 56, right: 16, top: 34, bottom: 26 },
      xAxis: {
        type: "category",
        data: labels,
        axisLabel: { color: "#9aa6b2", fontSize: 10 },
      },
      yAxis: {
        type: "value",
        axisLabel: { color: "#9aa6b2", fontSize: 10, formatter: (v: number) => `$${v}` },
        splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
      },
      series: [
        {
          name: pos.is_cross_expiry ? "近腿到期理论盈亏" : "到期盈亏",
          type: "line",
          showSymbol: false,
          data: pts.map((p) => p.expiry_pnl),
          lineStyle: { width: 2.2, color: "#34d399" },
          markLine: { symbol: "none", silent: true, data: markLineData },
        },
        {
          name: "当前(T+0)理论盈亏",
          type: "line",
          showSymbol: false,
          smooth: true,
          data: pts.map((p) => p.now_pnl),
          lineStyle: { width: 2, type: "dashed", color: "#60a5fa" },
        },
      ],
    };
  }, [pos]);

  return <EChart option={option} height={225} />;
}

const defaultExpiry = () => new Date(Date.now() + 14 * 86400 * 1000).toISOString().slice(0, 10);
const dateRe = /^\d{4}-\d{2}-\d{2}$/;

function defaultLegsForMarket(mkt: "crypto" | "us"): LegDraft[] {
  const exp = defaultExpiry();
  if (mkt === "us") {
    return [
      { expiry: exp, strike: 720, type: "P", side: "buy", quantity: 1, entry_price: undefined },
      { expiry: exp, strike: 700, type: "P", side: "sell", quantity: 1, entry_price: undefined },
    ];
  }
  return [
    { expiry: exp, strike: 52000, type: "P", side: "buy", quantity: 0.01, entry_price: undefined },
    { expiry: exp, strike: 48000, type: "P", side: "sell", quantity: 0.01, entry_price: undefined },
  ];
}

export default function PositionsPage() {
  const [items, setItems] = useState<PositionEval[]>([]);
  const [loading, setLoading] = useState(true);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [simulating, setSimulating] = useState(false);

  // Form state
  const [name, setName] = useState("");
  const [market, setMarket] = useState<"crypto" | "us">("crypto");
  const [underlying, setUnderlying] = useState("BTC");
  const [strategy, setStrategy] = useState("bear_put");
  const [notes, setNotes] = useState("");
  const [legs, setLegs] = useState<LegDraft[]>(defaultLegsForMarket("crypto"));
  const [alertEnabled, setAlertEnabled] = useState(false);
  const [alertTP, setAlertTP] = useState<number | undefined>(undefined);
  const [alertSL, setAlertSL] = useState<number | undefined>(undefined);

  // Live chain picker + simulator preview
  const [contracts, setContracts] = useState<LiveContract[]>([]);
  const [chainSpot, setChainSpot] = useState(0);
  const [chainLoading, setChainLoading] = useState(false);
  const [simResult, setSimResult] = useState<PositionEval | null>(null);

  const listAbortRef = useRef<AbortController | null>(null);
  const chainAbortRef = useRef<AbortController | null>(null);

  const loadPositions = async () => {
    listAbortRef.current?.abort();
    const ctrl = new AbortController();
    listAbortRef.current = ctrl;
    setLoading(true);
    try {
      const j = await fetchJson<{ items: PositionEval[] }>(`${API_BASE}/api/positions`, { signal: ctrl.signal });
      setItems(j.items || []);
    } catch (e: any) {
      if (!isAbortError(e)) Message.error(`加载持仓失败：${e?.message || e}`);
    } finally {
      if (listAbortRef.current === ctrl) setLoading(false);
    }
  };

  useEffect(() => {
    loadPositions();
    const t = window.setInterval(loadPositions, 30000);
    return () => {
      window.clearInterval(t);
      listAbortRef.current?.abort();
      chainAbortRef.current?.abort();
    };
  }, []);

  const loadLiveChain = async (mkt = market, und = underlying) => {
    const clean = und.trim().toUpperCase();
    if (!clean) return;
    chainAbortRef.current?.abort();
    const ctrl = new AbortController();
    chainAbortRef.current = ctrl;
    setChainLoading(true);
    try {
      const j = await fetchJson<{ spot: number; contracts: LiveContract[] }>(
        `${API_BASE}/api/positions/contracts?market=${mkt}&underlying=${encodeURIComponent(clean)}`,
        { signal: ctrl.signal }
      );
      setChainSpot(j.spot || 0);
      setContracts(j.contracts || []);
    } catch (e: any) {
      if (!isAbortError(e)) {
        setContracts([]);
        setChainSpot(0);
        Message.error(`拉取 ${clean} 合约链失败：${e?.message || e}`);
      }
    } finally {
      if (chainAbortRef.current === ctrl) setChainLoading(false);
    }
  };

  const openPresetDemo = (mkt: "crypto" | "us") => {
    setEditingId(null);
    setMarket(mkt);
    setAlertEnabled(false);
    setAlertTP(undefined);
    setAlertSL(undefined);
    setSimResult(null);
    setContracts([]);
    setChainSpot(0);
    if (mkt === "crypto") {
      setUnderlying("BTC");
      setStrategy("bear_put");
      setName("BTC 12/18 52k/48k Bear Put 示例");
      setNotes("示例价差：可直接点击「实时试算预览」查看币安实盘净值、内在/时间价值拆解与盈亏曲线");
      setLegs([
        { expiry: "2026-12-18", strike: 52000, type: "P", side: "buy", quantity: 0.01, entry_price: 3085 },
        { expiry: "2026-12-18", strike: 48000, type: "P", side: "sell", quantity: 0.01, entry_price: 1770 },
      ]);
      setDrawerOpen(true);
      loadLiveChain("crypto", "BTC");
    } else {
      setUnderlying("SPY");
      setStrategy("bear_put");
      setName("SPY 12/18 730/710 Bear Put 示例");
      setNotes("美股示例价差：可从上方合约链一键换腿，点「实时试算预览」查看 CBOE 估值");
      setLegs([
        { expiry: "2026-12-18", strike: 730, type: "P", side: "buy", quantity: 1, entry_price: 14.5 },
        { expiry: "2026-12-18", strike: 710, type: "P", side: "sell", quantity: 1, entry_price: 7.2 },
      ]);
      setDrawerOpen(true);
      loadLiveChain("us", "SPY");
    }
  };

  const openNew = () => {
    setEditingId(null);
    setName("");
    setMarket("crypto");
    setUnderlying("BTC");
    setStrategy("bear_put");
    setNotes("");
    setAlertEnabled(false);
    setAlertTP(undefined);
    setAlertSL(undefined);
    setSimResult(null);
    setContracts([]);
    setChainSpot(0);
    setLegs(defaultLegsForMarket("crypto"));
    setDrawerOpen(true);
    loadLiveChain("crypto", "BTC");
  };

  const openEdit = (pos: PositionEval) => {
    setEditingId(pos.id);
    setName(pos.name);
    setMarket(pos.market);
    setUnderlying(pos.underlying);
    setStrategy(pos.strategy);
    setNotes(pos.notes || "");
    setAlertEnabled(pos.alert_enabled);
    setAlertTP(pos.alert_take_profit ?? undefined);
    setAlertSL(pos.alert_stop_loss ?? undefined);
    setSimResult(null);
    setContracts([]);
    setChainSpot(pos.spot_price || 0);
    setLegs(
      pos.legs.map((l) => ({
        symbol: l.contract_symbol,
        expiry: l.expiry,
        strike: l.strike,
        type: l.type,
        side: l.side,
        quantity: l.quantity,
        entry_price: l.entry_price,
      }))
    );
    setDrawerOpen(true);
    loadLiveChain(pos.market, pos.underlying);
  };

  // Explicit template generator button (never triggered accidentally when changing strategy label)
  const applyTemplateLegs = () => {
    const s = chainSpot > 0 ? chainSpot : market === "crypto" ? 50000 : 100;
    const step = s >= 10000 ? 2000 : s >= 1000 ? 100 : s >= 100 ? 5 : 2;
    const atm = Math.round(s / step) * step;
    const qty = market === "crypto" ? 0.01 : 1;
    const exp = contracts[0]?.expiry || defaultExpiry();

    const findMark = (strike: number, type: "C" | "P"): number | undefined => {
      const m = contracts.find((c) => c.expiry === exp && c.strike === strike && c.type === type);
      return m ? m.mark : undefined;
    };

    const mk = (strike: number, type: "C" | "P", side: "buy" | "sell"): LegDraft => ({
      expiry: exp,
      strike,
      type,
      side,
      quantity: qty,
      entry_price: findMark(strike, type),
    });

    if (strategy === "bear_put") {
      setLegs([mk(atm, "P", "buy"), mk(Math.max(step, atm - 2 * step), "P", "sell")]);
    } else if (strategy === "bull_put") {
      setLegs([mk(Math.max(step, atm - step), "P", "sell"), mk(Math.max(step, atm - 3 * step), "P", "buy")]);
    } else if (strategy === "bull_call") {
      setLegs([mk(atm, "C", "buy"), mk(atm + 2 * step, "C", "sell")]);
    } else if (strategy === "bear_call") {
      setLegs([mk(atm + step, "C", "sell"), mk(atm + 3 * step, "C", "buy")]);
    } else if (strategy === "long_put") {
      setLegs([mk(atm, "P", "buy")]);
    } else if (strategy === "long_call") {
      setLegs([mk(atm, "C", "buy")]);
    } else {
      setLegs([mk(Math.max(step, atm - step), "P", "sell"), mk(Math.max(step, atm - 3 * step), "P", "buy"), mk(atm + 2 * step, "C", "buy")]);
    }
    setSimResult(null);
    Message.info("已按所选策略套用参考腿（请核对各腿开仓价）");
  };

  const validateAndBuildPayload = () => {
    const und = underlying.trim().toUpperCase();
    if (!und) {
      Message.warning("请填写标的代码（如 BTC / SPY）");
      return null;
    }
    if (legs.length === 0) {
      Message.warning("请至少保留一条期权腿");
      return null;
    }
    const cleanLegs = [];
    for (let i = 0; i < legs.length; i++) {
      const l = legs[i];
      if (!dateRe.test(l.expiry || "")) {
        Message.warning(`第 ${i + 1} 条腿到期日格式必须为 YYYY-MM-DD`);
        return null;
      }
      if (typeof l.strike !== "number" || !Number.isFinite(l.strike) || l.strike <= 0) {
        Message.warning(`第 ${i + 1} 条腿行权价必须为正数`);
        return null;
      }
      if (typeof l.quantity !== "number" || !Number.isFinite(l.quantity) || l.quantity <= 0) {
        Message.warning(`第 ${i + 1} 条腿数量必须为正数`);
        return null;
      }
      if (market === "us" && Math.abs(l.quantity - Math.round(l.quantity)) > 1e-6) {
        Message.warning(`第 ${i + 1} 条腿美股期权张数必须为正整数`);
        return null;
      }
      if (typeof l.entry_price !== "number" || !Number.isFinite(l.entry_price) || l.entry_price < 0) {
        Message.warning(`第 ${i + 1} 条腿请填写有效的开仓价（可从上方实时合约链自动填充）`);
        return null;
      }
      cleanLegs.push({
        symbol: l.symbol,
        expiry: l.expiry,
        strike: l.strike,
        type: l.type,
        side: l.side,
        quantity: l.quantity,
        entry_price: l.entry_price,
      });
    }
    if (alertEnabled && alertTP == null && alertSL == null) {
      Message.warning("开启 TG 提醒时请至少填写止盈或止损盈亏线");
      return null;
    }
    return {
      name: name.trim() || `${und} ${strategy}`,
      market,
      underlying: und,
      strategy,
      notes,
      legs: cleanLegs,
      alert_enabled: alertEnabled,
      alert_take_profit: alertTP ?? null,
      alert_stop_loss: alertSL ?? null,
    };
  };

  const handleSimulate = async () => {
    const payload = validateAndBuildPayload();
    if (!payload || simulating) return;
    setSimulating(true);
    try {
      const j = await fetchJson<PositionEval>(`${API_BASE}/api/positions/simulate`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      setSimResult(j);
    } catch (e: any) {
      Message.error(`试算失败：${e?.message || e}`);
    } finally {
      setSimulating(false);
    }
  };

  const handleSave = async () => {
    const payload = validateAndBuildPayload();
    if (!payload || saving) return;
    setSaving(true);
    try {
      const url = editingId ? `${API_BASE}/api/positions/${editingId}` : `${API_BASE}/api/positions`;
      const method = editingId ? "PUT" : "POST";
      await fetchJson(url, {
        method,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      Message.success(editingId ? "组合已更新" : "组合已添加");
      setDrawerOpen(false);
      loadPositions();
    } catch (e: any) {
      Message.error(`保存失败：${e?.message || e}`);
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: number) => {
    try {
      await fetchJson(`${API_BASE}/api/positions/${id}`, { method: "DELETE" });
      Message.success("已删除");
      loadPositions();
    } catch (e: any) {
      Message.error(`删除失败：${e?.message || e}`);
    }
  };

  const legCols = [
    {
      title: "腿",
      render: (_: any, r: LegEval) => (
        <Space size={4}>
          <Tag size="small" color={r.side === "buy" ? "arcoblue" : "orange"}>
            {r.side === "buy" ? "买" : "卖"}
          </Tag>
          <span className="cm-number--mono" style={{ fontWeight: 600 }}>
            {(r.expiry || "").slice(5)} ${r.strike} {r.type === "C" ? "Call" : "Put"}
          </span>
          <Text className="cm-muted">×{r.quantity}</Text>
        </Space>
      ),
    },
    { title: "开仓 / 现金流", render: (_: any, r: LegEval) => `${r.entry_price} (${fmtSigned(r.entry_cashflow_usd)})` },
    {
      title: "实时标记价 / 市值",
      render: (_: any, r: LegEval) => (
        <span>
          {r.live_mark} ({fmtSigned(r.current_value_usd)}) <Text className="cm-muted" style={{ fontSize: 11 }}>IV {fmtNum(r.iv, 1)}%</Text>
        </span>
      ),
    },
    {
      title: "内在 / 时间价值",
      render: (_: any, r: LegEval) => (
        <span className="cm-number--mono">
          {fmtSigned(r.intrinsic_usd)} / <span style={{ color: "var(--cm-warning)" }}>{fmtSigned(r.time_value_usd)}</span>
        </span>
      ),
    },
    {
      title: "单腿盈亏",
      render: (_: any, r: LegEval) => (
        <span style={{ color: r.unrealized_pnl_usd >= 0 ? "var(--cm-success)" : "var(--cm-danger)", fontWeight: 600 }}>
          {fmtSigned(r.unrealized_pnl_usd)} ({r.unrealized_pnl_pct >= 0 ? "+" : ""}{fmtNum(r.unrealized_pnl_pct, 1)}%)
        </span>
      ),
    },
    {
      title: "Delta / Theta(天) / Vega",
      render: (_: any, r: LegEval) => (
        <span className="cm-number--mono" style={{ fontSize: 12 }}>
          Δ {r.delta} | Θ {fmtSigned(r.theta_day_usd)} | ν {fmtSigned(r.vega_1pct_usd)}
        </span>
      ),
    },
  ];

  return (
    <div className="cm-page">
      <div className="cm-sectionHeader">
        <div>
          <Title heading={5} style={{ margin: 0 }}>
            期权组合实盘追踪 & 策略计算器（币安 + 美股 CBOE）
          </Title>
          <Text className="cm-muted" style={{ fontSize: 12 }}>
            自动合并多腿账本：精确节点计算最大盈亏与盈亏平衡、支持跨到期日（日历/螃蟹）估值、拆解内在 vs 时间价值，并支持按净盈亏（PnL）推 TG 提醒
          </Text>
        </div>
        <Space>
          <Button size="small" loading={loading} onClick={loadPositions}>刷新估值</Button>
          <Button size="small" type="primary" onClick={openNew}>+ 新建 / 试算组合</Button>
        </Space>
      </div>

      {items.length === 0 && !loading ? (
        <div className="cm-card" style={{ padding: 32, textAlign: "center" }}>
          <Title heading={6} style={{ marginTop: 0 }}>还没有追踪中的期权组合</Title>
          <Text className="cm-muted" style={{ display: "block", marginBottom: 16 }}>
            录入你的垂直价差（如 BTC 52k/48k Bear Put Spread）、裸买、螃蟹或美股多腿组合，系统会自动拉取实时标记价和希腊字母
          </Text>
          <Space wrap>
            <Button type="primary" onClick={openNew}>+ 创建新组合</Button>
            <Button type="outline" onClick={() => openPresetDemo("crypto")}>一键试算 BTC Bear Put 示例</Button>
            <Button type="outline" onClick={() => openPresetDemo("us")}>一键试算 SPY Put 价差示例</Button>
          </Space>
        </div>
      ) : (
        items.map((pos) => (
          <div key={pos.id} className="cm-card" style={{ padding: 16, display: "flex", flexDirection: "column", gap: 12 }}>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", flexWrap: "wrap", gap: 8 }}>
              <Space wrap>
                <Tag color={pos.market === "crypto" ? "arcoblue" : "purple"}>
                  {pos.market === "crypto" ? "币安加密" : "美股CBOE"}
                </Tag>
                <Title heading={6} style={{ margin: 0 }}>{pos.name}</Title>
                {pos.is_cross_expiry && <Tag size="small" color="cyan">跨到期日</Tag>}
                <Text className="cm-muted">
                  {pos.underlying} 现价 <b>${(pos.spot_price || 0).toLocaleString()}</b>
                </Text>
                {pos.alert_enabled && (
                  <Tag size="small" color="gold">
                    TG 盈亏提醒 {pos.alert_take_profit != null ? `止盈≥${fmtSigned(pos.alert_take_profit)}` : ""}{" "}
                    {pos.alert_stop_loss != null ? `止损≤${fmtSigned(pos.alert_stop_loss)}` : ""}
                  </Tag>
                )}
              </Space>
              <Space>
                <Button size="mini" onClick={() => openEdit(pos)}>编辑</Button>
                <Popconfirm title="确认删除该期权组合？" onOk={() => handleDelete(pos.id)}>
                  <Button size="mini" status="danger">删除</Button>
                </Popconfirm>
              </Space>
            </div>

            <div className="cm-kpiGrid4">
              <div className="cm-subMetric">
                <div className="cm-muted" style={{ fontSize: 12 }}>真实净盈亏 / ROI</div>
                <div style={{ fontSize: 20, fontWeight: 700, color: pos.net_pnl_usd >= 0 ? "var(--cm-success)" : "var(--cm-danger)" }}>
                  {fmtSigned(pos.net_pnl_usd)} ({pos.roi_pct >= 0 ? "+" : ""}{fmtNum(pos.roi_pct, 1)}%)
                </div>
                <div className="cm-muted" style={{ fontSize: 12 }}>
                  {fmtCostLabel(pos.net_cost_usd)} → 现值 {fmtSigned(pos.current_value_usd)}
                </div>
              </div>

              <div className="cm-subMetric">
                <div className="cm-muted" style={{ fontSize: 12 }}>内在价值 vs 剩余时间价值</div>
                <div style={{ fontSize: 18, fontWeight: 700 }}>
                  {fmtSigned(pos.net_intrinsic_usd)} / <span style={{ color: "var(--cm-warning)" }}>{fmtSigned(pos.net_time_value_usd)}</span>
                </div>
                <div className="cm-muted" style={{ fontSize: 12 }}>
                  盈亏平衡: {pos.breakevens?.length ? pos.breakevens.map((b) => `$${b.toLocaleString()}`).join(", ") : "—"}
                </div>
              </div>

              <div className="cm-subMetric">
                <div className="cm-muted" style={{ fontSize: 12 }}>净希腊字母 & 有效杠杆 (Omega)</div>
                <div style={{ fontSize: 16, fontWeight: 700 }}>
                  Ω {fmtNum(pos.effective_leverage, 1)}x · Θ {fmtSigned(pos.net_theta_day_usd)}/天
                </div>
                <div className="cm-muted" style={{ fontSize: 12 }}>
                  净 Δ {pos.net_delta} · 净 ν {fmtSigned(pos.net_vega_1pct_usd)} / 1%IV
                </div>
              </div>

              <div className="cm-subMetric">
                <div className="cm-muted" style={{ fontSize: 12 }}>
                  到期满额进度 {pos.max_profit_usd != null ? `(上限 ${fmtSigned(pos.max_profit_usd)})` : "(盈利不封顶)"}
                </div>
                {pos.profit_progress_pct != null ? (
                  <>
                    <Progress
                      percent={Math.max(0, Math.min(100, Math.round(pos.profit_progress_pct)))}
                      status={pos.net_pnl_usd >= 0 ? "success" : "error"}
                      style={{ marginTop: 6 }}
                    />
                    <div className="cm-muted" style={{ fontSize: 12, marginTop: 4 }}>
                      最大亏损: {pos.max_loss_usd != null ? fmtSigned(pos.max_loss_usd) : "无上限"}
                    </div>
                  </>
                ) : (
                  <div className="cm-muted" style={{ fontSize: 13, marginTop: 6 }}>
                    最大亏损: {pos.max_loss_usd != null ? fmtSigned(pos.max_loss_usd) : "无上限"}
                  </div>
                )}
              </div>
            </div>

            <div className="cm-grid2">
              <div>
                <Table
                  size="small"
                  rowKey={(r: LegEval, i?: number) => `${r.contract_symbol}-${i}`}
                  columns={legCols as any}
                  data={pos.legs}
                  pagination={false}
                  scroll={{ x: "max-content" }}
                />
                {pos.notes && <div className="cm-muted" style={{ fontSize: 12, marginTop: 8 }}>备注：{pos.notes}</div>}
              </div>
              <div>
                <PayoffChart pos={pos} />
              </div>
            </div>
          </div>
        ))
      )}

      <Drawer
        title={editingId ? "编辑期权组合" : "新建 / 试算期权组合"}
        visible={drawerOpen}
        onCancel={() => setDrawerOpen(false)}
        width={690}
        footer={
          <Space>
            <Button onClick={() => setDrawerOpen(false)}>取消</Button>
            <Button type="outline" loading={simulating} onClick={handleSimulate}>实时试算预览</Button>
            <Button type="primary" loading={saving} onClick={handleSave}>保存组合</Button>
          </Space>
        }
      >
        <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
          <Space wrap>
            <Radio.Group
              type="button"
              size="small"
              value={market}
              onChange={(v: "crypto" | "us") => {
                setMarket(v);
                const nextUnd = v === "crypto" ? "BTC" : "SPY";
                setUnderlying(nextUnd);
                setContracts([]);
                setChainSpot(0);
                setSimResult(null);
                setLegs(defaultLegsForMarket(v));
                loadLiveChain(v, nextUnd);
              }}
            >
              <Radio value="crypto">币安加密期权</Radio>
              <Radio value="us">美股 CBOE 期权</Radio>
            </Radio.Group>
            <Input
              size="small"
              style={{ width: 115 }}
              placeholder="标的如 BTC/SPY"
              value={underlying}
              onChange={(v) => {
                setUnderlying(v.toUpperCase());
                setContracts([]);
                setSimResult(null);
              }}
            />
            <Button size="small" loading={chainLoading} onClick={() => loadLiveChain(market, underlying)}>
              拉取实时合约链 {chainSpot > 0 ? `($${chainSpot.toLocaleString()})` : ""}
            </Button>
          </Space>

          <Space wrap>
            <Input size="small" style={{ width: 230 }} placeholder="组合名称（如 12/18 BTC 52k/48k）" value={name} onChange={setName} />
            <Select size="small" style={{ width: 165 }} value={strategy} onChange={(v) => setStrategy(v)}>
              <Select.Option value="bear_put">Bear Put 熊市看跌价差</Select.Option>
              <Select.Option value="bull_put">Bull Put 牛市看跌价差</Select.Option>
              <Select.Option value="bull_call">Bull Call 牛市看涨价差</Select.Option>
              <Select.Option value="bear_call">Bear Call 熊市看涨价差</Select.Option>
              <Select.Option value="long_put">裸买 Put</Select.Option>
              <Select.Option value="long_call">裸买 Call</Select.Option>
              <Select.Option value="crab">螃蟹 / 自定义多腿</Select.Option>
            </Select>
            <Button size="small" type="outline" onClick={applyTemplateLegs}>套用策略模板</Button>
          </Space>

          <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
              <Text bold style={{ fontSize: 13 }}>
                期权腿明细（{market === "crypto" ? "数量=币数如 0.01，价格=每 1 币美元报价" : "数量=整数张(1张=100股)，价格=每股权利金"}）
              </Text>
              <Button
                size="mini"
                onClick={() => {
                  setSimResult(null);
                  setLegs((prev) => [
                    ...prev,
                    {
                      expiry: prev[0]?.expiry || defaultExpiry(),
                      strike: prev[0]?.strike,
                      type: "P",
                      side: "buy",
                      quantity: market === "crypto" ? 0.01 : 1,
                      entry_price: undefined,
                    },
                  ]);
                }}
              >
                + 加一条腿
              </Button>
            </div>

            {legs.map((leg, idx) => (
              <div key={idx} className="cm-card" style={{ padding: 10, display: "flex", flexDirection: "column", gap: 8 }}>
                {contracts.length > 0 && (
                  <Select
                    size="small"
                    showSearch
                    allowClear
                    placeholder="从实时合约链快速选一条合约（自动填到期/行权价/实时标记价）"
                    onChange={(sym: string) => {
                      const c = contracts.find((x) => x.symbol === sym);
                      if (!c) return;
                      setSimResult(null);
                      setLegs((prev) =>
                        prev.map((item, i) =>
                          i === idx
                            ? { ...item, symbol: c.symbol, expiry: c.expiry, strike: c.strike, type: c.type, entry_price: c.mark }
                            : item
                        )
                      );
                    }}
                  >
                    {contracts.map((c) => (
                      <Select.Option key={c.symbol} value={c.symbol}>
                        {c.expiry} | ${c.strike} {c.type} | Mark ${c.mark} | IV {c.iv}% | Δ {c.delta}
                      </Select.Option>
                    ))}
                  </Select>
                )}

                <Space wrap size={6}>
                  <Select
                    size="small"
                    style={{ width: 76 }}
                    value={leg.side}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, side: v } : it)));
                    }}
                  >
                    <Select.Option value="buy">买</Select.Option>
                    <Select.Option value="sell">卖</Select.Option>
                  </Select>
                  <Select
                    size="small"
                    style={{ width: 80 }}
                    value={leg.type}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, type: v, symbol: undefined } : it)));
                    }}
                  >
                    <Select.Option value="P">Put</Select.Option>
                    <Select.Option value="C">Call</Select.Option>
                  </Select>
                  <Input
                    size="small"
                    style={{ width: 115 }}
                    placeholder="YYYY-MM-DD"
                    value={leg.expiry}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, expiry: v, symbol: undefined } : it)));
                    }}
                  />
                  <InputNumber
                    size="small"
                    style={{ width: 105 }}
                    min={0.01}
                    prefix="K"
                    placeholder="行权价"
                    value={leg.strike}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, strike: typeof v === "number" ? v : undefined, symbol: undefined } : it)));
                    }}
                  />
                  <InputNumber
                    size="small"
                    style={{ width: 92 }}
                    min={market === "crypto" ? 0.001 : 1}
                    step={market === "crypto" ? 0.01 : 1}
                    precision={market === "crypto" ? 4 : 0}
                    prefix="量"
                    value={leg.quantity}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, quantity: typeof v === "number" ? v : undefined } : it)));
                    }}
                  />
                  <InputNumber
                    size="small"
                    style={{ width: 112 }}
                    min={0}
                    prefix="价"
                    placeholder="必填开仓价"
                    value={leg.entry_price}
                    onChange={(v) => {
                      setSimResult(null);
                      setLegs((prev) => prev.map((it, i) => (i === idx ? { ...it, entry_price: typeof v === "number" ? v : undefined } : it)));
                    }}
                  />
                  {legs.length > 1 && (
                    <Button
                      size="mini"
                      status="danger"
                      onClick={() => {
                        setSimResult(null);
                        setLegs((prev) => prev.filter((_, i) => i !== idx));
                      }}
                    >
                      删
                    </Button>
                  )}
                </Space>
              </div>
            ))}
          </div>

          <Input size="small" placeholder="备注（如：净盈亏达 +$22 限价止盈）" value={notes} onChange={setNotes} />

          <div className="cm-card" style={{ padding: 10, display: "flex", alignItems: "center", justifyContent: "space-between", flexWrap: "wrap", gap: 8 }}>
            <Space>
              <Switch size="small" checked={alertEnabled} onChange={setAlertEnabled} />
              <Text>TG 净盈亏(PnL)提醒</Text>
            </Space>
            <Space>
              <InputNumber size="small" style={{ width: 155 }} placeholder="止盈净盈亏 ≥ $" value={alertTP} onChange={(v) => setAlertTP(typeof v === "number" ? v : undefined)} />
              <InputNumber size="small" style={{ width: 155 }} placeholder="止损净盈亏 ≤ $" value={alertSL} onChange={(v) => setAlertSL(typeof v === "number" ? v : undefined)} />
            </Space>
          </div>

          {simResult && (
            <div className="cm-card" style={{ padding: 12 }}>
              <Text bold>
                试算预览（现价 ${simResult.spot_price.toLocaleString()}{simResult.is_cross_expiry ? " · 跨到期日" : ""}）
              </Text>
              <div style={{ display: "flex", flexWrap: "wrap", gap: 14, marginTop: 6, fontSize: 13 }}>
                <span>{fmtCostLabel(simResult.net_cost_usd)}</span>
                <span>当前现值: <b>{fmtSigned(simResult.current_value_usd)}</b></span>
                <span>净盈亏: <b style={{ color: simResult.net_pnl_usd >= 0 ? "var(--cm-success)" : "var(--cm-danger)" }}>{fmtSigned(simResult.net_pnl_usd)} ({fmtNum(simResult.roi_pct, 1)}%)</b></span>
                <span>有效杠杆: <b>{fmtNum(simResult.effective_leverage, 1)}x</b></span>
                <span>净 Theta: <b>{fmtSigned(simResult.net_theta_day_usd)}/天</b></span>
              </div>
              <PayoffChart pos={simResult} />
            </div>
          )}
        </div>
      </Drawer>
    </div>
  );
}
