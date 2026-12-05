import { useEffect, useState } from "react";
import { NavLink, Outlet } from "react-router-dom";
import { Button, Space, Switch, Typography } from "@arco-design/web-react";
import coinmarkLogo from "./assets/coinmark.svg";
import AlertDrawer from "./components/AlertDrawer";

type ThemeMode = "light" | "dark";

const API_BASE = (import.meta as any).env?.VITE_API_BASE || "";

function getInitialTheme(): ThemeMode {
  const saved = localStorage.getItem("coinmark_theme");
  if (saved === "light" || saved === "dark") return saved;
  return "dark";
}

function applyTheme(theme: ThemeMode) {
  document.documentElement.dataset.theme = theme;
  if (theme === "dark") {
    document.body.setAttribute("arco-theme", "dark");
  } else {
    document.body.removeAttribute("arco-theme");
  }
}

export default function App() {
  const { Title, Text } = Typography;
  const [apiOk, setApiOk] = useState<boolean | null>(null);
  const [tgConfigured, setTgConfigured] = useState(false);
  const [theme, setTheme] = useState<ThemeMode>(() => getInitialTheme());
  const [alertOpen, setAlertOpen] = useState(false);

  useEffect(() => {
    applyTheme(theme);
    localStorage.setItem("coinmark_theme", theme);
  }, [theme]);

  useEffect(() => {
    const ping = async () => {
      try {
        const r = await fetch(`${API_BASE}/healthz`);
        setApiOk(r.ok);
        if (r.ok) {
          const j = await r.json();
          setTgConfigured(Boolean(j.tg_configured));
        }
      } catch {
        setApiOk(false);
      }
    };
    ping();
    const t = setInterval(ping, 20000);
    return () => clearInterval(t);
  }, []);

  return (
    <div className="cm-shell">
      <div className="cm-topbar">
        <div className="cm-topbarRow">
          <div className="cm-brand">
            <img className="cm-logo" src={coinmarkLogo} alt="" aria-hidden="true" />
            <div>
              <Title heading={4} style={{ margin: 0 }}>
                CoinMark
              </Title>
              <Text className="cm-muted" style={{ fontSize: 12 }}>
                个人交易工作台 · 交易所存量 · ETF资金流 · 加密 & 美股期权雷达
              </Text>
            </div>
          </div>

          <Space size="medium" className="cm-nav">
            <NavLink to="/" end className={({ isActive }) => `cm-navLink ${isActive ? "cm-navLink--active" : ""}`}>
              资金与存量
            </NavLink>
            <NavLink to="/crypto-options" className={({ isActive }) => `cm-navLink ${isActive ? "cm-navLink--active" : ""}`}>
              加密期权雷达
            </NavLink>
            <NavLink to="/us-options" className={({ isActive }) => `cm-navLink ${isActive ? "cm-navLink--active" : ""}`}>
              美股期权扫描
            </NavLink>
            <NavLink to="/positions" className={({ isActive }) => `cm-navLink ${isActive ? "cm-navLink--active" : ""}`}>
              期权组合追踪
            </NavLink>
          </Space>

          <Space className="cm-statusGroup">
            <span className="cm-pill" title="API 连通状态">
              <span className={`cm-dot ${apiOk === true ? "cm-dot--ok" : apiOk === false ? "cm-dot--bad" : ""}`} />
              <span className="cm-muted">API</span>
              <span className="cm-number--mono">{apiOk === null ? "检测中" : apiOk ? "在线" : "离线"}</span>
            </span>
            <Button size="small" type="outline" onClick={() => setAlertOpen(true)}>
              TG 推送{tgConfigured ? " ✓" : ""}
            </Button>
            <span className="cm-pill" title="夜间模式">
              <span className="cm-muted">暗色</span>
              <Switch size="small" checked={theme === "dark"} onChange={(v) => setTheme(v ? "dark" : "light")} />
            </span>
          </Space>
        </div>
      </div>

      <div className="cm-content">
        <Outlet />
      </div>

      <AlertDrawer visible={alertOpen} onClose={() => setAlertOpen(false)} />
    </div>
  );
}
