package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"coinmark/api-go/internal/config"
	"coinmark/api-go/internal/handler"
	"coinmark/api-go/internal/migration"
	"coinmark/api-go/internal/repo/sqlite"
	"coinmark/api-go/internal/service"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Single lightweight SQLite store (zero ClickHouse / Redis / NATS!)
	sqliteStore, err := sqlite.Open(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("sqlite: %v", err)
	}
	defer sqliteStore.Close()

	if err := migration.Migrate(ctx, sqliteStore); err != nil {
		log.Fatalf("migration: %v", err)
	}
	log.Printf("sqlite: ready (%s)", cfg.DatabaseURL)

	// Lightweight Telegram Alert Engine + periodic alert log cleanup
	alerts := service.NewAlertService(sqliteStore, cfg.TGEnabled, cfg.TGNotifyBotToken, cfg.TGNotifyChatID)
	go func() {
		alerts.PruneOldLogs(ctx, 30)
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				alerts.PruneOldLogs(ctx, 30)
			}
		}
	}()

	// 1. Exchange Reserve Monitor (Binance + Hyperliquid)
	reserves := service.NewReserveService(sqliteStore, cfg.ReserveFullSyncSec, cfg.ReserveFastSyncSec)
	reserves.SetOnAnomaly(alerts.NotifyReserveAnomaly)
	reserves.Start(ctx)

	// 2. US Spot Crypto ETF Daily Flows (SoSoValue if configured, otherwise zero-key Farside Investors fallback)
	etfStopCh := make(chan struct{})
	if cfg.SoSoValueAPIKey != "" || cfg.FlareSolverrURL != "" {
		var apiAssets, pageAssets []string
		if cfg.SoSoValueAPIKey != "" {
			for _, a := range strings.Split(cfg.EtfFlowAssets, ",") {
				if t := strings.TrimSpace(a); t != "" {
					apiAssets = append(apiAssets, t)
				}
			}
		}
		if cfg.FlareSolverrURL != "" {
			for _, a := range strings.Split(cfg.EtfFlowPageAssets, ",") {
				if t := strings.TrimSpace(a); t != "" {
					pageAssets = append(pageAssets, t)
				}
			}
		}
		go service.RunEtfFlowSync(ctx, sqliteStore, cfg.SoSoValueAPIKey, apiAssets, cfg.FlareSolverrURL, pageAssets, etfStopCh)
	} else {
		go service.RunFarsideEtfFlowSync(ctx, sqliteStore, etfStopCh)
	}

	// 3. Crypto Options Radar (Deribit + Binance 4H Squeeze V79)
	cryptoOpts := service.NewCryptoOptionsService()
	cryptoOpts.SetOnAlert(alerts.NotifyCryptoRadar)
	cryptoOpts.Start(ctx)

	// 4. US Equity Options Scanner (CBOE)
	usOpts := service.NewUSOptionsService(sqliteStore, cfg.USWatchlistDefault)
	usOpts.SetOnAlert(alerts.NotifyUSDetail)
	usOpts.Start(ctx)

	// 5. Options Portfolio Tracker & Calculator
	portfolio := service.NewPortfolioService(sqliteStore, usOpts, alerts)
	portfolio.StartAlertMonitor(ctx)

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	handler.RegisterRoutes(r, &handler.Deps{
		AppCtx:        ctx,
		Cfg:           cfg,
		Store:         sqliteStore,
		Reserves:      reserves,
		CryptoOptions: cryptoOpts,
		USOptions:     usOpts,
		Portfolio:     portfolio,
		Alerts:        alerts,
	})

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	srv := &http.Server{Addr: addr, Handler: r}

	go func() {
		log.Printf("api: listening on http://%s", addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("api: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("api: shutting down...")
	close(etfStopCh)

	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		log.Printf("api: shutdown error: %v", err)
	}
	log.Println("api: stopped")
}
