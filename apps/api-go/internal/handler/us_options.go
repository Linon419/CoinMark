package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func registerUSOptionsRoutes(g *gin.RouterGroup, d *Deps) {
	g.GET("/options/us/scan", func(c *gin.Context) {
		c.JSON(http.StatusOK, d.USOptions.GetScan(c.Request.Context()))
	})

	g.POST("/options/us/refresh", func(c *gin.Context) {
		started := d.USOptions.TriggerScan(d.AppCtx, false)
		c.JSON(http.StatusOK, gin.H{"ok": true, "started": started})
	})

	g.GET("/options/us/ticker/:symbol", func(c *gin.Context) {
		sym := c.Param("symbol")
		force := queryBool(c, "refresh", false)
		detail, err := d.USOptions.GetTickerDetail(c.Request.Context(), sym, force)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, detail)
	})

	g.GET("/options/us/watchlist", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"watchlist": d.USOptions.GetWatchlist(c.Request.Context())})
	})

	g.PUT("/options/us/watchlist", func(c *gin.Context) {
		var body struct {
			Watchlist []string `json:"watchlist"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}
		saved, err := d.USOptions.SetWatchlist(c.Request.Context(), body.Watchlist)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		d.USOptions.TriggerScan(d.AppCtx, false)
		c.JSON(http.StatusOK, gin.H{"ok": true, "watchlist": saved})
	})
}
