package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func registerCryptoOptionsRoutes(g *gin.RouterGroup, d *Deps) {
	g.GET("/options/crypto/:currency", func(c *gin.Context) {
		cur := c.Param("currency")
		force := queryBool(c, "refresh", false)
		radar, err := d.CryptoOptions.GetRadar(c.Request.Context(), cur, force)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, radar)
	})
}
