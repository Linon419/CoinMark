import { useEffect, useMemo, useRef, useState } from "react";
import { Button, Input, Message, Modal, Radio, Space, Spin, Table, Tag, Typography } from "@arco-design/web-react";
import type * as echarts from "echarts";
import EChart from "../components/EChart";
import { API_BASE, fetchJson, fmtNum, fmtPrice, fmtUsdCompact, fmtUsdUnsigned, isAbortError } from "../utils/http";

const { Title, Text } = Typography;

type USTickerSummary = {
  symbol: string;
  updated_ts: number;
  last_trade_time: string;
  spot_price: number;
  change_pct: number;
  iv30: number;
  iv30_change: number;
  rv_10d: number;
  rv_21d: number;
  total_net_gex: number;
  gex_regime: "positive" | "negative" | "";
  gamma_flip: number | null;
  put_wall: number;
  call_wall: number;
  max_pain: number;
  max_pain_expiry: string;
  front_iv: number;
  back_iv: number;
  term_inverted: boolean;
  skew_25: number;
  pc_vol_ratio: number;
  pc_oi_ratio: number;
  uoa_count: number;
  top_uoa_prem_usd: number;
  signals: string[];
};

type USOptionContract = {
  option: string;
  expiry: string;
  dte: number;
  strike: number;
  type: "C" | "P";
  bid: number;
  ask: number;
  mid: number;
  volume: number;
  open_interest: number;
  vol_oi_ratio: number;
  premium_usd: number;
  iv: number;
  delta: number;
  prem_share: number;
  side?: "buy" | "sell" | "mid";
};

type USTickerDetail = USTickerSummary & {
  strike_gex: Array<{ strike: number; call_gex: number; put_gex: number; net_gex: number; call_oi: number; put_oi: number }>;
  term_structure: TermPoint[];
  uoa_contracts: USOptionContract[];
};

type TermPoint = { expiry: string; dte: number; atm_iv: number; skew_25: number; move_pct: number };

const SIDE_LABEL: Record<string, { text: string; color: string }> = {
  buy: { text: "偏买", color: "green" },
  sell: { text: "偏卖", color: "red" },
  mid: { text: "中间", color: "gray" },
};

type USScanPayload = {
  updated_ts: number;
  is_syncing: boolean;
  vix?: { price: number; change_pct: number; updated_ts: number };
  watchlist: string[];
  items: USTickerSummary[];
};

export default function USOptionsPage() {
  const [scan, setScan] = useState<USScanPayload | null>(null);
  const [filter, setFilter] = useState<"all" | "neg_gex" | "inverted" | "uoa">("all");
  const [selectedSym, setSelectedSym] = useState<string>("SPY");
  const [detail, setDetail] = useState<USTickerDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [editModal, setEditModal] = useState(false);
  const [savingWatchlist, setSavingWatchlist] = useState(false);
  const [watchlistText, setWatchlistText] = useState("");
  const [quickAdd, setQuickAdd] = useState("");

  const detailAbortRef = useRef<AbortController | null>(null);
  const timersRef = useRef<number[]>([]);

  const clearTimers = () => {
    for (const id of timersRef.current) window.clearTimeout(id);
    timersRef.current = [];
  };

  const loadScan = async () => {
    try {
      const data = await fetchJson<USScanPayload>(`${API_BASE}/api/options/us/scan`);
      setScan(data);
    } catch {
      // silent on background poll
    }
  };

  const loadDetail = async (sym: string, force = false) => {
    detailAbortRef.current?.abort();
    const ctrl = new AbortController();
    detailAbortRef.current = ctrl;
    setDetailLoading(true);
    setDetailError("");
    try {
      const d = await fetchJson<USTickerDetail>(
        `${API_BASE}/api/options/us/ticker/${encodeURIComponent(sym)}${force ? "?refresh=1" : ""}`,
        { signal: ctrl.signal }
      );
      setDetail(d);
    } catch (e: any) {
      if (!isAbortError(e)) {
        setDetail(null);
        const msg = e?.message || "未查询到该标的期权链";
        setDetailError(`${sym}: ${msg}`);
        Message.error(`查询 ${sym} 失败：${msg}`);
      }
    } finally {
      if (detailAbortRef.current === ctrl) setDetailLoading(false);
    }
  };

  useEffect(() => {
    loadScan();
    const t = window.setInterval(loadScan, 30000);
    return () => {
      window.clearInterval(t);
      clearTimers();
    };
  }, []);

  useEffect(() => {
    if (selectedSym) loadDetail(selectedSym, false);
    return () => detailAbortRef.current?.abort();
  }, [selectedSym]);

  const triggerRescan = async () => {
    try {
      await fetchJson(`${API_BASE}/api/options/us/refresh`, { method: "POST" });
      Message.info("已触发美股观察池全量扫描（CBOE）");
      timersRef.current.push(window.setTimeout(loadScan, 3000));
    } catch (e: any) {
      Message.error(`触发重扫失败：${e?.message || e}`);
    }
  };

  const openWatchlistModal = () => {
    setWatchlistText((scan?.watchlist || []).join(", "));
    setEditModal(true);
  };

  const saveWatchlist = async () => {
    const tickers = watchlistText
      .split(/[\s,，]+/)
      .map((s) => s.trim().toUpperCase())
      .filter(Boolean);
    if (tickers.length === 0) {
      Message.warning("观察池不能为空");
      return;
    }
    setSavingWatchlist(true);
    try {
      await fetchJson(`${API_BASE}/api/options/us/watchlist`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ watchlist: tickers }),
      });
      Message.success("观察池已更新并开始扫描");
      setEditModal(false);
      timersRef.current.push(window.setTimeout(loadScan, 1500));
    } catch (e: any) {
      Message.error(`保存失败：${e?.message || e}`);
    } finally {
      setSavingWatchlist(false);
    }
  };

  const handleQuickLookup = () => {
    const sym = quickAdd.trim().toUpperCase();
    if (!sym) return;
    if (sym === selectedSym) {
      loadDetail(sym, true);
    } else {
      setSelectedSym(sym);
    }
    setQuickAdd("");
  };

  const filteredItems = useMemo(() => {
    const list = scan?.items || [];
    if (filter === "neg_gex") return list.filter((x) => x.gex_regime === "negative");
    if (filter === "inverted") return list.filter((x) => x.term_inverted);
    if (filter === "uoa") return list.filter((x) => (x.signals || []).includes("UOA集中"));
    return list;
  }, [scan, filter]);

  const gexOption = useMemo<echarts.EChartsOption>(() => {
    const raw = detail?.strike_gex || [];
    const spot = detail?.spot_price || 0;
    // Keep top 26 significant strikes (always preserving Put Wall, Call Wall, and closest strike to spot)
    let items = raw;
    if (raw.length > 26) {
      const keep = new Set<number>();
      if (detail?.put_wall) keep.add(detail.put_wall);
      if (detail?.call_wall) keep.add(detail.call_wall);
      // Closest strike to spot & gamma flip
      const addClosest = (target: number | null | undefined) => {
        if (!target) return;
        let bestS = raw[0].strike;
        let bestD = Infinity;
        for (const r of raw) {
          const d = Math.abs(r.strike - target);
          if (d < bestD) {
            bestD = d;
            bestS = r.strike;
          }
        }
        keep.add(bestS);
      };
      addClosest(spot);
      addClosest(detail?.gamma_flip);
      const byMag = [...raw].sort((a, b) => Math.abs(b.net_gex) - Math.abs(a.net_gex));
      for (const r of byMag) {
        if (keep.size >= 26) break;
        keep.add(r.strike);
      }
      items = raw.filter((r) => keep.has(r.strike));
    }

    const labels = items.map((i) => `$${i.strike}`);

    const nearestIdx = (target: number) => {
      if (!target || items.length === 0) return -1;
      let best = -1;
      let bestD = Infinity;
      for (let i = 0; i < items.length; i++) {
        const d = Math.abs(items[i].strike - target);
        if (d < bestD) {
          bestD = d;
          best = i;
        }
      }
      return best;
    };

    const markLines: any[] = [];
    const spotIdx = nearestIdx(spot);
    if (spotIdx >= 0) {
      markLines.push({
        yAxis: labels[spotIdx],
        lineStyle: { color: "#fbbf24", type: "dashed", width: 1.8 },
        label: {
          formatter: `现价 $${fmtNum(spot, 1)}`,
          color: "#fbbf24",
          backgroundColor: "rgba(10, 18, 30, 0.92)",
          borderColor: "rgba(251, 191, 36, 0.45)",
          borderWidth: 1,
          borderRadius: 4,
          padding: [2, 6],
          position: "insideStartTop",
        },
      });
    }
    if (detail?.gamma_flip && items.length > 0 && detail.gamma_flip >= items[0].strike && detail.gamma_flip <= items[items.length - 1].strike) {
      const flipIdx = nearestIdx(detail.gamma_flip);
      if (flipIdx >= 0 && flipIdx !== spotIdx) {
        markLines.push({
          yAxis: labels[flipIdx],
          lineStyle: { color: "#a78bfa", type: "dotted", width: 1.6 },
          label: {
            formatter: `Flip $${fmtNum(detail.gamma_flip, 1)}`,
            color: "#c4b5fd",
            backgroundColor: "rgba(10, 18, 30, 0.92)",
            borderColor: "rgba(167, 139, 250, 0.45)",
            borderWidth: 1,
            borderRadius: 4,
            padding: [2, 6],
            position: "insideStartTop",
          },
        });
      }
    }

    const sortedAbs = [...items].map((it, idx) => ({ idx, mag: Math.abs(it.net_gex) })).sort((a, b) => b.mag - a.mag);
    const topSet = new Set(sortedAbs.slice(0, 4).map((x) => x.idx));

    return {
      backgroundColor: "transparent",
      tooltip: {
        trigger: "axis",
        axisPointer: { type: "shadow" },
        formatter: (params: any) => {
          const p = Array.isArray(params) ? params[0] : params;
          const row = items[p?.dataIndex];
          if (!row) return "";
          return `Strike $${row.strike}<br/>Net GEX: <b>${fmtUsdCompact(row.net_gex)}</b><br/>Call OI: ${(row.call_oi || 0).toLocaleString()} | Put OI: ${(row.put_oi || 0).toLocaleString()}`;
        },
      },
      grid: { left: 56, right: 44, top: 20, bottom: 28 },
      xAxis: {
        type: "value",
        splitNumber: 4,
        min: (v: { min: number }) => (v.min < 0 ? v.min * 1.24 : 0),
        max: (v: { max: number }) => (v.max > 0 ? v.max * 1.24 : 0),
        axisLabel: { color: "#9aa6b2", fontSize: 10, formatter: (v: number) => fmtUsdCompact(v) },
        splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
      },
      yAxis: {
        type: "category",
        data: labels,
        axisLabel: { color: "#cbd5e1", fontSize: 11, interval: 0 },
        axisTick: { alignWithLabel: true },
      },
      series: [
        {
          type: "bar",
          barMaxWidth: 12,
          markLine: { symbol: "none", silent: true, data: markLines },
          data: items.map((i, idx) => ({
            value: i.net_gex,
            itemStyle: {
              color: i.net_gex >= 0 ? "#34d399" : "#fb7185",
              borderRadius: i.net_gex >= 0 ? [0, 4, 4, 0] : [4, 0, 0, 4],
            },
            label: topSet.has(idx)
              ? {
                  show: true,
                  position: i.net_gex >= 0 ? "right" : "left",
                  formatter: fmtUsdCompact(i.net_gex),
                  color: "#e2e8f0",
                  fontSize: 10,
                }
              : { show: false },
          })),
        },
      ],
    };
  }, [detail]);

  const termOption = useMemo<echarts.EChartsOption>(() => {
    const items = detail?.term_structure || [];
    return {
      backgroundColor: "transparent",
      tooltip: { trigger: "axis" },
      grid: { left: 44, right: 16, top: 20, bottom: 28 },
      xAxis: {
        type: "category",
        data: items.map((i) => `${(i.expiry || "").slice(5)} (${Math.round(i.dte)}d)`),
        axisLabel: { color: "#9aa6b2", fontSize: 10 },
      },
      yAxis: {
        type: "value",
        scale: true,
        axisLabel: { color: "#9aa6b2", fontSize: 10, formatter: (v: number) => `${v}%` },
        splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
      },
      series: [
        {
          name: "ATM IV%",
          type: "line",
          smooth: true,
          data: items.map((i) => i.atm_iv),
          lineStyle: { width: 2.4, color: detail?.term_inverted ? "#fb7185" : "#60a5fa" },
          itemStyle: { color: detail?.term_inverted ? "#fb7185" : "#60a5fa" },
        },
      ],
    };
  }, [detail]);

  const scanCols = [
    {
      title: "标的",
      width: 68,
      fixed: "left" as const,
      render: (_: any, r: USTickerSummary) => (
        <Button
          type="text"
          size="small"
          style={{ padding: 0, fontWeight: 700, color: selectedSym === r.symbol ? "var(--cm-primary)" : undefined }}
          onClick={() => setSelectedSym(r.symbol)}
        >
          {r.symbol}
        </Button>
      ),
    },
    {
      title: "现价 / 涨跌",
      width: 96,
      render: (_: any, r: USTickerSummary) =>
        r.spot_price > 0 ? (
          <div className="cm-number--mono" style={{ lineHeight: 1.25 }}>
            <div style={{ fontWeight: 600 }}>${fmtNum(r.spot_price, 2)}</div>
            <div style={{ fontSize: 11, color: (r.change_pct ?? 0) >= 0 ? "var(--cm-success)" : "var(--cm-danger)" }}>
              {(r.change_pct ?? 0) >= 0 ? "+" : ""}{fmtNum(r.change_pct, 2)}%
            </div>
          </div>
        ) : (
          <Text className="cm-muted">扫描中...</Text>
        ),
    },
    {
      title: "IV30",
      width: 68,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.iv30 || 0) - (b.iv30 || 0),
      render: (_: any, r: USTickerSummary) => <span className="cm-number--mono" style={{ whiteSpace: "nowrap" }}>{r.iv30 > 0 ? `${fmtNum(r.iv30, 1)}%` : "—"}</span>,
    },
    {
      title: "Net GEX",
      width: 95,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.total_net_gex || 0) - (b.total_net_gex || 0),
      render: (_: any, r: USTickerSummary) =>
        r.spot_price > 0 ? (
          <span className="cm-number--mono" style={{ fontWeight: 600, whiteSpace: "nowrap", color: r.gex_regime === "negative" ? "var(--cm-danger)" : "var(--cm-success)" }}>
            {fmtUsdCompact(r.total_net_gex)}
          </span>
        ) : (
          "—"
        ),
    },
    {
      title: "Gamma Flip",
      width: 82,
      render: (_: any, r: USTickerSummary) => <span className="cm-number--mono" style={{ whiteSpace: "nowrap" }}>{r.gamma_flip ? `$${fmtNum(r.gamma_flip, 1)}` : "—"}</span>,
    },
    {
      title: "Put / Call Wall",
      width: 112,
      render: (_: any, r: USTickerSummary) =>
        r.put_wall || r.call_wall ? (
          <span className="cm-number--mono" style={{ whiteSpace: "nowrap" }}>
            <span style={{ color: "var(--cm-danger)" }}>{fmtPrice(r.put_wall, 0)}</span> /{" "}
            <span style={{ color: "var(--cm-success)" }}>{fmtPrice(r.call_wall, 0)}</span>
          </span>
        ) : (
          "—"
        ),
    },
    {
      title: "期限结构",
      width: 116,
      render: (_: any, r: USTickerSummary) =>
        r.front_iv > 0 ? (
          <Space size={4} style={{ whiteSpace: "nowrap" }}>
            <span className="cm-number--mono" style={{ fontSize: 12 }}>{fmtNum(r.front_iv, 0)}/{fmtNum(r.back_iv, 0)}%</span>
            {r.term_inverted && <Tag size="small" color="red">倒挂</Tag>}
          </Space>
        ) : (
          "—"
        ),
    },
    {
      title: "25D Skew",
      width: 74,
      render: (_: any, r: USTickerSummary) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap" }}>
          {r.spot_price > 0 ? `${(r.skew_25 ?? 0) >= 0 ? "+" : ""}${fmtNum(r.skew_25, 1)}%` : "—"}
        </span>
      ),
    },
    {
      title: "P/C 比",
      width: 62,
      render: (_: any, r: USTickerSummary) => <span className="cm-number--mono">{r.pc_vol_ratio > 0 ? fmtNum(r.pc_vol_ratio, 2) : "—"}</span>,
    },
    {
      title: "UOA 异动",
      width: 92,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.top_uoa_prem_usd || 0) - (b.top_uoa_prem_usd || 0),
      render: (_: any, r: USTickerSummary) =>
        (r.uoa_count || 0) > 0 ? (
          <div className="cm-number--mono" style={{ lineHeight: 1.25 }}>
            <div style={{ fontWeight: 700, color: (r.top_uoa_prem_usd || 0) >= 1e6 ? "var(--cm-warning)" : "var(--cm-primary)" }}>
              {fmtUsdUnsigned(r.top_uoa_prem_usd)}
            </div>
            <div className="cm-muted" style={{ fontSize: 11 }}>{r.uoa_count} 笔</div>
          </div>
        ) : (
          <Text className="cm-muted">0</Text>
        ),
    },
    {
      title: "雷达标签",
      width: 195,
      render: (_: any, r: USTickerSummary) => (
        <Space size={4} wrap>
          {(r.signals || []).map((s, i) => (
            <Tag key={i} size="small" color={s.includes("负GEX") || s.includes("倒挂") ? "red" : s.includes("UOA") ? "gold" : "arcoblue"}>
              {s}
            </Tag>
          ))}
        </Space>
      ),
    },
  ];

  const uoaCols = [
    { title: "到期日", width: 105, render: (_: any, r: USOptionContract) => `${(r.expiry || "").slice(5)} (${Math.round(r.dte)}d)` },
    {
      title: "合约",
      width: 115,
      render: (_: any, r: USOptionContract) => (
        <Tag size="small" color={r.type === "C" ? "green" : "red"}>
          ${r.strike} {r.type === "C" ? "CALL" : "PUT"}
        </Tag>
      ),
    },
    { title: "中间价", width: 75, render: (_: any, r: USOptionContract) => `$${fmtNum(r.mid, 2)}` },
    { title: "成交量", width: 85, render: (_: any, r: USOptionContract) => Math.round(r.volume || 0).toLocaleString() },
    { title: "持仓(OI)", width: 85, render: (_: any, r: USOptionContract) => Math.round(r.open_interest || 0).toLocaleString() },
    {
      title: "Vol/OI",
      width: 80,
      render: (_: any, r: USOptionContract) => (
        <span style={{ fontWeight: 700, color: (r.vol_oi_ratio || 0) >= 3 ? "var(--cm-warning)" : undefined }}>
          {fmtNum(r.vol_oi_ratio, 1)}x
        </span>
      ),
    },
    {
      title: "方向(推断)",
      width: 85,
      render: (_: any, r: USOptionContract) =>
        r.side && SIDE_LABEL[r.side] ? <Tag size="small" color={SIDE_LABEL[r.side].color}>{SIDE_LABEL[r.side].text}</Tag> : <Text className="cm-muted">—</Text>,
    },
    { title: "IV", width: 70, render: (_: any, r: USOptionContract) => `${fmtNum(r.iv, 1)}%` },
    { title: "Delta", width: 70, render: (_: any, r: USOptionContract) => fmtNum(r.delta, 2) },
    {
      title: "预估权利金",
      width: 110,
      render: (_: any, r: USOptionContract) => (
        <span className="cm-number--mono" style={{ fontWeight: 700, color: (r.premium_usd || 0) >= 1e6 ? "var(--cm-warning)" : "var(--cm-primary)" }}>
          {fmtUsdUnsigned(r.premium_usd)}
        </span>
      ),
    },
    {
      title: "占全天",
      width: 75,
      render: (_: any, r: USOptionContract) => (
        <span className="cm-number--mono" style={{ color: (r.prem_share || 0) >= 2 ? "var(--cm-warning)" : undefined }}>
          {fmtNum(r.prem_share, 1)}%
        </span>
      ),
    },
  ];

  const maxPainDist = detail && detail.max_pain > 0 && detail.spot_price > 0 ? (detail.max_pain / detail.spot_price - 1) * 100 : null;
  const ivRvRows =
    detail && detail.rv_10d > 0 && detail.rv_21d > 0
      ? [
          { label: "近端 IV vs 近 10 日实际", iv: detail.front_iv, rv: detail.rv_10d },
          { label: "IV30 vs 近 21 日实际", iv: detail.iv30, rv: detail.rv_21d },
        ]
      : [];
  const moveRows = (detail?.term_structure || []).filter((t) => t.dte >= 0.5 && t.dte <= 120 && t.move_pct > 0);
  const dataAsOf = scan?.items.find((x) => x.last_trade_time)?.last_trade_time || "";

  return (
    <div className="cm-page">
      <div className="cm-sectionHeader">
        <div>
          <Space size={10} align="center">
            <Title heading={5} style={{ margin: 0 }}>
              美股期权全链扫描（CBOE）
            </Title>
            {scan?.vix && Number.isFinite(scan.vix.price) && (
              <Tag color={scan.vix.price >= 20 ? "red" : "green"}>
                ^VIX {fmtNum(scan.vix.price, 2)} ({(scan.vix.change_pct ?? 0) >= 0 ? "+" : ""}{fmtNum(scan.vix.change_pct, 2)}%)
              </Tag>
            )}
          </Space>
          <Text className="cm-muted" style={{ fontSize: 12, display: "block", marginTop: 4 }}>
            统一美股 BS(r=4.3%) 口径扫描观察池 GEX / Gamma Flip / 0DTE / 期限倒挂 / 异动期权大单（Vol/OI 爆发），点击任意标的查看完整雷达
          </Text>
        </div>

        <Space wrap>
          <Input
            size="small"
            style={{ width: 145 }}
            placeholder="查任意美股如 PLTR"
            value={quickAdd}
            onChange={setQuickAdd}
            onPressEnter={handleQuickLookup}
          />
          <Button size="small" onClick={handleQuickLookup}>直查</Button>
          <Button size="small" onClick={openWatchlistModal}>编辑观察池</Button>
          <Button size="small" type="primary" loading={scan?.is_syncing} onClick={triggerRescan}>
            重扫观察池
          </Button>
        </Space>
      </div>

      <div className="cm-card" style={{ padding: 12 }}>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", marginBottom: 10, flexWrap: "wrap", gap: 8 }}>
          <Radio.Group type="button" size="small" value={filter} onChange={(v) => setFilter(v)}>
            <Radio value="all">全部 ({scan?.items.length || 0})</Radio>
            <Radio value="neg_gex">负 GEX 加速区</Radio>
            <Radio value="inverted">IV 期限倒挂</Radio>
            <Radio value="uoa">高异动 UOA</Radio>
          </Radio.Group>
          <Text className="cm-muted" style={{ fontSize: 12 }}>
            数据源：CBOE 延迟 15 分钟全链{dataAsOf ? ` · 数据截至美东 ${dataAsOf.replace("T", " ").slice(0, 16)}` : ""}（休市时每小时扫一次）
          </Text>
        </div>
        <Table
          size="small"
          rowKey="symbol"
          columns={scanCols as any}
          data={filteredItems}
          pagination={false}
          scroll={{ x: "max-content" }}
          rowClassName={(record: USTickerSummary) => (record.symbol === selectedSym ? "cm-row--selected" : "")}
          onRow={(record: USTickerSummary) => ({
            onClick: () => setSelectedSym(record.symbol),
            style: { cursor: "pointer" },
          })}
        />
      </div>

      {detailError && (
        <div className="cm-card" style={{ padding: 12, color: "var(--cm-danger)" }}>
          {detailError}
        </div>
      )}

      <Spin loading={detailLoading} style={{ display: "block" }}>
        {detail && (
          <div className="cm-page">
            <div className="cm-card" style={{ padding: 14, display: "flex", flexWrap: "wrap", gap: 14, alignItems: "center" }}>
              <Title heading={5} style={{ margin: 0 }}>
                {detail.symbol} 深度雷达 · ${fmtNum(detail.spot_price, 2)}
              </Title>
              <Tag color={detail.gex_regime === "negative" ? "red" : "green"}>
                Net GEX {fmtUsdCompact(detail.total_net_gex)} ({detail.gex_regime === "negative" ? "负Gamma加速" : "正Gamma稳盘"})
              </Tag>
              <span>Gamma Flip: <b>{detail.gamma_flip ? `$${fmtNum(detail.gamma_flip, 2)}` : "—"}</b></span>
              <span>Put Wall: <b style={{ color: "var(--cm-danger)" }}>{fmtPrice(detail.put_wall, 1)}</b></span>
              <span>Call Wall: <b style={{ color: "var(--cm-success)" }}>{fmtPrice(detail.call_wall, 1)}</b></span>
              <span>
                Max Pain ({(detail.max_pain_expiry || "").slice(5) || "—"}): <b>{fmtPrice(detail.max_pain, 1)}</b>
                {maxPainDist != null && (
                  <span className="cm-muted">
                    {" "}（距现价 {maxPainDist > 0 ? "+" : ""}{fmtNum(maxPainDist, 0)}%{Math.abs(maxPainDist) > 15 ? "，太远，参考意义弱" : ""}）
                  </span>
                )}
              </span>
              <Button size="mini" style={{ marginLeft: "auto" }} onClick={() => loadDetail(detail.symbol, true)}>
                刷新 {detail.symbol}
              </Button>
            </div>

            {ivRvRows.length > 0 && (
              <div className="cm-card" style={{ padding: 14, display: "flex", flexWrap: "wrap", gap: 18, alignItems: "center" }}>
                <Text bold>期权贵不贵（隐含波动率 ÷ 实际波动率）</Text>
                {ivRvRows.map((row) => {
                  const ratio = row.rv > 0 ? row.iv / row.rv : 0;
                  return (
                    <span key={row.label}>
                      {row.label}: <b>{fmtNum(row.iv, 1)}%</b> / <b>{fmtNum(row.rv, 1)}%</b>{" "}
                      <b style={{ color: ratio >= 1.25 ? "var(--cm-warning)" : ratio <= 0.8 ? "var(--cm-success)" : undefined }}>
                        {ratio >= 1.25 ? `期权贵（${fmtNum(ratio, 2)} 倍）` : ratio <= 0.8 ? `期权便宜（${fmtNum(ratio, 2)} 倍）` : `接近（${fmtNum(ratio, 2)} 倍）`}
                      </b>
                    </span>
                  );
                })}
                <Text className="cm-muted" style={{ fontSize: 12 }}>
                  比值 ≥1.25 = 市场预期的波动明显大于最近实际走出来的，买方吃亏；≤0.8 反过来。
                </Text>
              </div>
            )}

            <div className="cm-grid2">
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  {detail.symbol} Gamma Profile（Y 轴=行权价 · 右绿护盘 / 左红加速）
                </Title>
                <EChart option={gexOption} height={360} />
              </div>
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  {detail.symbol} IV 期限结构（近 {fmtNum(detail.front_iv, 1)}% / 远 {fmtNum(detail.back_iv, 1)}%）
                </Title>
                <EChart option={termOption} height={360} />
              </div>
            </div>

            {moveRows.length > 0 && (
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 4px" }}>
                  {detail.symbol} 各到期日预期波动范围（按 ATM IV 估算的 ±1σ）
                </Title>
                <Text className="cm-muted" style={{ fontSize: 12, display: "block", marginBottom: 8 }}>
                  市场定价大约 68% 的概率在到期时落在这个区间内（近似值，未考虑 Skew 和财报跳空）。
                </Text>
                <Table
                  size="small"
                  rowKey="expiry"
                  pagination={{ pageSize: 8 }}
                  data={moveRows}
                  scroll={{ x: "max-content" }}
                  columns={[
                    { title: "到期日", dataIndex: "expiry" },
                    { title: "剩余天数", render: (_: any, r: TermPoint) => fmtNum(r.dte, 1) },
                    { title: "ATM IV", render: (_: any, r: TermPoint) => `${fmtNum(r.atm_iv, 1)}%` },
                    { title: "±1σ", render: (_: any, r: TermPoint) => `±${fmtNum(r.move_pct, 1)}%` },
                    {
                      title: "区间",
                      render: (_: any, r: TermPoint) => (
                        <span className="cm-number--mono">
                          ${fmtNum(detail.spot_price * (1 - r.move_pct / 100), 2)} ~ ${fmtNum(detail.spot_price * (1 + r.move_pct / 100), 2)}
                        </span>
                      ),
                    },
                  ]}
                />
              </div>
            )}

            <div className="cm-card" style={{ padding: 14 }}>
              <Title heading={6} style={{ margin: "0 0 4px" }}>
                {detail.symbol} 异动期权合约榜（UOA：Vol/OI 爆发 + 高权利金）
              </Title>
              <Text className="cm-muted" style={{ fontSize: 12, display: "block", marginBottom: 8 }}>
                只看 |Δ| 0.15–0.70、剩余 ≥3 天的合约（排除深度实值的替代持股/分红单和彩票单）。方向按最后一笔成交在买卖价里的位置推断，仅供参考。
              </Text>
              <Table
                size="small"
                rowKey="option"
                columns={uoaCols as any}
                data={detail.uoa_contracts || []}
                pagination={{ pageSize: 10 }}
                scroll={{ x: "max-content" }}
              />
            </div>
          </div>
        )}
      </Spin>

      <Modal
        title="编辑美股期权观察池（最多 30 个）"
        visible={editModal}
        confirmLoading={savingWatchlist}
        onOk={saveWatchlist}
        onCancel={() => setEditModal(false)}
        okText="保存并扫描"
        cancelText="取消"
      >
        <Text className="cm-muted" style={{ display: "block", marginBottom: 8, fontSize: 12 }}>
          用逗号或空格分隔美股/ETF 代码，例如：SPY, QQQ, IBIT, NVDA, TSLA, COIN, MSTR, PLTR
        </Text>
        <Input.TextArea rows={4} value={watchlistText} onChange={setWatchlistText} />
      </Modal>
    </div>
  );
}
