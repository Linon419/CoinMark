package handler

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"coinmark/api-go/internal/service"
)

func registerPortfolioRoutes(g *gin.RouterGroup, d *Deps) {
	g.GET("/positions", func(c *gin.Context) {
		items, err := d.Portfolio.ListEvaluated(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"items": items})
	})

	g.POST("/positions", func(c *gin.Context) {
		var in service.OptionPositionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}
		pos, err := d.Portfolio.Create(c.Request.Context(), in)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, pos)
	})

	g.PUT("/positions/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
			return
		}
		var in service.OptionPositionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}
		pos, err := d.Portfolio.Update(c.Request.Context(), id, in)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, pos)
	})

	g.DELETE("/positions/:id", func(c *gin.Context) {
		id, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
			return
		}
		if err := d.Portfolio.Delete(c.Request.Context(), id); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	g.POST("/positions/simulate", func(c *gin.Context) {
		var in service.OptionPositionInput
		if err := c.ShouldBindJSON(&in); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
			return
		}
		pos, err := d.Portfolio.Simulate(c.Request.Context(), in)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, pos)
	})

	g.GET("/positions/contracts", func(c *gin.Context) {
		market := c.DefaultQuery("market", "crypto")
		underlying := c.DefaultQuery("underlying", "BTC")
		spot, contracts, err := d.Portfolio.ListLiveContracts(c.Request.Context(), market, underlying)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"market":     market,
			"underlying": underlying,
			"spot":       spot,
			"contracts":  contracts,
		})
	})
}
