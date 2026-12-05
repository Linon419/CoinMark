import React from "react";
import ReactDOM from "react-dom/client";
import "@arco-design/web-react/dist/css/arco.css";
import App from "./App";
import "./styles/app.css";
import { BrowserRouter, Navigate, Route, Routes } from "react-router-dom";
import ReservesPage from "./pages/ReservesPage";
import CryptoOptionsPage from "./pages/CryptoOptionsPage";
import USOptionsPage from "./pages/USOptionsPage";
import PositionsPage from "./pages/PositionsPage";

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <BrowserRouter>
      <Routes>
        <Route path="/" element={<App />}>
          <Route index element={<ReservesPage />} />
          <Route path="crypto-options" element={<CryptoOptionsPage />} />
          <Route path="us-options" element={<USOptionsPage />} />
          <Route path="positions" element={<PositionsPage />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Route>
      </Routes>
    </BrowserRouter>
  </React.StrictMode>
);
