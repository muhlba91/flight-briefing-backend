package transport

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
	"github.com/muhlba91/flight-briefing-backend/internal/auth"
)

type authServerWrapper struct {
	api.ServerInterface

	authService *auth.Service
}

func (w authServerWrapper) AuthLogin(c *echo.Context, params api.AuthLoginParams) error {
	return w.authService.HandleLogin(c, params.Next)
}

func (w authServerWrapper) AuthCallback(c *echo.Context, _ api.AuthCallbackParams) error {
	return w.authService.HandleCallback(c)
}

func (w authServerWrapper) AuthLogout(c *echo.Context) error {
	return w.authService.HandleLogout(c)
}

func isPublicAPIRoute(method string, routePath string) bool {
	if method != http.MethodGet {
		return false
	}
	switch routePath {
	case "/api/about", "/api/health", "/api/auth/login", "/api/auth/callback":
		return true
	default:
		return false
	}
}

func defaultDenyAuthMiddleware(svc *auth.Service) echo.MiddlewareFunc {
	sessionMW := svc.RequireSession()
	csrfMW := svc.RequireCSRF()
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		protected := sessionMW(csrfMW(next))
		return func(c *echo.Context) error {
			routePath := c.Path()
			if routePath == "" {
				return next(c)
			}
			if isPublicAPIRoute(c.Request().Method, routePath) {
				return next(c)
			}
			return protected(c)
		}
	}
}

// noStoreMiddleware is the default for every answer below /api; a handler may set its own Cache-Control.
func noStoreMiddleware() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			// the path of the request, as an unknown path has no route
			path := c.Request().URL.Path
			if path == "/api" || strings.HasPrefix(path, "/api/") {
				c.Response().Header().Set("Cache-Control", "no-store")
			}
			return next(c)
		}
	}
}

func authRateLimitMiddleware(svc *auth.Service) echo.MiddlewareFunc {
	rateMW := svc.RateLimitMiddleware()
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		limited := rateMW(next)
		return func(c *echo.Context) error {
			if strings.HasPrefix(c.Path(), "/api/auth/") {
				return limited(c)
			}
			return next(c)
		}
	}
}
