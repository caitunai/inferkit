package server

import (
	"net/http"
	"net/netip"

	"github.com/gin-gonic/gin"
)

const healthPath = "/healthz"

func loopbackPeer(req *http.Request) bool {
	// Use the connection peer directly so forwarded headers cannot grant access.
	peer, err := netip.ParseAddrPort(req.RemoteAddr)
	return err == nil && peer.Addr().Unmap().IsLoopback()
}

func skipHealthLog(c *gin.Context) bool {
	return c.Request.Method == http.MethodGet && c.Request.URL.Path == healthPath && loopbackPeer(c.Request)
}

func (s *Server) health(c *gin.Context) {
	if !loopbackPeer(c.Request) {
		c.Status(http.StatusNotFound)
		return
	}
	// Services are fully initialized before the HTTP listener starts.
	for _, model := range c.QueryArray("model") {
		if status := s.modelHealth(model); status != http.StatusNoContent {
			c.Status(status)
			return
		}
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) modelHealth(model string) int {
	var ready bool
	switch model {
	case "filter":
		ready = s.ImageFilter != nil
	case "ocr":
		ready = s.OCR != nil
	default:
		return http.StatusBadRequest
	}
	if !ready {
		return http.StatusServiceUnavailable
	}
	return http.StatusNoContent
}
