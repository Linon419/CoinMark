package handler

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"coinmark/api-go/internal/config"
	"coinmark/api-go/internal/repo/sqlite"
	"coinmark/api-go/internal/service"
)

type Deps struct {
	AppCtx        context.Context
	Cfg           *config.Config
	Store         *sqlite.Store
	Reserves      *service.ReserveService
	CryptoOptions *service.CryptoOptionsService
	USOptions     *service.USOptionsService
	Portfolio     *service.PortfolioService
	Alerts        *service.AlertService
}

func corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

func writeAuthMiddleware(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if token == "" || c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}
		// Allow stateless simulation without write auth
		if c.Request.Method == http.MethodPost && c.FullPath() == "/api/positions/simulate" {
			c.Next()
			return
		}
		auth := strings.TrimSpace(c.GetHeader("Authorization"))
		got := strings.TrimPrefix(auth, "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized: invalid or missing API_ADMIN_TOKEN"})
			return
		}
		c.Next()
	}
}

func RegisterRoutes(r *gin.Engine, d *Deps) {
	r.Use(corsMiddleware())

	r.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"ok":            true,
			"tg_configured": d.Alerts.IsConfigured(),
		})
	})

	api := r.Group("/api")
	if d.Cfg != nil && d.Cfg.APIAdminToken != "" {
		api.Use(writeAuthMiddleware(d.Cfg.APIAdminToken))
	}
	registerReserveRoutes(api, d)
	registerEtfRoutes(api, d)
	registerCryptoOptionsRoutes(api, d)
	registerUSOptionsRoutes(api, d)
	registerPortfolioRoutes(api, d)
	registerAlertRoutes(api, d)
}

func queryInt(c *gin.Context, key string, def, min, max int) int {
	s := c.Query(key)
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func queryBool(c *gin.Context, key string, def bool) bool {
	s := c.Query(key)
	if s == "" {
		return def
	}
	return s == "true" || s == "1"
}
