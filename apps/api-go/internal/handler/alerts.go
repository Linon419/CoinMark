package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"coinmark/api-go/internal/service"
)

func registerAlertRoutes(g *gin.RouterGroup, d *Deps) {
	g.GET("/alerts/prefs", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"prefs":         d.Alerts.GetPrefs(c.Request.Context()),
			"tg_configured": d.Alerts.IsConfigured(),
		})
	})

	g.PUT("/alerts/prefs", func(c *gin.Context) {
		var prefs service.AlertPrefs
		if err := c.ShouldBindJSON(&prefs); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}
		saved, err := d.Alerts.SetPrefs(c.Request.Context(), prefs)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"ok":            true,
			"prefs":         saved,
			"tg_configured": d.Alerts.IsConfigured(),
		})
	})

	g.POST("/alerts/test", func(c *gin.Context) {
		if err := d.Alerts.SendTest(c.Request.Context()); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	g.GET("/alerts/logs", func(c *gin.Context) {
		limit := queryInt(c, "limit", 30, 1, 100)
		logs, err := d.Alerts.ListLogs(c.Request.Context(), limit)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": logs})
	})
}
