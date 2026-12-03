package middleware

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func DomainValidator(domain string) gin.HandlerFunc {
	expectedHost := normalizeHostname(domain)
	return func(c *gin.Context) {
		if expectedHost == "" || normalizeHostname(c.Request.Host) != expectedHost {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}

		c.Next()
	}
}

func normalizeHostname(value string) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") {
		if parsed, err := url.Parse(value); err == nil && parsed.Host != "" {
			value = parsed.Host
		}
	}
	if host, port, err := net.SplitHostPort(value); err == nil {
		if port == "" {
			value = host
		} else if p, pErr := strconv.Atoi(port); pErr == nil && p >= 1 && p <= 65535 {
			value = host
		} else {
			return ""
		}
	}
	value = strings.TrimSuffix(strings.Trim(strings.TrimSpace(value), "[]"), ".")
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return strings.ToLower(value)
}
