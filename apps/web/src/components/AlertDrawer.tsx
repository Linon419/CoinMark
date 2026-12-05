import { useEffect, useState } from "react";
import { Button, Divider, Drawer, InputNumber, Message, Space, Switch, Tag, Typography } from "@arco-design/web-react";
import { API_BASE, fetchJson } from "../utils/http";

const { Text, Title } = Typography;

type AlertPrefs = {
  enabled: boolean;
  reserves_enabled: boolean;
  crypto_options_enabled: boolean;
  us_options_enabled: boolean;
  positions_enabled: boolean;
  etf_enabled: boolean;
  us_uoa_min_premium_usd: number;
};

type AlertLog = {
  id: number;
  category: string;
  title: string;
  body: string;
  sent_ok: boolean;
  error_msg: string;
  created_ms: number;
};

export default function AlertDrawer({ visible, onClose }: { visible: boolean; onClose: () => void }) {
  const [prefs, setPrefs] = useState<AlertPrefs | null>(null);
  const [uoaDraft, setUoaDraft] = useState<number>(1000000);
  const [tgConfigured, setTgConfigured] = useState(false);
  const [logs, setLogs] = useState<AlertLog[]>([]);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);

  const load = async () => {
    try {
      const [d1, d2] = await Promise.all([
        fetchJson<{ prefs: AlertPrefs; tg_configured: boolean }>(`${API_BASE}/api/alerts/prefs`),
        fetchJson<{ items: AlertLog[] }>(`${API_BASE}/api/alerts/logs?limit=20`),
      ]);
      setPrefs(d1.prefs);
      setUoaDraft(d1.prefs?.us_uoa_min_premium_usd ?? 1000000);
      setTgConfigured(Boolean(d1.tg_configured));
      setLogs(d2.items || []);
    } catch (e: any) {
      Message.error(`加载推送配置失败：${e?.message || e}`);
    }
  };

  useEffect(() => {
    if (visible) load();
  }, [visible]);

  const save = async (next: AlertPrefs) => {
    const prev = prefs;
    setPrefs(next);
    setSaving(true);
    try {
      const res = await fetchJson<{ prefs: AlertPrefs }>(`${API_BASE}/api/alerts/prefs`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(next),
      });
      setPrefs(res.prefs);
      setUoaDraft(res.prefs.us_uoa_min_premium_usd);
      Message.success("推送配置已保存");
    } catch (e: any) {
      if (prev) setPrefs(prev);
      Message.error(`保存失败：${e?.message || e}`);
    } finally {
      setSaving(false);
    }
  };

  const commitUOADraft = () => {
    if (!prefs) return;
    if (uoaDraft > 0 && uoaDraft !== prefs.us_uoa_min_premium_usd) {
      save({ ...prefs, us_uoa_min_premium_usd: uoaDraft });
    }
  };

  const sendTest = async () => {
    setTesting(true);
    try {
      await fetchJson(`${API_BASE}/api/alerts/test`, { method: "POST" });
      Message.success("测试消息已发送到 Telegram");
      load();
    } catch (e: any) {
      Message.error(`发送失败：${e?.message || e}`);
    } finally {
      setTesting(false);
    }
  };

  return (
    <Drawer title="Telegram 推送设置" visible={visible} onCancel={onClose} footer={null} width={420}>
      <div style={{ display: "flex", flexDirection: "column", gap: 14 }}>
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
          <Space>
            <Text bold>Bot 状态：</Text>
            {tgConfigured ? <Tag color="green">已配置</Tag> : <Tag color="orange">未配置环境变量</Tag>}
          </Space>
          <Button size="small" type="outline" loading={testing} disabled={!tgConfigured} onClick={sendTest}>
            发送测试消息
          </Button>
        </div>
        {!tgConfigured && (
          <Text className="cm-muted" style={{ fontSize: 12 }}>
            请在环境变量设置 <code>TG_ENABLED=true</code>、<code>TG_NOTIFY_BOT_TOKEN</code> 和 <code>TG_NOTIFY_CHAT_ID</code>。
          </Text>
        )}

        {prefs && (
          <div className="cm-alertList">
            <div className="cm-alertRow">
              <div>
                <Text bold>总开关</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>关闭后暂停全部 Telegram 推送</div>
              </div>
              <Switch checked={prefs.enabled} loading={saving} onChange={(v) => save({ ...prefs, enabled: v })} />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>交易所存量异动</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>触发自定义 1H 阈值或 30 日 &gt;2.2σ 异动</div>
              </div>
              <Switch checked={prefs.reserves_enabled} disabled={saving} onChange={(v) => save({ ...prefs, reserves_enabled: v })} />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>美国现货 ETF 资金流</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>同步到新交易日大额 ETF 净流入/流出</div>
              </div>
              <Switch checked={prefs.etf_enabled} disabled={saving} onChange={(v) => save({ ...prefs, etf_enabled: v })} />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>加密期权雷达（BTC/ETH）</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>4H 挤压实体破轨点火、低 DVOL 甜点、IV 期限倒挂</div>
              </div>
              <Switch checked={prefs.crypto_options_enabled} disabled={saving} onChange={(v) => save({ ...prefs, crypto_options_enabled: v })} />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>美股期权大额异动（UOA）</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>观察池出现 Vol/OI 爆发且权利金达标的合约</div>
              </div>
              <Switch checked={prefs.us_options_enabled} disabled={saving} onChange={(v) => save({ ...prefs, us_options_enabled: v })} />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>美股 UOA 推送门槛 (USD)</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>失焦后保存，单合约权利金超此值触发推送</div>
              </div>
              <InputNumber
                size="small"
                style={{ width: 135 }}
                min={100000}
                step={250000}
                value={uoaDraft}
                onChange={(v) => typeof v === "number" && setUoaDraft(v)}
                onBlur={commitUOADraft}
                onKeyDown={(e: any) => {
                  if (e?.key === "Enter") commitUOADraft();
                }}
              />
            </div>

            <div className="cm-alertRow">
              <div>
                <Text>持仓组合到价提醒</Text>
                <div className="cm-muted" style={{ fontSize: 12 }}>期权组合净盈亏（PnL）触达止盈或止损线</div>
              </div>
              <Switch checked={prefs.positions_enabled} disabled={saving} onChange={(v) => save({ ...prefs, positions_enabled: v })} />
            </div>
          </div>
        )}

        <Divider style={{ margin: "6px 0" }} />
        <Title heading={6} style={{ margin: 0 }}>最近推送记录</Title>
        {logs.length === 0 ? (
          <Text className="cm-muted">暂无推送记录</Text>
        ) : (
          <div style={{ display: "flex", flexDirection: "column", gap: 8 }}>
            {logs.map((l) => (
              <div key={l.id} className="cm-card" style={{ padding: 10 }}>
                <div style={{ display: "flex", justifyContent: "space-between", gap: 8 }}>
                  <Text bold style={{ fontSize: 13 }}>{l.title}</Text>
                  <Tag size="small" color={l.sent_ok ? "green" : "red"}>{l.sent_ok ? "已发送" : "未发送"}</Tag>
                </div>
                <div className="cm-muted" style={{ fontSize: 12, whiteSpace: "pre-wrap", marginTop: 4 }}>{l.body}</div>
                <div className="cm-muted" style={{ fontSize: 11, marginTop: 4 }}>
                  {new Date(l.created_ms).toLocaleString()} {l.error_msg ? `· ${l.error_msg}` : ""}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>
    </Drawer>
  );
}
