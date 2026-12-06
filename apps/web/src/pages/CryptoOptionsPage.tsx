import { useEffect, useMemo, useRef, useState } from "react";
import { Button, Radio, Space, Spin, Table, Tag, Typography } from "@arco-design/web-react";
import type * as echarts from "echarts";
import EChart from "../components/EChart";
import { API_BASE, fetchJson, fmtNum, fmtPrice, fmtUsdCompact, fmtUsdUnsigned, isAbortError } from "../utils/http";

const { Title, Text } = Typography;

type StrikeGEX = {
  strike: number;
  call_gex: number;
  put_gex: number;
  net_gex: number;
  call_oi: number;
  put_oi: number;
};

type TermPoint = {
  expiry: string;
  dte: number;
  atm_iv: number;
  skew_25: number;
  move_pct: number;
  call_oi: number;
  put_oi: number;
};

type BlockTrade = {
  timestamp_ms: number;
  instrument: string;
  expiry: string;
  strike: number;
  type: "C" | "P";
  direction: "buy" | "sell";
  amount: number;
  price_coin: number;
  premium_usd: number;
  iv: number;
  index_price: number;
  is_block: boolean;
};

type BlockStructure = {
  block_id: string;
  timestamp_ms: number;
  label: string;
  legs: string[];
  premium_usd: number;
  net_delta_coin: number;
  net_gamma_coin: number;
  net_theta_usd: number;
  net_vega_usd: number;
  hedged: boolean;
};

type BlockFlow = {
  window_hours: number;
  block_count: number;
  hedged_count: number;
  net_delta_coin: number;
  net_delta_usd: number;
  net_gamma_coin: number;
  net_theta_usd: number;
  net_vega_usd: number;
  bias: "bullish" | "bearish" | "neutral" | "insufficient";
  vol_bias: "long_vol" | "short_vol" | "neutral" | "insufficient";
  top_share: number;
  buy_call_prem_usd: number;
  sell_call_prem_usd: number;
  buy_put_prem_usd: number;
  sell_put_prem_usd: number;
  structures: BlockStructure[];
};

const signedNum = (v: number, digits = 1) => `${v > 0 ? "+" : ""}${fmtNum(v, digits)}`;

const BIAS_TAG: Record<BlockFlow["bias"], { text: string; color: string }> = {
  bullish: { text: "偏多", color: "green" },
  bearish: { text: "偏空", color: "red" },
  neutral: { text: "中性", color: "gray" },
  insufficient: { text: "样本不足", color: "gray" },
};

const VOL_TAG: Record<BlockFlow["vol_bias"], { text: string; color: string }> = {
  long_vol: { text: "买波动", color: "orange" },
  short_vol: { text: "卖波动", color: "arcoblue" },
  neutral: { text: "中性", color: "gray" },
  insufficient: { text: "样本不足", color: "gray" },
};

type CryptoRadar = {
  currency: string;
  updated_ts: number;
  spot_price: number;
  total_net_gex: number;
  gex_regime: "positive" | "negative";
  gamma_flip: number | null;
  put_wall: number;
  call_wall: number;
  max_pain: number;
  max_pain_expiry: string;
  total_call_oi: number;
  total_put_oi: number;
  put_call_oi_ratio: number;
  strike_gex: StrikeGEX[];
  dvol_current: number;
  dvol_percentile_90: number;
  dvol_min_90: number;
  dvol_max_90: number;
  dvol_cheap: boolean;
  dvol_series: Array<{ ts: number; value: number }>;
  rv_7d: number;
  rv_30d: number;
  squeeze_4h?: {
    symbol: string;
    last_close_time: number;
    close_price: number;
    bbw_percent: number;
    squeeze_ratio: number;
    is_squeeze: boolean;
    squeeze_bars: number;
    level: "normal" | "L1" | "L2";
    fire: "none" | "up" | "down";
    fire_ago_bars: number;
    bb_top: number;
    bb_mid: number;
    bb_bot: number;
    is_choke_bbw: boolean;
    error?: string;
  };
  sweet_spot: boolean;
  term_structure: TermPoint[];
  front_iv: number;
  back_iv: number;
  term_inverted: boolean;
  skew_25_front: number;
  skew_25_back: number;
  large_trades: BlockTrade[];
  block_flow: BlockFlow | null;
  signals: string[];
};

export default function CryptoOptionsPage() {
  const [currency, setCurrency] = useState<"BTC" | "ETH">("BTC");
  const [data, setData] = useState<CryptoRadar | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const abortRef = useRef<AbortController | null>(null);

  const load = async (cur = currency, force = false) => {
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    setLoading(true);
    try {
      const json = await fetchJson<CryptoRadar>(
        `${API_BASE}/api/options/crypto/${cur}${force ? "?refresh=1" : ""}`,
        { signal: ctrl.signal }
      );
      setData(json);
      setError("");
    } catch (e: any) {
      if (!isAbortError(e)) {
        setError(e?.message || "加载失败");
      }
    } finally {
      if (abortRef.current === ctrl) setLoading(false);
    }
  };

  useEffect(() => {
    load(currency, false);
    return () => abortRef.current?.abort();
  }, [currency]);

  const gexChartOption = useMemo<echarts.EChartsOption>(() => {
    const items = data?.strike_gex || [];
    const spot = data?.spot_price || 0;
    const labels = items.map((i) => `$${(i.strike / 1000).toFixed(i.strike % 1000 === 0 ? 0 : 1)}k`);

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
          formatter: `现价 $${(spot / 1000).toFixed(1)}k`,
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
    if (data?.gamma_flip && items.length > 0 && data.gamma_flip >= items[0].strike && data.gamma_flip <= items[items.length - 1].strike) {
      const flipIdx = nearestIdx(data.gamma_flip);
      if (flipIdx >= 0 && flipIdx !== spotIdx) {
        markLines.push({
          yAxis: labels[flipIdx],
          lineStyle: { color: "#a78bfa", type: "dotted", width: 1.6 },
          label: {
            formatter: `Flip $${(data.gamma_flip / 1000).toFixed(1)}k`,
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
          return `行权价 $${row.strike.toLocaleString()}<br/>Net GEX: <b>${fmtUsdCompact(row.net_gex)}</b><br/>Call GEX: ${fmtUsdCompact(row.call_gex)} (OI ${fmtNum(row.call_oi, 0)})<br/>Put GEX: ${fmtUsdCompact(row.put_gex)} (OI ${fmtNum(row.put_oi, 0)})`;
        },
      },
      grid: { left: 60, right: 36, top: 20, bottom: 28 },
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
          barMaxWidth: 14,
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
  }, [data]);

  const termChartOption = useMemo<echarts.EChartsOption>(() => {
    const items = data?.term_structure || [];
    return {
      backgroundColor: "transparent",
      tooltip: { trigger: "axis" },
      legend: { data: ["ATM IV (%)", "25D Skew (Put-Call)"], textStyle: { color: "#9aa6b2" }, top: 0 },
      grid: { left: 46, right: 46, top: 34, bottom: 30 },
      xAxis: {
        type: "category",
        data: items.map((i) => `${(i.expiry || "").slice(5)} (${Math.round(i.dte)}d)`),
        axisLabel: { color: "#9aa6b2", fontSize: 11 },
      },
      yAxis: [
        {
          type: "value",
          name: "IV%",
          nameTextStyle: { color: "#9aa6b2" },
          axisLabel: { color: "#9aa6b2", fontSize: 11 },
          splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
        },
        {
          type: "value",
          name: "Skew",
          nameTextStyle: { color: "#9aa6b2" },
          axisLabel: { color: "#9aa6b2", fontSize: 11 },
          splitLine: { show: false },
        },
      ],
      series: [
        {
          name: "ATM IV (%)",
          type: "line",
          smooth: true,
          data: items.map((i) => i.atm_iv),
          lineStyle: { width: 2.5, color: data?.term_inverted ? "#fb7185" : "#60a5fa" },
          itemStyle: { color: data?.term_inverted ? "#fb7185" : "#60a5fa" },
        },
        {
          name: "25D Skew (Put-Call)",
          type: "bar",
          yAxisIndex: 1,
          barMaxWidth: 16,
          itemStyle: { color: "rgba(251,113,133,0.55)" },
          data: items.map((i) => ({
            value: i.skew_25,
            itemStyle: { color: i.skew_25 >= 0 ? "rgba(251,113,133,0.5)" : "rgba(52,211,153,0.5)" },
          })),
        },
      ],
    };
  }, [data]);

  const dvolChartOption = useMemo<echarts.EChartsOption>(() => {
    const pts = data?.dvol_series || [];
    return {
      backgroundColor: "transparent",
      tooltip: { trigger: "axis" },
      grid: { left: 40, right: 16, top: 18, bottom: 26 },
      xAxis: {
        type: "category",
        data: pts.map((p) => {
          const d = new Date(p.ts * 1000);
          return `${d.getMonth() + 1}/${d.getDate()}`;
        }),
        axisLabel: { color: "#9aa6b2", fontSize: 10 },
      },
      yAxis: {
        type: "value",
        scale: true,
        axisLabel: { color: "#9aa6b2", fontSize: 11 },
        splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
      },
      series: [
        {
          type: "line",
          showSymbol: false,
          smooth: true,
          data: pts.map((p) => p.value),
          lineStyle: { width: 2, color: "#fbbf24" },
          areaStyle: { color: "rgba(251,191,36,0.12)" },
        },
      ],
    };
  }, [data]);

  const tradeCols = [
    {
      title: "时间",
      width: 58,
      render: (_: any, r: BlockTrade) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>
          {new Date(r.timestamp_ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false })}
        </span>
      ),
    },
    {
      title: "合约",
      render: (_: any, r: BlockTrade) => (
        <Space size={4} style={{ whiteSpace: "nowrap" }}>
          <span className="cm-number--mono" style={{ fontWeight: 600, fontSize: 12 }}>{r.instrument}</span>
          {r.is_block && <Tag size="small" color="purple">大宗</Tag>}
        </Space>
      ),
    },
    {
      title: "方向",
      width: 72,
      render: (_: any, r: BlockTrade) => (
        <Tag size="small" color={r.direction === "buy" ? (r.type === "C" ? "green" : "red") : "gray"}>
          {r.direction === "buy" ? "买" : "卖"} {r.type === "C" ? "Call" : "Put"}
        </Tag>
      ),
    },
    {
      title: "权利金",
      width: 82,
      render: (_: any, r: BlockTrade) => (
        <span
          className="cm-number--mono"
          style={{ fontWeight: 700, whiteSpace: "nowrap", color: r.premium_usd >= 100000 ? "var(--cm-warning)" : "var(--cm-primary)" }}
        >
          {fmtUsdUnsigned(r.premium_usd)}
        </span>
      ),
    },
    {
      title: "张数",
      width: 58,
      render: (_: any, r: BlockTrade) => <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>{fmtNum(r.amount, 1)}</span>,
    },
    {
      title: "IV",
      width: 62,
      render: (_: any, r: BlockTrade) => <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>{fmtNum(r.iv, 0)}%</span>,
    },
  ];

  const structCols = [
    {
      title: "时间",
      width: 58,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>
          {new Date(r.timestamp_ms).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", hour12: false })}
        </span>
      ),
    },
    {
      title: "结构",
      render: (_: any, r: BlockStructure) => (
        <Tag size="small" color={r.hedged ? "gray" : r.net_delta_coin > 0 ? "green" : r.net_delta_coin < 0 ? "red" : "gray"}>
          {r.label}
        </Tag>
      ),
    },
    {
      title: "腿",
      render: (_: any, r: BlockStructure) => (
        <div className="cm-number--mono" style={{ fontSize: 12, whiteSpace: "nowrap" }}>
          {r.legs.map((l, i) => (
            <div key={i}>{l}</div>
          ))}
        </div>
      ),
    },
    {
      title: "成交额",
      width: 82,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ fontWeight: 700, whiteSpace: "nowrap" }}>{fmtUsdUnsigned(r.premium_usd)}</span>
      ),
    },
    {
      title: "Delta",
      width: 72,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>
          {r.hedged ? "—" : signedNum(r.net_delta_coin)}
        </span>
      ),
    },
    {
      title: "Gamma",
      width: 72,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>{signedNum(r.net_gamma_coin, 2)}</span>
      ),
    },
    {
      title: "Theta",
      width: 80,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>{fmtUsdCompact(r.net_theta_usd)}</span>
      ),
    },
    {
      title: "Vega",
      width: 80,
      render: (_: any, r: BlockStructure) => (
        <span className="cm-number--mono" style={{ whiteSpace: "nowrap", fontSize: 12 }}>{fmtUsdCompact(r.net_vega_usd)}</span>
      ),
    },
  ];

  const sq = data?.squeeze_4h;
  const maxPainDist = data && data.max_pain > 0 && data.spot_price > 0 ? (data.max_pain / data.spot_price - 1) * 100 : null;
  const ivRvRows =
    data && data.rv_30d > 0 && data.rv_7d > 0
      ? [
          { label: "近端 IV vs 近 7 天实际", iv: data.front_iv, rv: data.rv_7d },
          { label: "DVOL vs 近 30 天实际", iv: data.dvol_current, rv: data.rv_30d },
        ]
      : [];
  const moveRows = (data?.term_structure || []).filter((t) => t.dte >= 0.5 && t.dte <= 120 && t.move_pct > 0);
  const flow = data?.block_flow;
  const termSpread = (data?.front_iv ?? 0) - (data?.back_iv ?? 0);

  return (
    <div className="cm-page">
      <div className="cm-sectionHeader">
        <div>
          <Title heading={5} style={{ margin: 0 }}>
            加密期权大变盘雷达（Deribit Black-76 + Binance 4H V79）
          </Title>
          <Text className="cm-muted" style={{ fontSize: 12 }}>
            四维监控：① GEX & Gamma Flip 护盘/助跌区 ② DVOL 低分位 + 4H 挤压实体破轨 ③ IV 期限倒挂 ④ 25D Skew & 大宗扫单
          </Text>
        </div>
        <Space>
          <Radio.Group type="button" size="small" value={currency} onChange={(v) => setCurrency(v)}>
            <Radio value="BTC">BTC</Radio>
            <Radio value="ETH">ETH</Radio>
          </Radio.Group>
          <Button size="small" type="primary" loading={loading} onClick={() => load(currency, true)}>
            立即刷新
          </Button>
        </Space>
      </div>

      {error && <div className="cm-card" style={{ padding: 12, color: "var(--cm-danger)" }}>加载失败：{error}</div>}

      <Spin loading={loading && !data} style={{ display: "block" }}>
        {data && (
          <>
            <div className="cm-card" style={{ padding: 12, display: "flex", flexWrap: "wrap", gap: 8, alignItems: "center" }}>
              <Text bold style={{ fontSize: 15 }}>
                {data.currency} {fmtPrice(data.spot_price)}
              </Text>
              {data.sweet_spot && <Tag color="gold">⭐ 买方波动率甜点（低 DVOL + 4H 挤压/破轨）</Tag>}
              {(data.signals || []).map((s, i) => (
                <Tag
                  key={i}
                  color={
                    s.includes("负 GEX") || s.includes("倒挂") || s.includes("向下")
                      ? "red"
                      : s.includes("甜点") || s.includes("向上") || s.includes("正 GEX")
                      ? "green"
                      : "orange"
                  }
                >
                  {s}
                </Tag>
              ))}
              <Text className="cm-muted" style={{ marginLeft: "auto", fontSize: 12 }}>
                更新于 {data.updated_ts ? new Date(data.updated_ts * 1000).toLocaleTimeString() : "—"}
              </Text>
            </div>

            <div className="cm-kpiGrid4">
              <div className="cm-card cm-kpiCard">
                <div className="cm-muted" style={{ fontSize: 12 }}>① 做市商 GEX / Gamma Flip</div>
                <div style={{ fontSize: 22, fontWeight: 700, color: data.gex_regime === "negative" ? "var(--cm-danger)" : "var(--cm-success)" }}>
                  {fmtUsdCompact(data.total_net_gex)} / 1%
                </div>
                <div className="cm-kpiMeta">
                  <span>Gamma Flip: <b>{fmtPrice(data.gamma_flip)}</b></span>
                  <span>Put Wall: <b style={{ color: "var(--cm-danger)" }}>{fmtPrice(data.put_wall)}</b></span>
                  <span>Call Wall: <b style={{ color: "var(--cm-success)" }}>{fmtPrice(data.call_wall)}</b></span>
                  <span>
                    Max Pain ({(data.max_pain_expiry || "").slice(5) || "—"}): <b>{fmtPrice(data.max_pain)}</b>
                    {maxPainDist != null && (
                      <span className="cm-muted">
                        {" "}（距现价 {maxPainDist > 0 ? "+" : ""}{fmtNum(maxPainDist, 0)}%{Math.abs(maxPainDist) > 15 ? "，太远，参考意义弱" : ""}）
                      </span>
                    )}
                  </span>
                </div>
              </div>

              <div className="cm-card cm-kpiCard">
                <div className="cm-muted" style={{ fontSize: 12 }}>② DVOL + 4H 挤压破轨（V79）</div>
                <div style={{ display: "flex", alignItems: "baseline", gap: 10 }}>
                  <span style={{ fontSize: 22, fontWeight: 700, color: data.dvol_cheap ? "var(--cm-success)" : "var(--cm-warning)" }}>
                    DVOL {fmtNum(data.dvol_current, 1)}
                  </span>
                  <Tag size="small" color={data.dvol_cheap ? "green" : "orange"}>
                    90日 {fmtNum(data.dvol_percentile_90, 0)}% 分位
                  </Tag>
                </div>
                <div className="cm-kpiMeta">
                  <span>
                    4H 状态:{" "}
                    <b>
                      {sq?.error
                        ? `数据不可用（${sq.error}）`
                        : sq?.fire === "up"
                        ? "🔥 实体向上破轨"
                        : sq?.fire === "down"
                        ? "🔥 实体向下破轨"
                        : sq?.level === "L2"
                        ? `🟠 L2 极压 (${sq.squeeze_bars}根)`
                        : sq?.level === "L1"
                        ? `⚪ L1 蓄力 (${sq.squeeze_bars}根)`
                        : "常态"}
                    </b>
                  </span>
                  <span>
                    4H BBW%:{" "}
                    <b style={{ color: sq?.is_choke_bbw ? "var(--cm-warning)" : undefined }}>
                      {fmtNum(sq?.bbw_percent, 2)}% {sq?.is_choke_bbw ? "(≤1.8%窒息)" : ""}
                    </b>
                  </span>
                  <span>BB/KC 比值: <b>{fmtNum(sq?.squeeze_ratio, 2)}</b></span>
                  {ivRvRows.map((row) => {
                    const gap = row.iv - row.rv;
                    return (
                      <span key={row.label}>
                        {row.label}: <b>{fmtNum(row.iv, 1)}%</b> / <b>{fmtNum(row.rv, 1)}%</b>{" "}
                        <b style={{ color: gap > 5 ? "var(--cm-warning)" : gap < -5 ? "var(--cm-success)" : undefined }}>
                          {gap > 5 ? `期权贵 ${fmtNum(gap, 0)} 点` : gap < -5 ? `期权便宜 ${fmtNum(-gap, 0)} 点` : "接近"}
                        </b>
                      </span>
                    );
                  })}
                </div>
              </div>

              <div className="cm-card cm-kpiCard">
                <div className="cm-muted" style={{ fontSize: 12 }}>③ IV 期限结构（近端 vs 远端）</div>
                <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                  <span style={{ fontSize: 22, fontWeight: 700, color: data.term_inverted ? "var(--cm-danger)" : "var(--cm-primary)" }}>
                    {fmtNum(data.front_iv, 1)}% / {fmtNum(data.back_iv, 1)}%
                  </span>
                  <Tag size="small" color={data.term_inverted ? "red" : "green"}>
                    {data.term_inverted ? "⚠️ 倒挂" : "正常升水"}
                  </Tag>
                </div>
                <div className="cm-kpiMeta">
                  <span>期限价差: <b>{(termSpread >= 0 ? "+" : "") + fmtNum(termSpread, 1)}%</b></span>
                  <span>Put/Call OI 比: <b>{fmtNum(data.put_call_oi_ratio, 2)}</b></span>
                  <span className="cm-muted">
                    {data.term_inverted ? "门票已贵：优先垂直价差或卖方，勿无脑裸买" : "无事件溢价倒挂"}
                  </span>
                </div>
              </div>

              <div className="cm-card cm-kpiCard">
                <div className="cm-muted" style={{ fontSize: 12 }}>④ 25D Skew（Put − Call IV）</div>
                <div style={{ fontSize: 22, fontWeight: 700, color: data.skew_25_front > 5 ? "var(--cm-danger)" : data.skew_25_front < -3 ? "var(--cm-success)" : "var(--cm-text)" }}>
                  {(data.skew_25_front ?? 0) >= 0 ? "+" : ""}{fmtNum(data.skew_25_front, 1)}%
                </div>
                <div className="cm-kpiMeta">
                  <span>远端 30D Skew: <b>{(data.skew_25_back ?? 0) >= 0 ? "+" : ""}{fmtNum(data.skew_25_back, 1)}%</b></span>
                  <span>总 OI: <b>{Math.round(data.total_call_oi || 0).toLocaleString()} C / {Math.round(data.total_put_oi || 0).toLocaleString()} P</b></span>
                  <span className="cm-muted">正值=Put更贵(避险/吃Skew做Bear Put价差划算)</span>
                </div>
              </div>
            </div>

            <div className="cm-grid2">
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  Gamma Profile（Y 轴=行权价 · 右绿=正Gamma护盘 / 左红=负Gamma加速）
                </Title>
                <EChart option={gexChartOption} height={380} />
              </div>

              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  IV 期限结构 & 25D Skew 曲线
                </Title>
                <EChart option={termChartOption} height={380} />
              </div>
            </div>

            {moveRows.length > 0 && (
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 4px" }}>
                  各到期日预期波动范围（按 ATM IV 估算的 ±1σ）
                </Title>
                <Text className="cm-muted" style={{ fontSize: 12, display: "block", marginBottom: 8 }}>
                  市场定价大约 68% 的概率在到期时落在这个区间内（近似值，未考虑 Skew）。选行权价时可以看看自己的价差在区间里面还是外面。
                </Text>
                <Table
                  size="small"
                  rowKey="expiry"
                  pagination={false}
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
                          ${Math.round(data.spot_price * (1 - r.move_pct / 100)).toLocaleString("en-US")} ~ $
                          {Math.round(data.spot_price * (1 + r.move_pct / 100)).toLocaleString("en-US")}
                        </span>
                      ),
                    },
                  ]}
                />
              </div>
            )}

            {flow && (
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  大宗在押什么方向（Deribit 近 {flow.window_hours}h 大宗）
                </Title>
                <div style={{ display: "flex", flexWrap: "wrap", gap: 16, alignItems: "baseline", marginBottom: 8 }}>
                  <span>
                    方向 <Tag color={BIAS_TAG[flow.bias].color}>{BIAS_TAG[flow.bias].text}</Tag>
                  </span>
                  <span>
                    波动 <Tag color={VOL_TAG[flow.vol_bias].color}>{VOL_TAG[flow.vol_bias].text}</Tag>
                  </span>
                  <span className="cm-number--mono" style={{ fontSize: 12 }}>
                    买 Call {fmtUsdUnsigned(flow.buy_call_prem_usd)} · 卖 Call {fmtUsdUnsigned(flow.sell_call_prem_usd)} · 买 Put{" "}
                    {fmtUsdUnsigned(flow.buy_put_prem_usd)} · 卖 Put {fmtUsdUnsigned(flow.sell_put_prem_usd)}
                  </span>
                </div>
                <div className="cm-kpiGrid4" style={{ marginBottom: 8 }}>
                  {[
                    {
                      name: "净 Delta",
                      value: `${signedNum(flow.net_delta_coin)} ${data.currency}`,
                      sub: `≈${fmtUsdCompact(flow.net_delta_usd)}，正 = 押涨，负 = 押跌`,
                    },
                    {
                      name: "净 Gamma",
                      value: `${signedNum(flow.net_gamma_coin, 2)} ${data.currency} / 1%`,
                      sub: "价格每动 1%，Delta 变多少；正 = 盼大行情",
                    },
                    {
                      name: "净 Theta",
                      value: `${fmtUsdCompact(flow.net_theta_usd)} / 天`,
                      sub: "每过一天赚/亏的时间价值；负 = 在付租金",
                    },
                    {
                      name: "净 Vega",
                      value: `${fmtUsdCompact(flow.net_vega_usd)} / 1 vol`,
                      sub: "IV 每涨 1 点赚/亏多少；正 = 押波动变大",
                    },
                  ].map((g) => (
                    <div key={g.name} className="cm-card" style={{ padding: "8px 10px" }}>
                      <div className="cm-muted" style={{ fontSize: 12 }}>{g.name}</div>
                      <div className="cm-number--mono" style={{ fontSize: 16, fontWeight: 700 }}>{g.value}</div>
                      <div className="cm-muted" style={{ fontSize: 11 }}>{g.sub}</div>
                    </div>
                  ))}
                </div>
                <Text className="cm-muted" style={{ fontSize: 12, display: "block", marginBottom: 8 }}>
                  方向按 {flow.block_count} 笔大宗判断（另有 {flow.hedged_count} 笔带永续对冲，只算进波动和权利金），最大一笔占{" "}
                  <b style={{ color: flow.top_share > 0.5 ? "var(--cm-warning)" : undefined }}>
                    {fmtNum(flow.top_share * 100, 0)}%{flow.top_share > 0.5 ? "（结论主要由这一笔决定）" : ""}
                  </b>{" "}
                  的 Delta。希腊字母按成交那一刻的价格和 IV 计算，带永续对冲的只缺 Delta（永续没有 Gamma/Theta/Vega）。
                  买/卖按发起方推断（实测约 8 成大宗的成交价印证这一点，Deribit 未明确说明），看不出是开仓还是平仓（卖 Call 也可能是多头止盈），只作参考，未经回测。
                </Text>
                <Table
                  size="small"
                  rowKey="block_id"
                  columns={structCols as any}
                  data={flow.structures || []}
                  pagination={false}
                  scroll={{ x: "max-content" }}
                />
              </div>
            )}

            <div className="cm-grid2">
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  近 90 日 DVOL 波动率指数（区间 {fmtNum(data.dvol_min_90, 1)} ~ {fmtNum(data.dvol_max_90, 1)}）
                </Title>
                <EChart option={dvolChartOption} height={260} />
              </div>

              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  近期大宗 & 大额期权成交（Deribit）
                </Title>
                <Table
                  size="small"
                  rowKey={(r: BlockTrade, idx?: number) => `${r.timestamp_ms}-${r.instrument}-${idx}`}
                  columns={tradeCols as any}
                  data={data.large_trades || []}
                  pagination={{ pageSize: 6, simple: true }}
                  scroll={{ x: "max-content" }}
                />
              </div>
            </div>
          </>
        )}
      </Spin>
    </div>
  );
}
