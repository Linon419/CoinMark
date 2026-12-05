package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func registerReserveRoutes(g *gin.RouterGroup, d *Deps) {
	g.GET("/reserves/dashboard", func(c *gin.Context) {
		days := queryInt(c, "days", 7, 1, 90)
		payload, err := d.Reserves.GetDashboard(c.Request.Context(), days)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, payload)
	})

	g.GET("/reserves/thresholds", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"thresholds": d.Reserves.GetThresholds(c.Request.Context())})
	})

	g.POST("/reserves/thresholds", func(c *gin.Context) {
		var body struct {
			Thresholds map[string]float64 `json:"thresholds"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || body.Thresholds == nil {
			c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "invalid thresholds payload"})
			return
		}
		saved, err := d.Reserves.SetThresholds(c.Request.Context(), body.Thresholds)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "thresholds": saved})
	})

	g.POST("/reserves/refresh", func(c *gin.Context) {
		started := d.Reserves.TriggerFullSync(d.AppCtx, false)
		c.JSON(http.StatusOK, gin.H{
			"ok":         true,
			"started":    started,
			"is_syncing": d.Reserves.IsSyncing(),
		})
	})
}
