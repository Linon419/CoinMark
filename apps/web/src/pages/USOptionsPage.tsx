import { useEffect, useMemo, useRef, useState } from "react";
import { Button, Input, Message, Modal, Radio, Space, Spin, Table, Tag, Typography } from "@arco-design/web-react";
import type * as echarts from "echarts";
import EChart from "../components/EChart";
import { API_BASE, fetchJson, fmtNum, fmtPrice, fmtUsdCompact, isAbortError } from "../utils/http";

const { Title, Text } = Typography;

type USTickerSummary = {
  symbol: string;
  updated_ts: number;
  last_trade_time: string;
  spot_price: number;
  change_pct: number;
  iv30: number;
  iv30_change: number;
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
};

type USTickerDetail = USTickerSummary & {
  strike_gex: Array<{ strike: number; call_gex: number; put_gex: number; net_gex: number; call_oi: number; put_oi: number }>;
  term_structure: Array<{ expiry: string; dte: number; atm_iv: number; skew_25: number }>;
  uoa_contracts: USOptionContract[];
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
    if (filter === "uoa") return list.filter((x) => (x.top_uoa_prem_usd || 0) >= 500000 || (x.uoa_count || 0) >= 5);
    return list;
  }, [scan, filter]);

  const gexOption = useMemo<echarts.EChartsOption>(() => {
    const items = detail?.strike_gex || [];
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
      grid: { left: 56, right: 16, top: 20, bottom: 28 },
      xAxis: {
        type: "category",
        data: items.map((i) => `$${i.strike}`),
        axisLabel: { color: "#9aa6b2", fontSize: 10 },
      },
      yAxis: {
        type: "value",
        axisLabel: { color: "#9aa6b2", fontSize: 10, formatter: (v: number) => fmtUsdCompact(v) },
        splitLine: { lineStyle: { color: "rgba(148,163,184,0.12)" } },
      },
      series: [
        {
          type: "bar",
          data: items.map((i) => ({
            value: i.net_gex,
            itemStyle: {
              color: i.net_gex >= 0 ? "#34d399" : "#fb7185",
              borderRadius: i.net_gex >= 0 ? [3, 3, 0, 0] : [0, 0, 3, 3],
            },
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
      width: 90,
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
      width: 140,
      render: (_: any, r: USTickerSummary) =>
        r.spot_price > 0 ? (
          <span className="cm-number--mono">
            ${fmtNum(r.spot_price, 2)}{" "}
            <span style={{ color: (r.change_pct ?? 0) >= 0 ? "var(--cm-success)" : "var(--cm-danger)" }}>
              ({(r.change_pct ?? 0) >= 0 ? "+" : ""}{fmtNum(r.change_pct, 2)}%)
            </span>
          </span>
        ) : (
          <Text className="cm-muted">扫描中...</Text>
        ),
    },
    {
      title: "IV30",
      width: 85,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.iv30 || 0) - (b.iv30 || 0),
      render: (_: any, r: USTickerSummary) => (r.iv30 > 0 ? `${fmtNum(r.iv30, 1)}%` : "—"),
    },
    {
      title: "Net GEX",
      width: 115,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.total_net_gex || 0) - (b.total_net_gex || 0),
      render: (_: any, r: USTickerSummary) =>
        r.spot_price > 0 ? (
          <span style={{ fontWeight: 600, color: r.gex_regime === "negative" ? "var(--cm-danger)" : "var(--cm-success)" }}>
            {fmtUsdCompact(r.total_net_gex)}
          </span>
        ) : (
          "—"
        ),
    },
    {
      title: "Gamma Flip",
      width: 100,
      render: (_: any, r: USTickerSummary) => (r.gamma_flip ? `$${fmtNum(r.gamma_flip, 1)}` : "—"),
    },
    {
      title: "Put / Call Wall",
      width: 135,
      render: (_: any, r: USTickerSummary) =>
        r.put_wall || r.call_wall ? (
          <span className="cm-number--mono">
            <span style={{ color: "var(--cm-danger)" }}>{fmtPrice(r.put_wall, 1)}</span> /{" "}
            <span style={{ color: "var(--cm-success)" }}>{fmtPrice(r.call_wall, 1)}</span>
          </span>
        ) : (
          "—"
        ),
    },
    {
      title: "期限结构",
      width: 125,
      render: (_: any, r: USTickerSummary) =>
        r.front_iv > 0 ? (
          <Space size={4}>
            <span style={{ fontSize: 12 }}>{fmtNum(r.front_iv, 0)}/{fmtNum(r.back_iv, 0)}%</span>
            {r.term_inverted && <Tag size="small" color="red">倒挂</Tag>}
          </Space>
        ) : (
          "—"
        ),
    },
    {
      title: "25D Skew",
      width: 88,
      render: (_: any, r: USTickerSummary) =>
        r.spot_price > 0 ? `${(r.skew_25 ?? 0) >= 0 ? "+" : ""}${fmtNum(r.skew_25, 1)}%` : "—",
    },
    {
      title: "P/C 成交比",
      width: 90,
      render: (_: any, r: USTickerSummary) => (r.pc_vol_ratio > 0 ? fmtNum(r.pc_vol_ratio, 2) : "—"),
    },
    {
      title: "UOA 异动",
      width: 125,
      sorter: (a: USTickerSummary, b: USTickerSummary) => (a.top_uoa_prem_usd || 0) - (b.top_uoa_prem_usd || 0),
      render: (_: any, r: USTickerSummary) =>
        (r.uoa_count || 0) > 0 ? (
          <span style={{ color: (r.top_uoa_prem_usd || 0) >= 1e6 ? "var(--cm-warning)" : undefined, fontWeight: 600 }}>
            {r.uoa_count}笔 · {fmtUsdCompact(r.top_uoa_prem_usd)}
          </span>
        ) : (
          <Text className="cm-muted">0</Text>
        ),
    },
    {
      title: "雷达标签",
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
    { title: "IV", width: 70, render: (_: any, r: USOptionContract) => `${fmtNum(r.iv, 1)}%` },
    { title: "Delta", width: 70, render: (_: any, r: USOptionContract) => fmtNum(r.delta, 2) },
    {
      title: "预估权利金",
      width: 115,
      render: (_: any, r: USOptionContract) => (
        <span style={{ fontWeight: 700, color: (r.premium_usd || 0) >= 1e6 ? "var(--cm-warning)" : "var(--cm-primary)" }}>
          {fmtUsdCompact(r.premium_usd)}
        </span>
      ),
    },
  ];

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
          <Text className="cm-muted" style={{ fontSize: 12 }}>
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
            数据源：CBOE 延迟全链（含实时希腊字母，无需 API Key）
          </Text>
        </div>
        <Table
          size="small"
          rowKey="symbol"
          columns={scanCols as any}
          data={filteredItems}
          pagination={false}
          scroll={{ x: "max-content" }}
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
              <span>Max Pain ({(detail.max_pain_expiry || "").slice(5) || "—"}): <b>{fmtPrice(detail.max_pain, 1)}</b></span>
              <Button size="mini" style={{ marginLeft: "auto" }} onClick={() => loadDetail(detail.symbol, true)}>
                刷新 {detail.symbol}
              </Button>
            </div>

            <div className="cm-grid2">
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>{detail.symbol} 行权价 Net GEX 分布</Title>
                <EChart option={gexOption} height={250} />
              </div>
              <div className="cm-card" style={{ padding: 14 }}>
                <Title heading={6} style={{ margin: "0 0 8px" }}>
                  {detail.symbol} IV 期限结构（近 {fmtNum(detail.front_iv, 1)}% / 远 {fmtNum(detail.back_iv, 1)}%）
                </Title>
                <EChart option={termOption} height={250} />
              </div>
            </div>

            <div className="cm-card" style={{ padding: 14 }}>
              <Title heading={6} style={{ margin: "0 0 8px" }}>
                {detail.symbol} 异动期权合约榜（UOA：Vol/OI 爆发 + 高权利金）
              </Title>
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
