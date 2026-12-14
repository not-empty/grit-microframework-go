package route

import (
	"database/sql"
	"net/http"

	"github.com/not-empty/grit-microframework-go/app/config"
	"github.com/not-empty/grit-microframework-go/app/controller"
	"github.com/not-empty/grit-microframework-go/app/middleware"
	"github.com/not-empty/grit-microframework-go/app/router/registry"
)

var authController = controller.NewAuthController("")

// ValidateAuthConfig fails startup before the service accepts requests when auth is enabled.
func ValidateAuthConfig() {
	if config.AppConfig != nil && !config.AppConfig.AppNoAuth {
		authController.LoadTokenConfig()
	}
}

func init() {
	registry.RegisterRoute("/auth/generate", middleware.AuthChain(http.HandlerFunc(authController.Generate)))
	registry.RegisterRouteInitializer(func(_ *sql.DB) {
		ValidateAuthConfig()
	})
}
